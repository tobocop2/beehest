package worktree_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// newChangeRig is the push rig whose lane starts at the base of the remote and signs its commits as the git helper does.
func newChangeRig(t *testing.T) *pushRig {
	t.Helper()

	r := newPushRig(t)
	git(t, r.lane, "fetch", "-q", r.remote, "main")
	git(t, r.lane, "reset", "-q", "--hard", "FETCH_HEAD")
	r.signedBy(agent.GitIdentity{Name: "t", Email: "t@example.test"})

	return r
}

// signedBy sets the identity of the lane. The lane also takes the commits of the engine and reads its own reflog.
func (r *pushRig) signedBy(by agent.GitIdentity) {
	r.pusher.Signer = func(context.Context, string) agent.GitIdentity { return by }
	r.pusher.Engine = agent.GitIdentity{Name: "engine", Email: "engine@example.test"}
	r.pusher.Written = func(ctx context.Context, lane string) ([]string, error) {
		return worktree.WrittenIn(ctx, gitexec.New(lane, 0))
	}
}

// commitAs makes an empty commit in dir with the git arguments as, which name another identity than that of the lane, and returns its id.
func commitAs(t *testing.T, dir, message string, as ...string) string {
	t.Helper()
	git(t, dir, append(as, "commit", "-q", "--allow-empty", "-m", message)...)

	return out(t, dir, "rev-parse", "HEAD")
}

// theirs are the git arguments that make a commit one of another person.
func theirs() []string { return []string{"-c", "user.name=o", "-c", "user.email=o@example.test"} }

// lands puts the head of the lane on the branch of the remote, whatever the branch holds. The remote has main checked out, so it fetches the head itself.
func (r *pushRig) lands(t *testing.T, branch string) {
	t.Helper()
	git(t, r.remote, "fetch", "-q", "--update-head-ok", r.lane, "+HEAD:refs/heads/"+branch)
}

func (r *pushRig) change(t *testing.T, head, expect string) model.PushChange {
	t.Helper()

	change, err := r.pusher.PushChange(t.Context(), "p", "fix-7", model.PushAsk{Branch: "fix-7", Head: head, Expect: expect, Bases: []string{"main", ""}})
	require.NoError(t, err)

	return change
}

func TestPusher_PushChangeOfANewBranchListsTheCommitsOfTheLaneAndLosesNone(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	one := commitAs(t, r.lane, "one")
	two := commitAs(t, r.lane, "two")

	assert.Equal(t, model.PushChange{Made: []string{two, one}}, r.change(t, two, ""), "the commit of the base is on the remote, so the run did not make it")
	assert.Equal(t, model.PushChange{Made: []string{two, one}}, r.change(t, two, strings.Repeat("0", 40)), "a lease of zeros names no commit")
	assert.Equal(t, []string{"p", "p", "p", "p"}, r.held, "the copy and the compare each hold the lock of the clone")
	assert.NotContains(t, out(t, r.remote, "for-each-ref"), "fix-7", "the read writes nothing to the remote")
}

func TestPusher_PushChangeListsNoCommitOfAnotherPerson(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)

	commitAs(t, r.lane, "another person", theirs()...)
	commitAs(t, r.lane, "written again by the lane", "-c", "author.name=o", "-c", "author.email=o@example.test")
	union := commitAs(t, r.lane, "union", "-c", "user.name=engine", "-c", "user.email=engine@example.test")
	own := commitAs(t, r.lane, "own")

	assert.Equal(t, []string{own, union}, r.change(t, own, "").Made)
}

func TestPusher_PushChangeListsTheCommitsOfAnIdentityThatGitTrims(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	r.signedBy(agent.GitIdentity{Name: "T Inc.", Email: "t@example.test"})
	own := commitAs(t, r.lane, "own", "-c", "user.name=T Inc.")

	assert.Equal(t, []string{own}, r.change(t, own, "").Made)
}

func TestPusher_PushChangeListsNoCommitForAnIdentityWithNoNameOrEmail(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.lane, "own")

	for _, by := range []agent.GitIdentity{{Name: "t"}, {Email: "t@example.test"}} {
		r.signedBy(by)
		assert.Empty(t, r.change(t, own, "").Made)
	}
}

func TestPusher_PushChangeNamesTheTipAndEachCommitThatTheBranchLoses(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	start := out(t, r.lane, "rev-parse", "HEAD")
	first := commitAs(t, r.lane, "run 1")
	taken := commitAs(t, r.lane, "another person", theirs()...)
	second := commitAs(t, r.lane, "run 2")
	r.lands(t, "fix-7")
	git(t, r.lane, "reset", "-q", "--hard", start)
	fork := commitAs(t, r.lane, "fork")

	want := model.PushChange{Old: second, Made: []string{fork}, Lost: []string{second, taken, first}}
	assert.Equal(t, want, r.change(t, fork, ""))
	assert.Equal(t, model.PushChange{Old: taken, Made: []string{fork}, Lost: []string{taken, first}}, r.change(t, fork, taken), "a lease is the commit that the push replaces")
	assert.Equal(t, model.PushChange{Old: second}, r.change(t, second, ""), "a branch that is at the head already loses nothing and gets nothing")
}

func TestPusher_PushChangeCountsNoCommitOfTheBaseAsLost(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	start := out(t, r.lane, "rev-parse", "HEAD")
	commitAs(t, r.lane, "a later commit of the base", theirs()...)
	r.lands(t, "main")
	rebased := commitAs(t, r.lane, "rebased")
	r.lands(t, "fix-7")
	git(t, r.lane, "reset", "-q", "--hard", start)
	fork := commitAs(t, r.lane, "fork")

	assert.Equal(t, []string{rebased}, r.change(t, fork, "").Lost, "the commit stays on the base")

	change, err := r.pusher.PushChange(t.Context(), "p", "fix-7", model.PushAsk{Branch: "main", Head: fork, Bases: []string{"main"}})
	require.NoError(t, err)
	assert.Len(t, change.Lost, 1, "a base that the push writes does not keep its own commits")
}

func TestPusher_PushChangeReadsTheRemoteAsItIsNow(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.lane, "own")
	r.lands(t, "fix-7")
	assert.Empty(t, r.change(t, own, "").Made, "the remote holds it")

	git(t, r.remote, "update-ref", "-d", "refs/heads/fix-7")
	git(t, r.lane, "push", "-q", r.remote, r.head+":refs/heads/fix-7/below")

	assert.Equal(t, model.PushChange{Made: []string{own}}, r.change(t, own, ""), "a branch that left the remote holds nothing, also when its name is a folder now")
}

func TestPusher_PushChangeFindsABranchWhoseNameDiffersByCase(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	other := commitAs(t, r.lane, "other")
	r.lands(t, "Fix-7")

	assert.Equal(t, other, r.change(t, commitAs(t, r.lane, "own"), "").Old)
}

func TestPusher_PushChangeThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	unread := errors.New("no identity")

	for name, tc := range map[string]struct {
		item   string
		broken func(r *pushRig)
		want   string
	}{
		"no source and no forge":         {broken: func(r *pushRig) { r.project.Source = "" }, want: errNoForge.Error()},
		"no lane":                        {item: "nolane", want: "for item nolane: the project has no clone to push from"},
		"no remote":                      {broken: func(r *pushRig) { r.project.Source += "-gone" }, want: "git fetch in"},
		"no identity":                    {broken: func(r *pushRig) { r.signedBy(agent.GitIdentity{Err: unread}) }, want: unread.Error()},
		"a name that git does not write": {broken: func(r *pushRig) { r.signedBy(agent.GitIdentity{Name: ".", Email: "t@example.test"}) }, want: "exited with code"},
		"no reflog that can be read": {broken: func(r *pushRig) {
			r.pusher.Written = func(context.Context, string) ([]string, error) { return nil, unread }
		}, want: unread.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			if tc.broken != nil {
				tc.broken(r)
			}

			item := "fix-7"
			if tc.item != "" {
				item = tc.item
			}

			_, err := r.pusher.PushChange(t.Context(), "p", item, model.PushAsk{Branch: "fix-7", Head: out(t, r.lane, "rev-parse", "HEAD")})

			require.ErrorContains(t, err, tc.want)
		})
	}
}

// failingGit fails the git call whose arguments hold word, and runs every other call.
type failingGit struct {
	proc.Runner

	word string
}

func (f failingGit) Run(ctx context.Context, args []string) model.CommandResult {
	if strings.Contains(strings.Join(args, " "), " "+f.word+" ") {
		return model.CommandResult{ExitCode: 1, Stderr: "stopped at " + f.word}
	}

	return f.Runner.Run(ctx, args)
}

func TestPusher_PushChangeWhoseReadOfThePushRepositoryFailsListsNothing(t *testing.T) {
	t.Parallel()

	for _, word := range []string{"for-each-ref", "log", "var", "rev-list"} {
		t.Run(word, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			commitAs(t, r.lane, "other")
			r.lands(t, "fix-7")
			git(t, r.lane, "reset", "-q", "--hard", "HEAD~1")
			reach := r.pusher.Clones.Reach
			r.pusher.Clones.Reach = func(project, dir, remote string) proc.Runner {
				return failingGit{Runner: reach(project, dir, remote), word: word}
			}

			change, err := r.pusher.PushChange(t.Context(), "p", "fix-7", model.PushAsk{Branch: "fix-7", Head: out(t, r.lane, "rev-parse", "HEAD")})

			require.ErrorContains(t, err, "stopped at "+word)
			assert.Empty(t, change.Made)
		})
	}
}

func TestPusher_PushChangeLeavesTheVerdictOnALeaseThatItCannotReadToGit(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	start := out(t, r.lane, "rev-parse", "HEAD")
	other := commitAs(t, r.lane, "other")
	r.lands(t, "fix-7")
	unknown := strings.Repeat("e", 40)

	assert.Equal(t, model.PushChange{Old: unknown}, r.change(t, other, unknown), "a push that landed and runs again loses nothing")

	for _, lease := range []string{unknown, "--all"} {
		assert.Equal(t, model.PushChange{Old: lease, Lost: []string{lease}}, r.change(t, start, lease))
		require.ErrorContains(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", start, lease), "a branch that moved since the last push of the run stops the item")
	}
}

// person is a clone of another person who signs as the lane does.
func (r *pushRig) person(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "person")
	git(t, r.lane, "clone", "-q", r.remote, dir)

	return dir
}

// takes puts a commit of the person on top of the branch fix-7 on ref of the remote.
func (r *pushRig) takes(t *testing.T, ref string) string {
	t.Helper()

	dir := r.person(t)
	git(t, dir, "checkout", "-q", "fix-7")
	git(t, dir, "commit", "-q", "--allow-empty", "--date=2020-01-02T03:04:05Z", "-m", "a person with the login of the lane")
	git(t, dir, "push", "-q", "origin", "HEAD:"+ref)

	return out(t, dir, "rev-parse", "HEAD")
}

func TestPusher_PushChangeListsNoCommitThatALaneTookInFromAPersonWithItsIdentity(t *testing.T) {
	t.Parallel()

	for name, take := range map[string]func(t *testing.T, r *pushRig) string{
		"the head of a pull request": func(t *testing.T, r *pushRig) string {
			t.Helper()

			taken := r.takes(t, "refs/pull/9/head")
			head, err := r.pusher.FetchPull(t.Context(), "p", "fix-7", 9)
			require.NoError(t, err)
			git(t, r.lane, "checkout", "-q", "--detach", head)

			return taken
		},
		"a branch that left the remote": func(t *testing.T, r *pushRig) string {
			t.Helper()

			taken := r.takes(t, "refs/heads/side")
			git(t, r.lane, "fetch", "-q", r.remote, "side")
			git(t, r.lane, "checkout", "-q", "--detach", "FETCH_HEAD")
			git(t, r.remote, "update-ref", "-d", "refs/heads/side")

			return taken
		},
		"a pull":           fetched("pull", "-q", "--ff-only", "REMOTE", "refs/pull/9/head"),
		"a pull --rebase":  fetched("pull", "-q", "--rebase", "REMOTE", "refs/pull/9/head"),
		"a merge":          fetched("merge", "-q", "FETCH_HEAD"),
		"a reset":          fetched("reset", "-q", "--hard", "FETCH_HEAD"),
		"a rebase":         fetched("rebase", "-q", "FETCH_HEAD"),
		"a cherry-pick":    fetched("cherry-pick", "--ff", "FETCH_HEAD"),
		"a cherry-pick -x": fetched("cherry-pick", "-x", "--allow-empty", "FETCH_HEAD"),
		"a rebase that is forced": func(t *testing.T, r *pushRig) string {
			t.Helper()

			taken := fetched("merge", "-q", "FETCH_HEAD")(t, r)
			git(t, r.lane, "rebase", "-q", "--force-rebase", "HEAD~1")

			return taken
		},
		"an amend": func(t *testing.T, r *pushRig) string {
			t.Helper()

			taken := fetched("merge", "-q", "FETCH_HEAD")(t, r)
			git(t, r.lane, "commit", "-q", "--amend", "--allow-empty", "-m", "amended")

			return taken
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			commitAs(t, r.lane, "run 1")
			r.lands(t, "fix-7")
			taken := take(t, r)
			own := commitAs(t, r.lane, "run 2")

			made := r.change(t, own, "").Made

			assert.Equal(t, []string{own}, made)
			assert.NotContains(t, made, taken)
		})
	}
}

// fetched fetches the commit of a person from a pull request and runs git with args in the lane. REMOTE in args is the address of the remote.
func fetched(args ...string) func(t *testing.T, r *pushRig) string {
	return func(t *testing.T, r *pushRig) string {
		t.Helper()

		taken := r.takes(t, "refs/pull/9/head")
		git(t, r.lane, "fetch", "-q", r.remote, "refs/pull/9/head")

		run := slices.Clone(args)
		for i := range run {
			run[i] = strings.Replace(run[i], "REMOTE", r.remote, 1)
		}

		git(t, r.lane, run...)

		return taken
	}
}

func TestPusher_PushChangeListsACommitThatTheLaneWroteAgain(t *testing.T) {
	t.Parallel()

	for name, again := range map[string][]string{
		"a rebase":        {"rebase", "-q", "--force-rebase", "HEAD~2"},
		"an amend":        {"commit", "-q", "--amend", "--allow-empty", "-m", "amended"},
		"a merge of both": {"merge", "-q", "--no-ff", "-m", "union", "side"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			git(t, r.lane, "checkout", "-q", "-b", "side")
			commitAs(t, r.lane, "side")
			git(t, r.lane, "checkout", "-q", "--detach", "HEAD~1")
			commitAs(t, r.lane, "one")
			commitAs(t, r.lane, "two")
			git(t, r.lane, again...)

			head := out(t, r.lane, "rev-parse", "HEAD")
			all := strings.Fields(out(t, r.lane, "log", "--format=%H", head, "^"+out(t, r.remote, "rev-parse", "main")))

			assert.Equal(t, all, r.change(t, head, "").Made)
		})
	}
}

func TestPusher_PushChangeOfALaneWithNoReflogListsNone(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.lane, "own")
	git(t, r.lane, "reflog", "expire", "--expire=now", "--all")

	assert.Empty(t, r.change(t, own, "").Made)
}

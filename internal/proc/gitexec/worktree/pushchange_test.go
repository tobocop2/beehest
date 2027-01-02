package worktree_test

import (
	"context"
	"errors"
	"os"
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

// changeRig is a push rig with the folder of the item: a linked worktree of the lane, as Lanes.Add makes it.
type changeRig struct {
	*pushRig

	tree string
}

// newChangeRig is the rig whose item folder starts at the base of the remote and signs its commits as the git helper does.
func newChangeRig(t *testing.T) *changeRig {
	t.Helper()

	r := &changeRig{pushRig: newPushRig(t), tree: filepath.Join(t.TempDir(), "tree")}
	git(t, r.lane, "fetch", "-q", r.remote, "main")
	git(t, r.lane, "worktree", "add", "-q", "--detach", r.tree, "FETCH_HEAD")
	r.signedBy(agent.GitIdentity{Name: "t", Email: "t@example.test"})

	return r
}

// signedBy sets the identity of the lane. The rig also takes the commits of the engine and reads the reflog of the item folder.
func (r *changeRig) signedBy(by agent.GitIdentity) {
	r.pusher.Signer = func(context.Context, string) agent.GitIdentity { return by }
	r.pusher.Engine = agent.GitIdentity{Name: "engine", Email: "engine@example.test"}
	r.pusher.Written = func(ctx context.Context, _, _ string) ([]worktree.Work, error) {
		return worktree.WrittenIn(ctx, gitexec.New(r.tree, 0))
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
func (r *changeRig) lands(t *testing.T, branch string) {
	t.Helper()
	git(t, r.remote, "fetch", "-q", "--update-head-ok", r.tree, "+HEAD:refs/heads/"+branch)
}

func (r *changeRig) change(t *testing.T, head, expect string) model.PushChange {
	t.Helper()

	change, err := r.pusher.PushChange(t.Context(), "p", "fix-7", model.PushAsk{Branch: "fix-7", Head: head, Expect: expect, Bases: []string{"main", ""}})
	require.NoError(t, err)

	return change
}

func TestPusher_PushChangeOfANewBranchListsTheCommitsOfTheLaneAndLosesNone(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	one := commitAs(t, r.tree, "one")
	two := commitAs(t, r.tree, "two")

	assert.Equal(t, model.PushChange{Made: []string{two, one}}, r.change(t, two, ""), "the commit of the base is on the remote, so the run did not make it")
	assert.Equal(t, model.PushChange{Made: []string{two, one}}, r.change(t, two, strings.Repeat("0", 40)), "a lease of zeros names no commit")
	assert.Equal(t, []string{"p", "p", "p", "p"}, r.held, "the copy and the compare each hold the lock of the clone")
	assert.NotContains(t, out(t, r.remote, "for-each-ref"), "fix-7", "the read writes nothing to the remote")
}

func TestPusher_PushChangeListsNoCommitOfAnotherPerson(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)

	commitAs(t, r.tree, "another person", theirs()...)
	commitAs(t, r.tree, "written again by the lane", "-c", "author.name=o", "-c", "author.email=o@example.test")
	commitAs(t, r.tree, "of the engine, written again by another person", append(theirs(), "-c", "author.name=engine", "-c", "author.email=engine@example.test")...)
	union := commitAs(t, r.tree, "union", "-c", "user.name=engine", "-c", "user.email=engine@example.test")
	own := commitAs(t, r.tree, "own")

	assert.Equal(t, []string{own, union}, r.change(t, own, "").Made)
}

func TestPusher_PushChangeListsTheCommitsOfAnIdentityThatGitTrims(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	r.signedBy(agent.GitIdentity{Name: "T Inc,", Email: "t@example.test"})
	own := commitAs(t, r.tree, "own", "-c", "user.name=T Inc,")
	require.Equal(t, "T Inc", out(t, r.tree, "log", "-1", "--format=%cn"), "git trims the comma")

	assert.Equal(t, []string{own}, r.change(t, own, "").Made)
}

func TestPusher_PushChangeListsNoCommitForAnIdentityWithNoNameOrEmail(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.tree, "own")

	for _, by := range []agent.GitIdentity{{Name: "t"}, {Email: "t@example.test"}} {
		r.signedBy(by)
		assert.Empty(t, r.change(t, own, "").Made)
	}
}

func TestPusher_PushChangeNamesTheTipAndEachCommitThatTheBranchLoses(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	start := out(t, r.tree, "rev-parse", "HEAD")
	first := commitAs(t, r.tree, "run 1")
	taken := commitAs(t, r.tree, "another person", theirs()...)
	second := commitAs(t, r.tree, "run 2")
	r.lands(t, "fix-7")
	git(t, r.tree, "reset", "-q", "--hard", start)
	fork := commitAs(t, r.tree, "fork")

	want := model.PushChange{Old: second, Made: []string{fork}, Lost: []string{second, taken, first}}
	assert.Equal(t, want, r.change(t, fork, ""))
	assert.Equal(t, model.PushChange{Old: taken, Made: []string{fork}, Lost: []string{taken, first}}, r.change(t, fork, taken), "a lease is the commit that the push replaces")
	assert.Equal(t, model.PushChange{Old: second}, r.change(t, second, ""), "a branch that is at the head already loses nothing and gets nothing")
}

func TestPusher_PushChangeCountsNoCommitOfTheBaseAsLost(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	start := out(t, r.tree, "rev-parse", "HEAD")
	commitAs(t, r.tree, "a later commit of the base", theirs()...)
	r.lands(t, "main")
	rebased := commitAs(t, r.tree, "rebased")
	r.lands(t, "fix-7")
	git(t, r.tree, "reset", "-q", "--hard", start)
	fork := commitAs(t, r.tree, "fork")

	assert.Equal(t, []string{rebased}, r.change(t, fork, "").Lost, "the commit stays on the base")

	change, err := r.pusher.PushChange(t.Context(), "p", "fix-7", model.PushAsk{Branch: "main", Head: fork, Bases: []string{"main"}})
	require.NoError(t, err)
	assert.Len(t, change.Lost, 1, "a base that the push writes does not keep its own commits")
}

func TestPusher_PushChangeReadsTheRemoteAsItIsNow(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.tree, "own")
	r.lands(t, "fix-7")
	assert.Empty(t, r.change(t, own, "").Made, "the remote holds it")

	git(t, r.remote, "update-ref", "-d", "refs/heads/fix-7")
	git(t, r.tree, "push", "-q", r.remote, r.head+":refs/heads/fix-7/below")

	assert.Equal(t, model.PushChange{Made: []string{own}}, r.change(t, own, ""), "a branch that left the remote holds nothing, also when its name is a folder now")
}

func TestPusher_PushChangeFindsABranchWhoseNameDiffersByCase(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	other := commitAs(t, r.tree, "other")
	r.lands(t, "Fix-7")

	assert.Equal(t, other, r.change(t, commitAs(t, r.tree, "own"), "").Old)
}

func TestPusher_PushChangeThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	unread := errors.New("no identity")

	for name, tc := range map[string]struct {
		item   string
		broken func(r *changeRig)
		want   string
	}{
		"no source and no forge":         {broken: func(r *changeRig) { r.project.Source = "" }, want: errNoForge.Error()},
		"no lane":                        {item: "nolane", want: "for item nolane: the project has no clone to push from"},
		"no remote":                      {broken: func(r *changeRig) { r.project.Source += "-gone" }, want: "git fetch in"},
		"no identity":                    {broken: func(r *changeRig) { r.signedBy(agent.GitIdentity{Err: unread}) }, want: unread.Error()},
		"a name that git does not write": {broken: func(r *changeRig) { r.signedBy(agent.GitIdentity{Name: "<>", Email: "t@example.test"}) }, want: "exited with code"},
		"no reflog that can be read": {broken: func(r *changeRig) {
			r.pusher.Written = func(context.Context, string, string) ([]worktree.Work, error) { return nil, unread }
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

			_, err := r.pusher.PushChange(t.Context(), "p", item, model.PushAsk{Branch: "fix-7", Head: out(t, r.tree, "rev-parse", "HEAD")})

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
			commitAs(t, r.tree, "other")
			r.lands(t, "fix-7")
			git(t, r.tree, "reset", "-q", "--hard", "HEAD~1")
			reach := r.pusher.Clones.Reach
			r.pusher.Clones.Reach = func(project, dir, remote string) proc.Runner {
				return failingGit{Runner: reach(project, dir, remote), word: word}
			}

			change, err := r.pusher.PushChange(t.Context(), "p", "fix-7", model.PushAsk{Branch: "fix-7", Head: out(t, r.tree, "rev-parse", "HEAD")})

			require.ErrorContains(t, err, "stopped at "+word)
			assert.Empty(t, change.Made)
		})
	}
}

func TestPusher_PushChangeLeavesTheVerdictOnALeaseThatItCannotReadToGit(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	start := out(t, r.tree, "rev-parse", "HEAD")
	other := commitAs(t, r.tree, "other")
	r.lands(t, "fix-7")
	unknown := strings.Repeat("e", 40)

	assert.Equal(t, model.PushChange{Old: unknown}, r.change(t, other, unknown), "a push that landed and runs again loses nothing")

	for _, lease := range []string{unknown, "--all"} {
		assert.Equal(t, model.PushChange{Old: lease, Lost: []string{lease}}, r.change(t, start, lease))
		require.ErrorContains(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", start, lease), "a branch that moved since the last push of the run stops the item")
	}
}

// person is a clone of another person who signs as the lane does.
func (r *changeRig) person(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "person")
	git(t, r.tree, "clone", "-q", r.remote, dir)

	return dir
}

// takes puts a commit of the person on top of the branch fix-7 on ref of the remote.
func (r *changeRig) takes(t *testing.T, ref string) string {
	t.Helper()

	dir := r.person(t)
	git(t, dir, "checkout", "-q", "fix-7")
	git(t, dir, "commit", "-q", "--allow-empty", "--date=2020-01-02T03:04:05Z", "-m", "a person with the login of the lane")
	git(t, dir, "push", "-q", "origin", "HEAD:"+ref)

	return out(t, dir, "rev-parse", "HEAD")
}

func TestPusher_PushChangeListsNoCommitThatTheFolderTookInFromAPersonWithItsIdentity(t *testing.T) {
	t.Parallel()

	for name, take := range map[string]func(t *testing.T, r *changeRig) string{
		"a checkout": fetched("checkout", "-q", "--detach", "FETCH_HEAD"),
		"a branch that left the remote": func(t *testing.T, r *changeRig) string {
			t.Helper()

			taken := r.takes(t, "refs/heads/side")
			git(t, r.tree, "fetch", "-q", r.remote, "side")
			git(t, r.tree, "checkout", "-q", "--detach", "FETCH_HEAD")
			git(t, r.remote, "update-ref", "-d", "refs/heads/side")

			return taken
		},
		"a pull":           fetched("pull", "-q", "--ff-only", "REMOTE", "refs/pull/9/head"),
		"a pull --rebase":  fetched("pull", "-q", "--rebase", "REMOTE", "refs/pull/9/head"),
		"a merge":          fetched("merge", "-q", "FETCH_HEAD"),
		"a reset":          fetched("reset", "-q", "--hard", "FETCH_HEAD"),
		"a rebase":         fetched("rebase", "-q", "FETCH_HEAD"),
		"a cherry-pick":    fetched("cherry-pick", "--ff", "FETCH_HEAD"),
		"a commit -C":      fetched("commit", "-q", "--allow-empty", "-C", "FETCH_HEAD"),
		"a cherry-pick -x": fetched("cherry-pick", "-x", "--allow-empty", "FETCH_HEAD"),
		"a rebase that is forced": func(t *testing.T, r *changeRig) string {
			t.Helper()

			taken := fetched("merge", "-q", "FETCH_HEAD")(t, r)
			git(t, r.tree, "rebase", "-q", "--force-rebase", "HEAD~1")

			return taken
		},
		"an amend": func(t *testing.T, r *changeRig) string {
			t.Helper()

			taken := fetched("merge", "-q", "FETCH_HEAD")(t, r)
			git(t, r.tree, "commit", "-q", "--amend", "--allow-empty", "-m", "amended")

			return taken
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			commitAs(t, r.tree, "run 1")
			r.lands(t, "fix-7")
			taken := take(t, r)
			own := commitAs(t, r.tree, "run 2")

			made := r.change(t, own, "").Made

			assert.Equal(t, []string{own}, made)
			assert.NotContains(t, made, taken)
		})
	}
}

// named returns args with the address of the remote in place of REMOTE.
func (r *changeRig) named(args []string) []string {
	named := slices.Clone(args)
	for i := range named {
		named[i] = strings.Replace(named[i], "REMOTE", r.remote, 1)
	}

	return named
}

// fetched fetches the commit of a person from a pull request and runs git with args in the lane. REMOTE in args is the address of the remote.
func fetched(args ...string) func(t *testing.T, r *changeRig) string {
	return func(t *testing.T, r *changeRig) string {
		t.Helper()

		taken := r.takes(t, "refs/pull/9/head")
		git(t, r.tree, "fetch", "-q", r.remote, "refs/pull/9/head")

		git(t, r.tree, r.named(args)...)

		return taken
	}
}

// work makes a commit in dir that adds the file name.
func work(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	git(t, dir, "add", name)
	git(t, dir, append([]string{"commit", "-q", "-m", name}, args...)...)

	return out(t, dir, "rev-parse", "HEAD")
}

func TestPusher_PushChangeListsNoCommitThatAPersonMadeFromACommitOfTheRun(t *testing.T) {
	t.Parallel()

	for name, take := range map[string][]string{
		"a checkout":      {"checkout", "-q", "--detach", "FETCH_HEAD"},
		"a reset":         {"reset", "-q", "--hard", "FETCH_HEAD"},
		"a merge":         {"merge", "-q", "FETCH_HEAD"},
		"a pull":          {"pull", "-q", "--ff-only", "REMOTE", "refs/pull/9/head"},
		"a pull --rebase": {"pull", "-q", "--rebase", "REMOTE", "refs/pull/9/head"},
		"a rebase":        {"rebase", "-q", "FETCH_HEAD"},
		"a cherry-pick":   {"cherry-pick", "--ff", "FETCH_HEAD"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			start := out(t, r.tree, "rev-parse", "HEAD")
			work(t, r.tree, "run")
			r.lands(t, "fix-7")
			git(t, r.tree, "checkout", "-q", "--detach", start)

			dir := r.person(t)
			git(t, dir, "checkout", "-q", "fix-7")
			work(t, dir, "person", "--amend")
			git(t, dir, "push", "-q", "origin", "HEAD:refs/pull/9/head")
			git(t, r.tree, "fetch", "-q", r.remote, "refs/pull/9/head")
			git(t, r.tree, r.named(take)...)

			own := work(t, r.tree, "run 2")
			require.Equal(t, out(t, dir, "rev-parse", "HEAD"), out(t, r.tree, "rev-parse", "HEAD~1"), "the folder took the commit in as it is")

			assert.Equal(t, []string{own}, r.change(t, own, "").Made)
		})
	}
}

func TestPusher_PushChangeListsACommitThatTheFolderWroteAgain(t *testing.T) {
	t.Parallel()

	for name, again := range map[string][]string{
		"a rebase":           {"rebase", "-q", "side"},
		"a cherry-pick":      {"cherry-pick", "side"},
		"an amend":           {"commit", "-q", "--amend", "-m", "amended"},
		"a merge":            {"merge", "-q", "--no-ff", "-m", "union", "side"},
		"a revert of a file": {"revert", "--no-edit", "HEAD"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
			git(t, r.tree, "checkout", "-q", "-b", "side")
			work(t, r.tree, "side")
			git(t, r.tree, "checkout", "-q", "--detach", "HEAD~1")
			work(t, r.tree, "one")
			work(t, r.tree, "two")
			git(t, r.tree, again...)

			head := out(t, r.tree, "rev-parse", "HEAD")
			all := strings.Fields(out(t, r.tree, "log", "--format=%H", head, "^"+out(t, r.remote, "rev-parse", "main")))

			assert.Equal(t, all, r.change(t, head, "").Made)
		})
	}
}

func TestPusher_PushChangeListsEachCommitWhoseMessageTheEngineWroteAgain(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	head := out(t, r.tree, "rev-parse", "HEAD")

	var made []string

	for _, name := range []string{"one", "two"} {
		agent := work(t, r.tree, name)
		file := filepath.Join(t.TempDir(), name)
		object := strings.Replace(out(t, r.tree, "cat-file", "commit", agent), "parent "+out(t, r.tree, "rev-parse", "HEAD~1"), "parent "+head, 1)
		require.NoError(t, os.WriteFile(file, []byte(object+" with no attribution\n"), 0o600))
		head = out(t, r.tree, "hash-object", "-t", "commit", "-w", "--no-filters", file)
		made = append([]string{head}, made...)
	}

	git(t, r.tree, "update-ref", "HEAD", head)

	assert.Equal(t, made, r.change(t, head, "").Made)
}

func TestPusher_PushChangeOfAFolderWithNoReflogListsNone(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.tree, "own")
	git(t, r.tree, "reflog", "expire", "--expire=now", "--all")

	assert.Empty(t, r.change(t, own, "").Made)
}

func TestPusher_PushChangeOfAFolderThatWasAddedAgainListsNone(t *testing.T) {
	t.Parallel()

	r := newChangeRig(t)
	own := commitAs(t, r.tree, "own")
	git(t, r.lane, "branch", "kept", own)
	git(t, r.lane, "worktree", "remove", "--force", r.tree)
	git(t, r.lane, "worktree", "add", "-q", "--detach", r.tree, "kept")

	assert.Empty(t, r.change(t, own, "").Made, "the reflog left with the folder")
}

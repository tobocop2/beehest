package worktree_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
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

func (r *pushRig) signedBy(by ...agent.GitIdentity) {
	r.pusher.Signers = func(context.Context, string) []agent.GitIdentity { return by }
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
	r.signedBy(agent.GitIdentity{Name: "t", Email: "t@example.test"}, agent.GitIdentity{Name: "engine", Email: "engine@example.test"})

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
	r.signedBy(agent.GitIdentity{Name: "t"}, agent.GitIdentity{Email: "t@example.test"})

	assert.Empty(t, r.change(t, commitAs(t, r.lane, "own"), "").Made)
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
		expect string
		broken func(r *pushRig)
		want   string
	}{
		"no source and no forge":         {broken: func(r *pushRig) { r.project.Source = "" }, want: errNoForge.Error()},
		"no lane":                        {item: "nolane", want: "for item nolane: the project has no clone to push from"},
		"no remote":                      {broken: func(r *pushRig) { r.project.Source += "-gone" }, want: "git fetch in"},
		"no identity":                    {broken: func(r *pushRig) { r.signedBy(agent.GitIdentity{Err: unread}) }, want: unread.Error()},
		"a name that git does not write": {broken: func(r *pushRig) { r.signedBy(agent.GitIdentity{Name: ".", Email: "t@example.test"}) }, want: "exited with code"},
		"an unknown lease":               {expect: strings.Repeat("e", 40), want: "list the commits that the branch fix-7 loses"},
		"a lease that is an option":      {expect: "--all", want: "list the commits that the branch fix-7 loses"},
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

			_, err := r.pusher.PushChange(t.Context(), "p", item, model.PushAsk{Branch: "fix-7", Head: out(t, r.lane, "rev-parse", "HEAD"), Expect: tc.expect})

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

	for _, word := range []string{"for-each-ref", "log", "var"} {
		t.Run(word, func(t *testing.T) {
			t.Parallel()

			r := newChangeRig(t)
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

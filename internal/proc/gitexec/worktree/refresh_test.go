package worktree_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// fetches records whether the lock of the clone was held at each git fetch.
type fetches struct {
	proc.Runner

	rig    *laneRig
	locked *[]bool
}

func (f fetches) Run(ctx context.Context, args []string) model.CommandResult {
	if args[0] == "fetch" {
		*f.locked = append(*f.locked, f.rig.locked)
	}

	return f.Runner.Run(ctx, args)
}

// watchFetches records the lock at each fetch of the Lanes of the rig from now on.
func watchFetches(r *laneRig) *[]bool {
	locked := &[]bool{}
	local := r.clones.Local
	r.clones.Local = func(dir string) proc.Runner { return fetches{Runner: local(dir), rig: r, locked: locked} }
	r.lanes = r.build()

	return locked
}

// keptItem adds the worktree of the item, with one commit, one staged file and one file that git does not track.
func keptItem(t *testing.T, r *laneRig, item, base string) (dir, head, status string) {
	t.Helper()

	dir, err := r.lanes.Ensure(t.Context(), "p", item, "", base)
	require.NoError(t, err)

	head = commit(t, dir, "work")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "loose.txt"), []byte("loose\n"), 0o600))
	git(t, dir, "add", "staged.txt")

	return dir, head, out(t, dir, "status", "--porcelain")
}

func TestLanes_RefreshSetsTheBaseOfAKeptWorktreeToTheTipOfTheRemoteAndMovesNothingElse(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ base, branch string }{
		"the base branch of the project": {base: "", branch: "main"},
		"the base that the run names":    {base: "feature", branch: "feature"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			r.advance(t, "other")
			git(t, r.remote, "checkout", "-q", "main")
			r.advance(t, "feature")
			git(t, r.remote, "checkout", "-q", "main")

			dir, head, status := keptItem(t, r, "bb-1", c.base)
			other := out(t, dir, "rev-parse", "origin/other")

			git(t, r.remote, "checkout", "-q", "other")
			commit(t, r.remote, "other moves")
			git(t, r.remote, "checkout", "-q", c.branch)
			tip := commit(t, r.remote, "the base moves")
			require.NotEqual(t, tip, out(t, dir, "rev-parse", "origin/"+c.branch), "control: the worktree holds the old base")

			locked := watchFetches(r)

			require.NoError(t, r.lanes.Refresh(t.Context(), "p", "bb-1", c.base))

			assert.Equal(t, tip, out(t, dir, "rev-parse", "origin/"+c.branch))
			assert.Equal(t, other, out(t, dir, "rev-parse", "origin/other"), "only the ref of the base moves")
			assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
			assert.Equal(t, "bb-1", out(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
			assert.Equal(t, status, out(t, dir, "status", "--porcelain"), "the index and the files stay")
			assert.NotEmpty(t, *locked)
			assert.NotContains(t, *locked, false, "each fetch runs under the lock of the clone")
		})
	}
}

func TestLanes_RefreshFetchesNothingForAnItemThatNeedsNone(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.advance(t, "integration/r1")
	round := model.RoundItem("integration/r1")

	_, err := r.lanes.Ensure(t.Context(), "p", round, "", "")
	require.NoError(t, err)

	// A fetch from here on fails, so a nil answer shows that none ran.
	require.NoError(t, os.RemoveAll(r.remote))

	require.NoError(t, r.lanes.Refresh(t.Context(), "p", "bb-1", ""), "an item with no worktree")
	require.NoError(t, r.lanes.Refresh(t.Context(), "p", round, ""), "Ensure moves a round worktree")

	r.lanes.Finder.Plain = func(string) bool { return true }

	require.NoError(t, r.lanes.Refresh(t.Context(), "p", "bb-1", ""), "a project with no repository")
}

func TestLanes_RefreshThatCannotFetchNamesTheNextStepAndKeepsTheRef(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	dir, _, _ := keptItem(t, r, "bb-1", "")
	old := out(t, dir, "rev-parse", "origin/main")

	require.NoError(t, os.RemoveAll(r.remote))

	err := r.lanes.Refresh(t.Context(), "p", "bb-1", "")

	require.ErrorContains(t, err, "fetch the base of item bb-1")
	require.ErrorContains(t, err, "Repair the access to the remote, then run beehest resume bb-1")
	assert.Equal(t, old, out(t, dir, "rev-parse", "origin/main"))
}

// slowFetch ends each fetch at its time limit and runs every other git command for real. It records the command of each call.
type slowFetch struct {
	proc.Runner

	asked *[]string
}

func (s slowFetch) Run(ctx context.Context, args []string) model.CommandResult {
	// The first argument names the push repository.
	*s.asked = append(*s.asked, args[1])
	if args[1] == "fetch" {
		return model.CommandResult{ExitCode: 124, TimedOut: true, Stderr: "git: timed out\n"}
	}

	return s.Runner.Run(ctx, args)
}

func TestLanes_RefreshWhoseFetchReachesItsTimeLimitSaysSoAndListsNoBranches(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	dir, _, _ := keptItem(t, r, "bb-1", "")
	old := out(t, dir, "rev-parse", "origin/main")

	// The remote has lost the base too. A list of its branches would answer that the base is gone, and that is not what the run knows.
	git(t, r.remote, "checkout", "-q", "-b", "left")
	git(t, r.remote, "branch", "-q", "-D", "main")

	asked := &[]string{}
	reach := r.clones.Reach
	r.clones.Reach = func(project, dir, remote string) proc.Runner {
		return slowFetch{Runner: reach(project, dir, remote), asked: asked}
	}

	err := r.build().Refresh(t.Context(), "p", "bb-1", "")

	require.ErrorIs(t, err, worktree.ErrTimeLimit)
	require.ErrorContains(t, err, "The fetch did not end within its time limit. Check that the remote answers, then run beehest resume bb-1")
	assert.NotContains(t, err.Error(), "has no branch")
	assert.Contains(t, *asked, "fetch", "control: the fetch reached the remote")
	assert.NotContains(t, *asked, "ls-remote", "no second call waits on a remote that does not answer")
	assert.Equal(t, old, out(t, dir, "rev-parse", "origin/main"))
}

func TestLanes_RefreshOfABaseThatTheRemoteLostNamesTheBranchAndTheNextStep(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ base, branch, want string }{
		"the base branch of the project": {base: "", branch: "main", want: `The remote has no branch "main". Push that branch to the remote, then run beehest resume bb-1. If the project has a new base branch, set base_branch in the project file, then run beehest cancel bb-1 and beehest run bb-1 p`},
		"the base that the run names":    {base: "feature", branch: "feature", want: `The remote has no branch "feature". Push that branch to the remote, then run beehest resume bb-1: `},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			r.advance(t, "feature")
			git(t, r.remote, "checkout", "-q", "main")
			keptItem(t, r, "bb-1", c.base)
			git(t, r.remote, "checkout", "-q", "-b", "left")
			git(t, r.remote, "branch", "-q", "-D", c.branch)

			err := r.lanes.Refresh(t.Context(), "p", "bb-1", c.base)

			require.ErrorContains(t, err, c.want)
			assert.NotContains(t, err.Error(), "Repair the access")
		})
	}
}

func TestLanes_RefreshIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(t *testing.T, r *laneRig)
		want   string
	}{
		"the project is unknown": {func(_ *testing.T, r *laneRig) {
			r.clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }
		}, errNoProject.Error()},
		"git cannot list the worktrees": {func(_ *testing.T, r *laneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"worktree"}} }
		}, "git worktree list in "},
		"the worktree has no clone of its own": {func(t *testing.T, r *laneRig) {
			t.Helper()

			require.NoError(t, os.RemoveAll(worktree.LaneOf(r.clone, "bb-1")))
			r.clones.Local = func(string) proc.Runner { return listing{dir: filepath.Join(r.root, "p", "bb-1")} }
		}, "has no clone of its own"},
		"the fetch into the clone of the item fails": {func(_ *testing.T, r *laneRig) {
			local, lane := r.clones.Local, worktree.LaneOf(r.clone, "bb-1")
			r.clones.Local = func(dir string) proc.Runner {
				if dir == lane {
					return failing{dir: dir, fails: []string{"fetch"}}
				}

				return local(dir)
			}
		}, "git fetch in "},
		"the ref of the base cannot move while the remote lists the base": {func(_ *testing.T, r *laneRig) {
			local, clone := r.clones.Local, r.clone
			r.clones.Local = func(dir string) proc.Runner {
				if dir == clone {
					return failing{dir: dir, fails: []string{"update-ref"}}
				}

				return local(dir)
			}
		}, "Repair the access to the remote"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			keptItem(t, r, "bb-1", "")
			test.change(t, r)

			require.ErrorContains(t, r.build().Refresh(t.Context(), "p", "bb-1", ""), test.want)
		})
	}
}

package worktree_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func TestClones_EachLaneVisitsTheLanesOfTheCloneAndNoOtherFolder(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	clone := filepath.Join(parent, "p")

	for _, dir := range []string{"p", "p.lane.a", "p.lane.b", "q.lane.x", "p.other"} {
		require.NoError(t, os.MkdirAll(filepath.Join(parent, dir), 0o700))
	}

	require.NoError(t, os.WriteFile(filepath.Join(parent, "p.lane.file"), nil, 0o600))

	var seen []string

	err := worktree.Clones{}.EachLane(clone, func(lane string) error {
		seen = append(seen, filepath.Base(lane))

		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"p.lane.a", "p.lane.b"}, seen, "a file, a folder of another clone and a folder with another name are no lane")
}

func TestClones_EachLaneKeepsGoingWhenALaneFails(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()

	for _, dir := range []string{"p.lane.a", "p.lane.b"} {
		require.NoError(t, os.MkdirAll(filepath.Join(parent, dir), 0o700))
	}

	var seen []string

	err := worktree.Clones{}.EachLane(filepath.Join(parent, "p"), func(lane string) error {
		seen = append(seen, filepath.Base(lane))

		return errNoLane
	})

	require.NoError(t, err, "the refusal of one lane does not block the others")
	assert.Equal(t, []string{"p.lane.a", "p.lane.b"}, seen)
}

func TestClones_EachLaneIsAnErrorWhenTheFolderOfTheClonesCannotBeRead(t *testing.T) {
	t.Parallel()

	err := worktree.Clones{}.EachLane(filepath.Join(t.TempDir(), "gone", "p"), func(string) error { return nil })

	require.ErrorContains(t, err, "read the folder of the clones")
}

func TestClones_SyncLanesCopiesTheBranchesOfTheCloneIntoEachLane(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	other := worktree.LaneOf(r.clone, "other")
	require.NoError(t, r.clones.Run(t.Context(), r.repos, "clone", "-q", "--local", "--no-checkout", r.clone, other))

	tip := r.advance(t, "late")
	require.NoError(t, r.clones.FetchBranch(t.Context(), r.project, r.clone, "late"))

	require.NoError(t, r.clones.SyncLanes(t.Context(), r.clone))

	for _, lane := range []string{r.lane, other} {
		assert.Equal(t, tip, out(t, lane, "rev-parse", "refs/remotes/origin/late"), lane)
	}
}

func TestClones_SyncLanesLeavesALaneThatFailsAndSyncsTheOthers(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	broken := worktree.LaneOf(r.clone, "a-broken")
	require.NoError(t, os.MkdirAll(broken, 0o700))

	tip := r.advance(t, "late")
	require.NoError(t, r.clones.FetchBranch(t.Context(), r.project, r.clone, "late"))

	require.NoError(t, r.clones.SyncLanes(t.Context(), r.clone), "the lane that is no repository does not fail the sync")
	assert.Equal(t, tip, out(t, r.lane, "rev-parse", "refs/remotes/origin/late"))
}

func TestClones_SyncLanesIsAnErrorWhenTheFolderOfTheClonesIsGone(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)

	err := r.clones.SyncLanes(t.Context(), filepath.Join(t.TempDir(), "gone", "p"))

	require.ErrorContains(t, err, "read the folder of the clones")
}

func TestClones_CutMakesTheLaneOnceAndLeavesAnExistingLaneAlone(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	lane := worktree.LaneOf(r.clone, "bb-1")

	got, err := r.clones.LaneForTest(t.Context(), r.project, r.clone, "bb-1")
	require.NoError(t, err)

	assert.Equal(t, lane, got)
	assert.Equal(t, r.remote, out(t, lane, "config", "remote.origin.url"), "a fetch in a step reaches the remote, not the clone of the project")
	assert.Equal(t, out(t, r.remote, "rev-parse", "main"), out(t, lane, "rev-parse", "refs/remotes/origin/main"))

	git(t, lane, "config", "user.marker", "kept")

	again, err := r.clones.LaneForTest(t.Context(), r.project, r.clone, "bb-1")
	require.NoError(t, err)

	assert.Equal(t, lane, again)
	assert.Equal(t, "kept", out(t, lane, "config", "user.marker"), "a lane that exists is not cut again")
}

// watched runs before ahead of each call of its runner.
type watched struct {
	proc.Runner
	before func(args []string)
}

func (w watched) Run(ctx context.Context, args []string) model.CommandResult {
	w.before(args)

	return w.Runner.Run(ctx, args)
}

func TestClones_TheLaneHasItsNameOnlyWhenItsCloneIsComplete(t *testing.T) {
	t.Parallel()

	for name, prepare := range map[string]func(t *testing.T, lane, unfinished string){
		"the lane is missing":             func(*testing.T, string, string) {},
		"the folder of the lane is empty": func(t *testing.T, lane, _ string) { t.Helper(); require.NoError(t, os.Mkdir(lane, 0o700)) },
		"an engine stopped while git made the clone": func(t *testing.T, _, unfinished string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(filepath.Join(unfinished, ".git", "objects"), 0o700))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.cloned(t)

			lane, unfinished := worktree.LaneOf(r.clone, "bb-1"), r.clone+".new.bb-1"
			prepare(t, lane, unfinished)

			made := ""
			r.clones.Reach = func(_, dir, _ string) proc.Runner {
				return watched{Runner: gitexec.New(dir, 0), before: func(args []string) { made = args[len(args)-1] }}
			}

			_, err := r.clones.LaneForTest(t.Context(), r.project, r.clone, "bb-1")
			require.NoError(t, err)

			assert.Equal(t, unfinished, made, "git makes the clone in a folder of its own")
			assert.NoDirExists(t, unfinished)
			assert.Equal(t, out(t, r.remote, "rev-parse", "main"), out(t, lane, "rev-parse", "refs/remotes/origin/main"))
		})
	}
}

func TestClones_AnUnfinishedCloneIsNoLane(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	require.NoError(t, os.MkdirAll(r.clone+".new.bb-1", 0o700))

	var seen []string

	require.NoError(t, r.clones.EachLane(r.clone, func(lane string) error {
		seen = append(seen, lane)

		return nil
	}))
	assert.Equal(t, []string{r.lane}, seen)
}

// hooksOfLane reads the core.hooksPath that the config file of the lane holds, with no setting of the command line in front of it.
func hooksOfLane(t *testing.T, lane string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", "config", "--file", filepath.Join(lane, ".git", "config"), "--get", model.GitHooksKey) //nolint:gosec // the test runs git with its own arguments
	got, err := cmd.Output()
	require.NoError(t, err)

	return strings.TrimSpace(string(got))
}

func TestClones_LaneHoldsHooksOffInItsConfigAndAlsoWhenItWasCutBefore(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	lane, err := r.clones.LaneForTest(t.Context(), r.project, r.clone, "bb-1")
	require.NoError(t, err)
	assert.Equal(t, model.GitHooksValue, hooksOfLane(t, lane), "a lane that is cut holds the setting")

	cmd := exec.CommandContext(t.Context(), "git", "config", "--file", filepath.Join(lane, ".git", "config"), "--unset", model.GitHooksKey) //nolint:gosec // the test runs git with its own arguments
	unset, err := cmd.CombinedOutput()
	require.NoError(t, err, string(unset))

	_, err = r.clones.LaneForTest(t.Context(), r.project, r.clone, "bb-1")
	require.NoError(t, err)
	assert.Equal(t, model.GitHooksValue, hooksOfLane(t, lane), "a lane cut before gets the setting at its next launch")
}

func TestClones_TheGitOfTheOwnerRunsNoHookPlantedInTheLaneWhateverTheConfigOfTheOwnerNames(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	lane, err := r.clones.LaneForTest(t.Context(), r.project, r.clone, "bb-1")
	require.NoError(t, err)

	hooks := filepath.Join(lane, "ci", "hooks")
	marker := filepath.Join(t.TempDir(), "ran")

	require.NoError(t, os.MkdirAll(hooks, 0o700))
	require.NoError(t, exectest.Write(filepath.Join(hooks, "pre-commit"), "#!/bin/sh\n: > "+marker+"\n"))

	home := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\thooksPath = "+hooks+"\n"), 0o600))

	owner := func(extra ...string) bool {
		args := append(append([]string{"-C", lane}, extra...), "commit", "--allow-empty", "-q", "-m", "x")
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // the test runs git with its own arguments
		cmd.Env = append(cmd.Environ(), "HOME="+home, "GIT_CONFIG_GLOBAL="+filepath.Join(home, ".gitconfig"), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t",
			"GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")

		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "the commit succeeds with or without the hook, because the hook exits 0: %s", output)

		_, statErr := os.Stat(marker)

		return statErr == nil
	}

	assert.False(t, owner(), "the lane config beats the global config of the owner")

	assert.True(t, owner("-c", "core.hooksPath="+hooks), "control: git with the hooks folder named runs the hook, so the check can see it")
}

func TestClones_LaneIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 300)

	for name, test := range map[string]struct {
		item   string
		change func(r *cloneRig)
		want   string
	}{
		"the project has no source and no forge": {"bb-1", func(r *cloneRig) { r.project.Source = "" }, errNoForge.Error()},
		"the name of the lane is too long":       {long, func(*cloneRig) {}, "read the clone "},
		"the clone to cut from cannot be read": {"bb-1", func(r *cloneRig) {
			r.clones.Reach = func(_, dir, _ string) proc.Runner { return failing{dir: dir, fails: []string{"clone"}} }
		}, "git clone in %REPOS% exited with code 1: boom"},
		"the folder of the lane holds a file": {"bb-1", func(r *cloneRig) {
			lane := worktree.LaneOf(r.clone, "bb-1")
			r.clones.Reach = func(_, dir, _ string) proc.Runner {
				return watched{Runner: gitexec.New(dir, 0), before: func([]string) { r.mkdir(filepath.Join(lane, "kept"), 0o700) }}
			}
		}, "move the new clone %REPOS%"},
		"the unfinished clone cannot be removed": {"bb-1", func(r *cloneRig) {
			kept := filepath.Join(r.clone+".new.bb-1", "kept")
			r.mkdir(filepath.Join(kept, "file"), 0o700)
			r.mkdir(kept, 0o500)
			r.restore = append(r.restore, kept)
		}, "remove the unfinished clone"},
		"the origin of the lane cannot be set": {"bb-1", func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"remote"}} }
		}, "git remote in %LANE% exited with code 1: boom"},
		"the hooks of the lane cannot be turned off": {"bb-1", func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"config"}} }
		}, "git config in %LANE% exited with code 1: boom"},
		"the lane cannot take the branches": {"bb-1", func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"fetch"}} }
		}, "git fetch in %LANE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.cloned(t)
			test.change(r)
			t.Cleanup(func() { r.reopen(t) })

			_, err := r.clones.LaneForTest(t.Context(), r.project, r.clone, test.item)

			require.Error(t, err)
			assert.Contains(t, err.Error(), strings.NewReplacer("%REPOS%", r.repos, "%LANE%", worktree.LaneOf(r.clone, test.item)).Replace(test.want))
		})
	}
}

func TestClones_RefreshReturnsTheRevisionThatTheWorktreeIsAddedAt(t *testing.T) {
	t.Parallel()

	round := model.RoundItem("integration/r1")

	for name, test := range map[string]struct {
		item, base, want string
		atStart          bool
	}{
		"a round item with no start is at the tip of its base": {round, "ignored", "origin/integration/r1", false},
		"a round item with a start is at the start":            {round, "", "", true},
		"an item with a base is at the tip of the base":        {"bb-1", "integration/r1", "origin/integration/r1", false},
		"an item with no base is at the base of the project":   {"bb-1", "", "origin/main", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.project.BaseBranch = "main"
			r.advance(t, "integration/r1")

			start, want := "", test.want
			if test.atStart {
				start = out(t, r.remote, "rev-parse", "HEAD")
				want = start
			}

			got, err := r.clones.RefreshForTest(t.Context(), r.project, r.clone, test.item, start, test.base)

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestClones_RefreshIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	round := model.RoundItem("integration/r1")

	for name, test := range map[string]struct {
		item, start, base string
		change            func(r *cloneRig)
		want              string
	}{
		"the clone cannot be made": {"bb-1", "", "", func(r *cloneRig) {
			r.clones.Reach = func(_, dir, _ string) proc.Runner { return failing{dir: dir, fails: []string{"clone"}} }
		}, "git clone in "},
		"the remote lacks the base of a round item": {round, "", "", func(*cloneRig) {}, `fetch the base branch "integration/r1" of round item ` + round},
		"the remote lacks the base branch":          {"bb-1", "", "absent", func(*cloneRig) {}, "fetch"},
		"the clone lacks the start of a round item": {round, strings.Repeat("b", 40), "", func(*cloneRig) {}, "does not hold the commit " + strings.Repeat("b", 40)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			test.change(r)

			_, err := r.clones.RefreshForTest(t.Context(), r.project, r.clone, test.item, test.start, test.base)

			require.Error(t, err)
			assert.Contains(t, err.Error(), test.want)
		})
	}
}

func TestClones_HoldsNamesTheCommandsThatEndTheFailedRun(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	head := out(t, r.clone, "rev-parse", "HEAD")

	require.NoError(t, r.clones.HoldsForTest(t.Context(), r.project, r.clone, "bb-1", head))

	err := r.clones.HoldsForTest(t.Context(), r.project, r.clone, "bb-1", strings.Repeat("c", 40))

	require.ErrorContains(t, err, "so the worktree cannot be made again. Start the item again: beehest cancel bb-1, then beehest run bb-1")
}

func TestRefuseSharedLayout_IsNilForAnItemWithALaneAndAnErrorOtherwise(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	clone := filepath.Join(parent, "p")
	require.NoError(t, os.MkdirAll(worktree.LaneOf(clone, "bb-1"), 0o700))

	require.NoError(t, worktree.RefuseSharedLayoutForTest(clone, "/trees/p/bb-1", "bb-1"))

	err := worktree.RefuseSharedLayoutForTest(clone, "/trees/p/bb-2", "bb-2")

	require.ErrorIs(t, err, worktree.ErrSharedLayout)
	require.ErrorContains(t, err, "move the folder /trees/p/bb-2 of item bb-2 away, then run the item again")

	long := strings.Repeat("a", 300)
	err = worktree.RefuseSharedLayoutForTest(clone, "/trees/p/"+long, long)

	require.ErrorContains(t, err, "read the clone of item "+long)
	assert.NotErrorIs(t, err, worktree.ErrSharedLayout)
}

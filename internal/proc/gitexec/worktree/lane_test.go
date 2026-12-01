package worktree_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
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
		"the origin of the lane cannot be set": {"bb-1", func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"remote"}} }
		}, "git remote in %LANE% exited with code 1: boom"},
		"the lane cannot take the branches": {"bb-1", func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"fetch"}} }
		}, "git fetch in %LANE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.cloned(t)
			test.change(r)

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

	require.ErrorContains(t, err, "End the failed run first: beehest cancel bb-1. Start the item again: beehest run bb-1")
}

func TestRefuseSharedLayout_IsNilForAnItemWithALaneAndAnErrorOtherwise(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	clone := filepath.Join(parent, "p")
	require.NoError(t, os.MkdirAll(worktree.LaneOf(clone, "bb-1"), 0o700))

	require.NoError(t, worktree.RefuseSharedLayoutForTest(clone, "/trees/p/bb-1", "bb-1"))

	err := worktree.RefuseSharedLayoutForTest(clone, "/trees/p/bb-2", "bb-2")

	require.ErrorIs(t, err, worktree.ErrSharedLayout)
	require.ErrorContains(t, err, "git -C "+clone+" worktree remove --force /trees/p/bb-2")

	long := strings.Repeat("a", 300)
	err = worktree.RefuseSharedLayoutForTest(clone, "/trees/p/"+long, long)

	require.ErrorContains(t, err, "read the clone of item "+long)
	assert.NotErrorIs(t, err, worktree.ErrSharedLayout)
}

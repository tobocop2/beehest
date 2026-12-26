package worktree_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

const (
	roundItem   = "round/integration/r1"
	trackerItem = "12"
)

// newRoundLaneRig is the laneRig of a remote that holds the base branch of the round item.
func newRoundLaneRig(t *testing.T) *laneRig {
	t.Helper()

	r := newLaneRig(t)
	r.advance(t, "integration/r1")

	return r
}

// ensure makes the worktree of the item of the rig.
func (r *laneRig) ensure(t *testing.T, item string) string {
	t.Helper()

	dir, err := r.lanes.Ensure(t.Context(), "p", item, "", "")
	require.NoError(t, err)

	return dir
}

// failingIn returns the Lanes of the rig with the git of the folder dir failing for the named commands. Every other folder runs the real git.
func (r *laneRig) failingIn(dir string, fails ...string) worktree.Lanes {
	r.clones.Local = func(folder string) proc.Runner {
		if folder == dir {
			return failing{dir: folder, fails: fails}
		}

		return gitexec.New(folder, 0)
	}

	return r.build()
}

// pruneRefusedIn returns the Lanes of the rig with the git of the folder dir refusing worktree prune. Every other git command runs for real.
func (r *laneRig) pruneRefusedIn(dir string) worktree.Lanes {
	r.clones.Local = func(folder string) proc.Runner {
		if folder == dir {
			return pruneRefused{dir: folder}
		}

		return gitexec.New(folder, 0)
	}

	return r.build()
}

// removeTree takes the worktree dir of the item away and leaves its commits in the lane of the item, as a release does.
func (r *laneRig) removeTree(t *testing.T, item, dir string) {
	t.Helper()

	git(t, worktree.LaneOf(r.clone, item), "worktree", "remove", "--force", dir)
}

// workIn makes a commit in the worktree dir and returns its id.
func workIn(t *testing.T, dir, name string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	git(t, dir, "add", name)
	git(t, dir, "commit", "-q", "-m", name)

	return out(t, dir, "rev-parse", "HEAD")
}

// assertCleanAt asserts that the worktree dir is clean, detached and at the commit want.
func assertCleanAt(t *testing.T, dir, want string) {
	t.Helper()

	assert.Empty(t, out(t, dir, "status", "--porcelain", "--ignored"), "the new worktree holds no file of the old one")
	assert.Equal(t, want, out(t, dir, "rev-parse", "HEAD"))
	assert.Equal(t, "HEAD", out(t, dir, "rev-parse", "--abbrev-ref", "HEAD"), "the new worktree is detached")
}

func TestLanes_PlaceCutsAMissingRoundWorktreeDetachedAtTheHeadAndNeverAtTheTipOfTheBase(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)

	head := workIn(t, dir, "one")
	workIn(t, dir, "two")
	r.removeTree(t, roundItem, dir)
	commit(t, r.remote, "later")

	require.NoError(t, r.lanes.Place(t.Context(), "p", roundItem, head, ""))

	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
	assert.Empty(t, out(t, dir, "branch", "--show-current"), "the round worktree is detached")
	assert.Equal(t, head, out(t, dir, "rev-parse", worktree.PlacedMark), "the head is the commit that the worktree was placed at")
}

func TestLanes_PlaceMovesAKeptRoundWorktreeBackToTheHeadWhenARemoteBranchHoldsTheWorkItLeaves(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)

	head := workIn(t, dir, "one")
	workIn(t, dir, "two")
	git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/saved")

	require.NoError(t, r.lanes.Place(t.Context(), "p", roundItem, head, ""))

	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
	assert.NoDirExists(t, r.kept(roundItem), "the remote holds the work, so nothing moved to the kept folder")
}

func TestLanes_PlaceKeepsAKeptRoundWorktreeThatIsAlreadyAtTheHeadEvenWhenNoRemoteBranchHoldsIt(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)

	head := workIn(t, dir, "one")

	require.NoError(t, r.lanes.Place(t.Context(), "p", roundItem, head, ""), "the work of the steps before the fork is what the fork starts from")

	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
	assert.NoDirExists(t, r.kept(roundItem))
}

func TestLanes_PlaceMovesAKeptRoundWorktreeWhoseLaterCommitsNoRemoteBranchHoldsToTheKeptFolder(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)

	head := workIn(t, dir, "one")
	later := workIn(t, dir, "two")

	require.NoError(t, r.lanes.Place(t.Context(), "p", roundItem, head, ""))

	assertCleanAt(t, dir, head)
	assert.Equal(t, later, out(t, filepath.Join(r.kept(roundItem), "1"), "rev-parse", "HEAD"), "the kept worktree holds the commit that the move would lose")
}

func TestLanes_PlaceMovesARoundWorktreeWithChangesToTheKeptFolderAndRefusesATrackerWorktreeWithChanges(t *testing.T) {
	t.Parallel()

	for _, item := range []string{roundItem, trackerItem} {
		r := newRoundLaneRig(t)
		dir := r.ensure(t, item)

		head := workIn(t, dir, "one")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))

		err := r.lanes.Place(t.Context(), "p", item, head, item+"-r2")

		if item == trackerItem {
			require.ErrorIs(t, err, worktree.ErrKeptChanges, "a tracker worktree holds a branch, so it stays where it is")
			require.ErrorContains(t, err, "changes that the run before the fork left. Save what you need")
			require.ErrorContains(t, err, "git -C "+worktree.LaneOf(r.clone, item)+" worktree remove --force "+dir, "the error names the command that removes the worktree")
			assert.FileExists(t, filepath.Join(dir, "stray.txt"))

			continue
		}

		require.NoError(t, err)
		assertCleanAt(t, dir, head)
		assert.FileExists(t, filepath.Join(r.kept(item), "1", "stray.txt"))
	}
}

func TestLanes_PlaceRefusesACommitThatTheCloneDoesNotHoldAndNamesIt(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	r.ensure(t, roundItem)

	const missing = "0123456789012345678901234567890123456789"

	err := r.lanes.Place(t.Context(), "p", roundItem, missing, "")

	require.ErrorContains(t, err, missing)
	require.ErrorIs(t, err, worktree.ErrNoForkCommit, "the caller names the commands that start the item again")
}

func TestLanes_PlaceGivesATrackerItemABranchOfItsOwnAtTheHeadAndLeavesTheBranchOfTheItem(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := workIn(t, dir, "one")
	later := workIn(t, dir, "two")

	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"))

	assert.Equal(t, "12-r2", out(t, dir, "branch", "--show-current"))
	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
	assert.Equal(t, later, out(t, dir, "rev-parse", "refs/heads/"+model.ItemBranch(trackerItem)), "the old branch keeps its commits")

	workIn(t, dir, "three")

	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"), "a second try of the same attempt starts again at the head")
	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
}

func TestLanes_PlaceCutsAMissingTrackerWorktreeOnTheBranchOfTheAttempt(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := workIn(t, dir, "one")
	r.removeTree(t, trackerItem, dir)

	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"))

	assert.Equal(t, "12-r2", out(t, dir, "branch", "--show-current"))
	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))

	r.removeTree(t, trackerItem, dir)

	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"), "the branch of a try that failed is cut again")
	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
}

func TestLanes_PlaceCutsATrackerWorktreeAgainThatSomeoneRemovedWithItsRecordKept(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := workIn(t, dir, "one")
	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"))
	require.NoError(t, os.RemoveAll(dir))

	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"))

	assert.Equal(t, "12-r2", out(t, dir, "branch", "--show-current"))
	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
}

func TestLanes_PlaceRefusesAFolderThatGitDoesNotList(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	first, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	head := out(t, first, "rev-parse", "HEAD")
	require.NoError(t, os.RemoveAll(first))
	writeIn(t, first)

	lanes := r.build()
	lanes.Finder.Git = func(string) proc.Runner { return gitexec.New(r.remote, 0) }

	require.ErrorIs(t, lanes.Place(t.Context(), "p", "bb-1", head, "beehest/bb-1-2"), worktree.ErrNotListed)
}

func TestLanes_PlaceFindsNothingToPlaceInAProjectWithNoRepositoryAndTakesNoLock(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	lanes := r.build()
	lanes.Finder.Plain = func(string) bool { return true }

	require.NoError(t, lanes.Place(t.Context(), "p", trackerItem, "abc", "12-r2"))

	assert.NoDirExists(t, filepath.Join(r.root, "p"), "no folder was made")
	assert.Empty(t, r.held, "the lock of the clone was not taken")
}

func TestLanes_PlaceRefusesAnUnknownProject(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	r.clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }

	require.ErrorIs(t, r.build().Place(t.Context(), "nope", trackerItem, "abc", "12-r2"), errNoProject)
	assert.Empty(t, r.held, "the lock of the clone was not taken")
}

func TestLanes_PlaceRefusesAFolderThatCannotBeRead(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	loop := r.ensure(t, "loop")

	head := workIn(t, loop, "one")
	r.removeTree(t, "loop", loop)
	require.NoError(t, os.Symlink(loop, loop))

	require.ErrorContains(t, r.lanes.Place(t.Context(), "p", "loop", head, "loop-r2"), "read the folder")
}

func TestLanes_PlaceRefusesANewWorktreeWhenTheDiskIsUnderTheFloor(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := workIn(t, dir, "one")
	r.removeTree(t, trackerItem, dir)
	r.diskErr = errNoDisk

	err := r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2")

	require.ErrorIs(t, err, errNoDisk)
	require.ErrorContains(t, err, "place the worktree of item 12")
	assert.NoDirExists(t, dir)
}

func TestLanes_PlaceRefusesWhenGitCannotReadTheStatusOfATrackerWorktree(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := out(t, dir, "rev-parse", "HEAD")

	require.ErrorContains(t, r.failingIn(dir, "status").Place(t.Context(), "p", trackerItem, head, "12-r2"), "git status in "+dir+" exited with code 1: boom")
}

func TestLanes_PlaceRefusesWhenGitCannotCheckTheTrackerBranchOut(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := out(t, dir, "rev-parse", "HEAD")

	require.ErrorContains(t, r.failingIn(dir, "checkout").Place(t.Context(), "p", trackerItem, head, "12-r2"), "git checkout in "+dir+" exited with code 1: boom")
}

func TestLanes_PlaceRefusesWhenTheFolderOfTheWorktreesCannotBeWritten(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := workIn(t, dir, "one")
	r.removeTree(t, trackerItem, dir)
	require.NoError(t, os.RemoveAll(filepath.Join(r.root, "p")))
	require.NoError(t, exectest.ChmodFolder(r.root, 0o500))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(r.root, 0o700)) })

	require.ErrorContains(t, r.lanes.Place(t.Context(), "p", trackerItem, head, "12-r2"), "make the folder for the worktree of item 12")
}

func TestLanes_PlaceRefusesWhenGitCannotDropTheRecordOfARemovedTrackerWorktree(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)

	head := workIn(t, dir, "one")
	require.NoError(t, os.RemoveAll(dir))
	lane := worktree.LaneOf(r.clone, trackerItem)

	require.ErrorContains(t, r.pruneRefusedIn(lane).Place(t.Context(), "p", trackerItem, head, "12-r2"), "git worktree in "+lane+" exited with code 1: boom")
}

func TestLanes_PlaceOfAKeptRoundWorktreeIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		fails string
		work  bool
		want  string
	}{
		"git cannot read the status":       {fails: "status", want: "git status in %TREE% exited with code 1: boom"},
		"git cannot list the commits":      {fails: "log", want: "git log in %TREE% exited with code 1: boom"},
		"git cannot check the head out":    {fails: "checkout", want: "git checkout in %TREE% exited with code 1: boom"},
		"git cannot mark the placed head":  {fails: "update-ref", want: "git update-ref in %TREE% exited with code 1: boom"},
		"git refuses the move of the tree": {fails: "worktree", work: true, want: "The move to %KEPT%/1 failed: git worktree in %LANE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newRoundLaneRig(t)
			dir := r.ensure(t, roundItem)
			head := out(t, dir, "rev-parse", "HEAD")

			if test.work {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))
			}

			lane := worktree.LaneOf(r.clone, roundItem)
			folder := dir

			if test.fails == "worktree" {
				folder = lane
			}

			err := r.failingIn(folder, test.fails).Place(t.Context(), "p", roundItem, head, "")

			require.Error(t, err)
			want := test.want
			for from, to := range map[string]string{"%TREE%": dir, "%LANE%": lane, "%KEPT%": r.kept(roundItem)} {
				want = strings.ReplaceAll(want, from, to)
			}

			assert.Contains(t, err.Error(), want)

			if test.work {
				require.ErrorIs(t, err, worktree.ErrKeptChanges)
				assert.FileExists(t, filepath.Join(dir, "stray.txt"), "the worktree stays where it is")
			}
		})
	}
}

func TestLanes_PlaceOfAKeptRoundWorktreeWithWorkIsAnErrorWhenTheKeptFolderCannotBeUsed(t *testing.T) {
	t.Parallel()

	t.Run("the disk is under the floor", func(t *testing.T) {
		t.Parallel()

		r := newRoundLaneRig(t)
		dir := r.ensure(t, roundItem)
		head := out(t, dir, "rev-parse", "HEAD")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))
		r.diskErr = errNoDisk

		err := r.lanes.Place(t.Context(), "p", roundItem, head, "")

		require.ErrorIs(t, err, errNoDisk)
		require.ErrorContains(t, err, "add the worktree of item "+roundItem)
		assert.FileExists(t, filepath.Join(dir, "stray.txt"))
	})

	t.Run("the kept folder cannot be read", func(t *testing.T) {
		t.Parallel()

		r := newRoundLaneRig(t)
		dir := r.ensure(t, roundItem)
		head := out(t, dir, "rev-parse", "HEAD")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(r.root), worktree.KeptFolder), []byte("a file"), 0o600))

		require.ErrorContains(t, r.lanes.Place(t.Context(), "p", roundItem, head, ""), "read the kept folder of item "+roundItem)
	})

	t.Run("the kept folder cannot be made", func(t *testing.T) {
		t.Parallel()

		r := newRoundLaneRig(t)
		dir := r.ensure(t, roundItem)
		head := out(t, dir, "rev-parse", "HEAD")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))

		parent := filepath.Join(filepath.Dir(r.root), worktree.KeptFolder)
		require.NoError(t, os.MkdirAll(parent, 0o700))
		require.NoError(t, exectest.ChmodFolder(parent, 0o500))
		t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(parent, 0o700)) })

		require.ErrorContains(t, r.lanes.Place(t.Context(), "p", roundItem, head, ""), "make the kept folder of item "+roundItem)
	})
}

func TestLanes_KeptListsTheFoldersThatNewAttemptsMovedAwayAndNoneForAnItemWithNone(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)

	none, err := r.lanes.Kept(t.Context(), "p", roundItem)
	require.NoError(t, err)
	assert.Empty(t, none, "an item that moved no worktree has no kept folder")
	assert.NotNil(t, none, "the list is empty and not nil")

	for range 2 {
		dir := r.ensure(t, roundItem)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("stray"), 0o600))
	}

	r.ensure(t, roundItem)

	listed, err := r.lanes.Kept(t.Context(), "p", roundItem)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(r.kept(roundItem), "1"), filepath.Join(r.kept(roundItem), "2")}, listed, "the second move takes folder 2, and folder 1 stays")
}

func TestLanes_KeptIsAnErrorWhenTheKeptFolderCannotBeRead(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(r.root), worktree.KeptFolder), []byte("a file"), 0o600))

	got, err := r.lanes.Kept(t.Context(), "p", roundItem)

	require.ErrorContains(t, err, "read the kept folder of item "+roundItem)
	assert.Nil(t, got)
}

func TestLanes_ReuseMovesACleanWorktreeInPlaceAndMarksTheCommit(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)
	lane := worktree.LaneOf(r.clone, roundItem)
	tip := commit(t, r.remote, "later")
	git(t, lane, "fetch", "-q", r.remote, "integration/r1:refs/remotes/origin/integration/r1")

	require.NoError(t, r.lanes.Reuse(t.Context(), "p", lane, dir, roundItem, "origin/integration/r1"))

	assertCleanAt(t, dir, tip)
	assert.Equal(t, tip, out(t, dir, "rev-parse", worktree.PlacedMark), "the commit that the worktree moved to is marked")
	assert.NoDirExists(t, r.kept(roundItem))
}

func TestLanes_ReuseMovesAWorktreeThatHoldsWorkWholeToTheKeptFolderAndAddsACleanOne(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)
	lane := worktree.LaneOf(r.clone, roundItem)
	first := out(t, dir, "rev-parse", "HEAD")
	work := workIn(t, dir, "one")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))

	require.NoError(t, r.lanes.Reuse(t.Context(), "p", lane, dir, roundItem, first))

	assertCleanAt(t, dir, first)

	kept := filepath.Join(r.kept(roundItem), "1")
	assert.Equal(t, work, out(t, kept, "rev-parse", "HEAD"), "the kept worktree holds the commit")
	assert.FileExists(t, filepath.Join(kept, "stray.txt"), "the kept worktree holds the untracked file")
	assert.Equal(t, []string{"p"}, r.disks[len(r.disks)-1:], "the disk floor is read for the clean worktree that takes its place")
}

func TestLanes_ReuseNeverCountsTheCommitsThatAKeptRevisionHolds(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)
	lane := worktree.LaneOf(r.clone, roundItem)
	head := workIn(t, dir, "one")
	later := workIn(t, dir, "two")

	require.NoError(t, r.lanes.Reuse(t.Context(), "p", lane, dir, roundItem, head, later))

	assertCleanAt(t, dir, head)
	assert.NoDirExists(t, r.kept(roundItem), "the commit that the keep holds is no work to keep")
}

func TestLanes_EnsureDoesNotKeepTheCommitItPlacedWhenAForcePushTookItOffTheRemote(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, roundItem)

	git(t, r.remote, "reset", "-q", "--hard", "main")
	tip := commit(t, r.remote, "rewritten")

	again := r.ensure(t, roundItem)

	assert.Equal(t, dir, again)
	assertCleanAt(t, again, tip)
	assert.NoDirExists(t, r.kept(roundItem), "the commit that beehest placed the worktree at is no work of the item")
}

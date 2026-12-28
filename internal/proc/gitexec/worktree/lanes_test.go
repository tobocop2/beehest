package worktree_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var errNoDisk = errors.New("the disk is under the floor")

// listing is a git runner that lists dir as a worktree of the repository, whatever it is asked.
type listing struct{ dir string }

func (l listing) Run(context.Context, []string) model.CommandResult {
	return model.CommandResult{Stdout: "worktree " + l.dir + "\n"}
}

// laneRig is the cloneRig with the Lanes over it. The Lanes read the disk and the lock through functions that record their calls.
// locked tells whether the lock of the clone is held; lockedAt holds its value at each read of the disk.
type laneRig struct {
	*cloneRig
	root     string
	lanes    worktree.Lanes
	locked   bool
	lockedAt []bool
	disks    []string
	diskErr  error
}

// kept returns the kept folder of the item of the rig.
func (r *laneRig) kept(item string) string {
	return filepath.Join(filepath.Dir(r.root), worktree.KeptFolder, "p", model.SafeName(item))
}

// placedMarkOf asks git for the placed mark of the worktree dir.
func placedMarkOf(t *testing.T, dir string) model.CommandResult {
	t.Helper()

	return gitexec.New(dir, 0).Run(t.Context(), []string{"rev-parse", "--verify", "--quiet", worktree.PlacedMark})
}

func newLaneRig(t *testing.T) *laneRig {
	t.Helper()

	c := newCloneRig(t)
	c.project.BaseBranch = "main"

	r := &laneRig{cloneRig: c, root: filepath.Join(t.TempDir(), "trees")}

	hold := c.clones.Hold
	c.clones.Hold = func(ctx context.Context, project string, fn func(clone string) error) error {
		r.locked = true
		defer func() { r.locked = false }()

		return hold(ctx, project, fn)
	}

	r.lanes = r.build()

	return r
}

// build returns the Lanes over the current Clones of the rig, so a test that changes the Clones builds them again.
func (r *laneRig) build() worktree.Lanes {
	return worktree.Lanes{
		Clones: r.clones,
		Finder: worktree.Finder{Root: r.root, Git: r.clones.Local, Hold: r.clones.Hold, Plain: func(string) bool { return false }},
		Root:   r.root,
		Disk: func(_ context.Context, project string) error {
			r.disks = append(r.disks, project)
			r.lockedAt = append(r.lockedAt, r.locked)

			return r.diskErr
		},
	}
}

// resolved returns the path with its links resolved, as git prints it.
func resolved(t *testing.T, path string) string {
	t.Helper()

	abs, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)

	return abs
}

// commit adds an empty commit to the branch that dir has checked out and returns it.
func commit(t *testing.T, dir, message string) string {
	t.Helper()

	git(t, dir, "commit", "-q", "--allow-empty", "-m", message)

	return out(t, dir, "rev-parse", "HEAD")
}

func TestLanes_EnsureAddsTheWorktreeOfAnItemOnItsOwnBranchInALaneOfItsOwn(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	lane := worktree.LaneOf(r.clone, "bb-1")

	assert.Equal(t, filepath.Join(r.root, "p", "bb-1"), dir)
	assert.Equal(t, model.ItemBranch("bb-1"), out(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, out(t, r.remote, "rev-parse", "main"), out(t, dir, "rev-parse", "HEAD"), "the branch starts at the tip of the base branch of the project")
	assert.Equal(t, r.remote, out(t, lane, "config", "remote.origin.url"), "a fetch in a step reaches the remote, not the clone of the project")
	assert.Equal(t, resolved(t, filepath.Join(lane, ".git")), resolved(t, out(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")), "the worktree belongs to the lane")
	assert.Equal(t, []string{"p"}, r.disks, "the disk floor is read once for the new worktree")
	assert.Equal(t, []bool{true}, r.lockedAt, "the add runs under the lock of the clone")
	assert.NotZero(t, placedMarkOf(t, dir).ExitCode, "an item that is no round item has no placed mark")
}

// linksOf returns the number of names of each object file of dir. It leaves out the lock that the background maintenance of git makes and removes.
func linksOf(t *testing.T, dir string) map[string]uint64 {
	t.Helper()

	links := map[string]uint64{}
	objects := filepath.Join(dir, ".git", "objects")
	lock := filepath.Join(objects, "maintenance.lock")

	require.NoError(t, filepath.WalkDir(objects, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path == lock {
			return err
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		stat, ok := info.Sys().(*syscall.Stat_t)
		require.True(t, ok)

		links[strings.TrimPrefix(path, objects)] = uint64(stat.Nlink) //nolint:unconvert // Nlink is 16 bits wide on macOS and 64 bits wide on Linux

		return nil
	}))
	require.NotEmpty(t, links, "the repository has object files")

	return links
}

func TestLanes_EnsureMakesALaneThatSharesNoObjectFile(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	_, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	for file, links := range linksOf(t, worktree.LaneOf(r.clone, "bb-1")) {
		assert.Equal(t, uint64(1), links, file)
	}
}

func TestLanes_EnsureKeepsALaneThatSharesItsObjectFiles(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	_, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	lane := worktree.LaneOf(r.clone, "bb-2")
	git(t, r.repos, "clone", "-q", "--local", "--no-checkout", r.clone, lane)

	before := linksOf(t, lane)
	for file, links := range before {
		require.Greater(t, links, uint64(1), "control: the lane shares %s", file)
	}

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-2", "", "")
	require.NoError(t, err)

	assert.Equal(t, before, linksOf(t, lane), "the lane is not made again")
	assert.Equal(t, out(t, r.remote, "rev-parse", "main"), out(t, dir, "rev-parse", "HEAD"))
}

func TestLanes_EnsureFindsTheWorktreeAgainAndChangesNothing(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	first, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	work := commit(t, first, "work")

	again, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	assert.Equal(t, first, again)
	assert.Equal(t, work, out(t, again, "rev-parse", "HEAD"), "the commits of the item stay")
	assert.Equal(t, []string{"p"}, r.disks, "a resume reads no disk")
	assert.NoDirExists(t, r.kept("bb-1"), "an item that is no round item has no tip to move to")
}

func TestLanes_EnsureUsesTheBranchOfAnItemWhoseWorktreeWasRemovedAndPrunesFirst(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	first, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	work := commit(t, first, "work")
	require.NoError(t, os.RemoveAll(first))

	again, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	assert.Equal(t, first, again)
	assert.Equal(t, work, out(t, again, "rev-parse", "HEAD"), "the worktree is made again on the branch that holds the earlier commits, which the record of the removed folder held until the prune")
}

func TestLanes_EnsureCutsAnItemFromTheBaseThatTheCallerNames(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	tip := r.advance(t, "feature")

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "feature")
	require.NoError(t, err)

	assert.Equal(t, tip, out(t, dir, "rev-parse", "HEAD"))

	missing, err := r.lanes.Ensure(t.Context(), "p", "bb-2", "", "absent")

	require.Error(t, err, "a base that the remote lacks is an error")
	assert.Empty(t, missing)
}

func TestLanes_EnsureAddsTheWorktreeOfARoundItemDetachedAtTheTipOfItsBase(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	tip := r.advance(t, "integration/r1")
	item := model.RoundItem("integration/r1")

	dir, err := r.lanes.Ensure(t.Context(), "p", item, "", "ignored")
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(r.root, "p", model.SafeName(item)), dir)
	assert.Equal(t, tip, out(t, dir, "rev-parse", "HEAD"))
	assert.Equal(t, "HEAD", out(t, dir, "rev-parse", "--abbrev-ref", "HEAD"), "a round worktree is detached")
	assert.Equal(t, tip, out(t, dir, "rev-parse", worktree.PlacedMark), "the commit that the worktree was placed at is marked")
}

func TestLanes_EnsureAddsTheWorktreeOfARoundItemAtItsStartAndMovesNothingOnAResume(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	start := r.advance(t, "integration/r1")
	commit(t, r.remote, "later")

	item := model.RoundItem("integration/r1")

	dir, err := r.lanes.Ensure(t.Context(), "p", item, start, "")
	require.NoError(t, err)

	assert.Equal(t, start, out(t, dir, "rev-parse", "HEAD"), "the worktree is made again at the commit that it was first made at")

	work := commit(t, dir, "work")

	again, err := r.lanes.Ensure(t.Context(), "p", item, start, "")
	require.NoError(t, err)

	assert.Equal(t, dir, again)
	assert.Equal(t, work, out(t, dir, "rev-parse", "HEAD"), "a round item with a start is not moved to the tip of its base")
	assert.NoDirExists(t, r.kept(item), "nothing moved to the kept folder")
}

func TestLanes_EnsureRefusesAStartThatTheCloneDoesNotHoldAndNamesTheCommandThatEndsTheRun(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.advance(t, "integration/r1")
	item := model.RoundItem("integration/r1")

	dir, err := r.lanes.Ensure(t.Context(), "p", item, strings.Repeat("a", 40), "")

	require.ErrorContains(t, err, "does not hold the commit "+strings.Repeat("a", 40))
	require.ErrorContains(t, err, "beehest cancel "+item)
	assert.Empty(t, dir)
}

func TestLanes_EnsureMovesAKeptRoundWorktreeToTheTipOfItsBaseThroughTheKeptTreeStep(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.advance(t, "integration/r1")
	item := model.RoundItem("integration/r1")

	dir, err := r.lanes.Ensure(t.Context(), "p", item, "", "")
	require.NoError(t, err)

	tip := commit(t, r.remote, "later")
	lane := worktree.LaneOf(r.clone, item)

	again, err := r.lanes.Ensure(t.Context(), "p", item, "", "")
	require.NoError(t, err)

	assert.Equal(t, dir, again)
	assert.Equal(t, tip, out(t, r.clone, "rev-parse", "refs/remotes/origin/integration/r1"), "the clone takes the new tip")
	assert.Equal(t, tip, out(t, lane, "rev-parse", "refs/remotes/origin/integration/r1"), "the lane takes the new tip")
	assert.Equal(t, tip, out(t, dir, "rev-parse", "HEAD"), "the worktree is at the new tip")
}

func TestLanes_EnsureOfAKeptRoundWorktreeIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	item := model.RoundItem("integration/r1")

	for name, test := range map[string]struct {
		change func(t *testing.T, r *laneRig, lane string)
		want   string
	}{
		"the remote lost the base": {func(t *testing.T, r *laneRig, _ string) {
			t.Helper()

			git(t, r.remote, "checkout", "-q", "main")
			git(t, r.remote, "branch", "-q", "-D", "integration/r1")
		}, "fetch the base branch \"integration/r1\" of round item " + item},
		"the lane refuses the tip": {func(_ *testing.T, r *laneRig, lane string) {
			r.clones.Local = func(dir string) proc.Runner {
				if dir == lane {
					return failing{dir: dir, fails: []string{"fetch"}}
				}

				return gitexec.New(dir, 0)
			}
			r.lanes = r.build()
		}, "git fetch in %LANE% exited with code 1: boom"},
		"the kept tree step fails": {func(_ *testing.T, r *laneRig, _ string) {
			r.clones.Local = func(dir string) proc.Runner {
				if dir == filepath.Join(r.root, "p", model.SafeName(item)) {
					return failing{dir: dir, fails: []string{"status"}}
				}

				return gitexec.New(dir, 0)
			}
			r.lanes = r.build()
		}, "git status in %TREE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			r.advance(t, "integration/r1")

			_, err := r.lanes.Ensure(t.Context(), "p", item, "", "")
			require.NoError(t, err)

			lane := worktree.LaneOf(r.clone, item)
			test.change(t, r, lane)

			_, err = r.lanes.Ensure(t.Context(), "p", item, "", "")

			require.Error(t, err)
			assert.Contains(t, err.Error(), strings.ReplaceAll(strings.ReplaceAll(test.want, "%LANE%", lane), "%TREE%", filepath.Join(r.root, "p", model.SafeName(item))))
		})
	}
}

func TestLanes_EnsureRefusesAWorktreeOfTheSharedLayoutAndNamesItsFolder(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.cloned(t)

	old := filepath.Join(r.root, "p", "bb-2")
	git(t, r.clone, "worktree", "add", "-q", "-b", "old-layout", old, "origin/main")

	got, err := r.lanes.Ensure(t.Context(), "p", "bb-2", "", "")

	require.ErrorIs(t, err, worktree.ErrSharedLayout)
	require.ErrorContains(t, err, "move the folder "+old+" of item bb-2 away, then run the item again")
	assert.Empty(t, got)
	assert.DirExists(t, old, "the refusal deletes nothing")
}

func TestLanes_EnsureIsAnErrorWhenTheLaneOfAWorktreeCannotBeRead(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	item := strings.Repeat("a", 250)
	dir := filepath.Join(r.root, "p", item)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kept"), nil, 0o600))

	lanes := r.build()
	lanes.Finder.Git = func(string) proc.Runner { return listing{dir: dir} }

	_, err := lanes.Ensure(t.Context(), "p", item, "", "")

	require.ErrorContains(t, err, "read the clone of item "+item, "the name of the lane is longer than a name of a file can be")
	assert.NotErrorIs(t, err, worktree.ErrSharedLayout)
}

func TestLanes_EnsureIsAnErrorWhenAStepBeforeTheAddFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(t *testing.T, r *laneRig) func(*worktree.Lanes)
		want   string
		is     error
	}{
		"the project is unknown": {func(_ *testing.T, r *laneRig) func(*worktree.Lanes) {
			r.clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }

			return nil
		}, "", errNoProject},
		"the lock of the clone is refused": {func(_ *testing.T, r *laneRig) func(*worktree.Lanes) {
			r.clones.Hold = func(context.Context, string, func(string) error) error { return errNoLane }

			return nil
		}, "", errNoLane},
		"git cannot list the worktrees": {func(t *testing.T, r *laneRig) func(*worktree.Lanes) {
			t.Helper()

			writeIn(t, filepath.Join(r.root, "p", "bb-1"))

			return func(lanes *worktree.Lanes) {
				lanes.Finder.Git = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"worktree"}} }
			}
		}, "git worktree list in ", nil},
		"the folder is no worktree that git lists": {func(t *testing.T, r *laneRig) func(*worktree.Lanes) {
			t.Helper()

			writeIn(t, filepath.Join(r.root, "p", "bb-1"))

			return func(lanes *worktree.Lanes) {
				lanes.Finder.Git = func(string) proc.Runner { return gitexec.New(r.remote, 0) }
			}
		}, "Move it away, then run the item again", worktree.ErrNotListed},
		"the disk is under the floor": {func(_ *testing.T, r *laneRig) func(*worktree.Lanes) {
			r.diskErr = errNoDisk

			return nil
		}, "add the worktree of item bb-1", errNoDisk},
		"the base branch is gone from the remote": {func(_ *testing.T, r *laneRig) func(*worktree.Lanes) {
			r.project.BaseBranch = "absent"

			return nil
		}, "fetch", nil},
		"the clone cannot be made": {func(_ *testing.T, r *laneRig) func(*worktree.Lanes) {
			r.clones.Reach = func(_, dir, _ string) proc.Runner { return failing{dir: dir, fails: []string{"clone"}} }

			return nil
		}, "git clone in ", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			after := test.change(t, r)
			lanes := r.build()

			if after != nil {
				after(&lanes)
			}

			got, err := lanes.Ensure(t.Context(), "p", "bb-1", "", "")

			require.Error(t, err)
			assert.Empty(t, got)

			if test.want != "" {
				assert.Contains(t, err.Error(), test.want)
			}

			if test.is != nil {
				require.ErrorIs(t, err, test.is)
			}
		})
	}
}

func TestLanes_EnsureIsAnErrorWhenTheLaneCannotBeMade(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 250)

	for name, test := range map[string]struct {
		item   string
		change func(r *laneRig)
		want   string
	}{
		"the name of the lane is too long": {long, func(*laneRig) {}, "read the clone "},
		"the clone of the project is cut with an error": {"bb-1", func(r *laneRig) {
			r.clones.Reach = func(_, dir, remote string) proc.Runner {
				if remote == r.clone {
					return failing{dir: dir, fails: []string{"clone"}}
				}

				return gitexec.New(dir, 0)
			}
		}, "git clone in %REPOS% exited with code 1: boom"},
		"the origin of the lane cannot be set": {"bb-1", func(r *laneRig) {
			r.clones.Local = func(dir string) proc.Runner {
				if dir == worktree.LaneOf(r.clone, "bb-1") {
					return failing{dir: dir, fails: []string{"remote"}}
				}

				return gitexec.New(dir, 0)
			}
		}, "git remote in %LANE% exited with code 1: boom"},
		"the lane cannot take the branches": {"bb-1", func(r *laneRig) {
			r.clones.Local = func(dir string) proc.Runner {
				if dir == worktree.LaneOf(r.clone, "bb-1") {
					return failing{dir: dir, fails: []string{"fetch"}}
				}

				return gitexec.New(dir, 0)
			}
		}, "git fetch in %LANE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			test.change(r)
			r.lanes = r.build()

			_, err := r.lanes.Ensure(t.Context(), "p", test.item, "", "")

			require.Error(t, err)
			assert.Contains(t, err.Error(), strings.NewReplacer("%REPOS%", r.repos, "%LANE%", worktree.LaneOf(r.clone, test.item)).Replace(test.want))
		})
	}
}

func TestLanes_EnsureNamesTheForgeErrorWhenTheForgeCannotGiveTheOriginOfTheLane(t *testing.T) {
	t.Parallel()

	calls, failAt := 0, 0
	counting := func(r *laneRig) {
		r.project.Source = ""
		r.clones.Forge = func(model.Project) (forge.Forge, error) {
			calls++
			if calls == failAt {
				return nil, errNoForge
			}

			return urlForge{url: r.remote}, nil
		}
		r.lanes = r.build()
	}

	first := newLaneRig(t)
	counting(first)
	_, err := first.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	failAt, calls = calls, 0
	again := newLaneRig(t)
	counting(again)

	_, err = again.lanes.Ensure(t.Context(), "p", "bb-1", "", "")

	require.ErrorIs(t, err, errNoForge, "the last address that the start asks the forge for is the origin of the lane")
	assert.NoDirExists(t, worktree.LaneOf(again.clone, "bb-1"), "the lane was not made")
	assert.DirExists(t, again.clone, "the clone of the project was")
}

func TestLanes_EnsureForAProjectWithNoRepositoryMakesAPlainFolderAndRunsNoGit(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	lanes := r.build()
	lanes.Finder.Plain = func(string) bool { return true }

	dir, err := lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(r.root, "p", "bb-1"), dir)
	assert.DirExists(t, dir)
	assert.NoDirExists(t, r.clone, "no clone is made")
	assert.Equal(t, []string{"p"}, r.disks)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.md"), []byte("kept"), 0o600))

	again, err := lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	assert.Equal(t, dir, again)
	assert.FileExists(t, filepath.Join(again, "notes.md"))
	assert.Equal(t, []string{"p"}, r.disks, "a resume reads no disk")
}

func TestLanes_EnsureForAPlainFolderIsAnErrorWhenTheFolderCannotBeMade(t *testing.T) {
	t.Parallel()

	t.Run("the disk is under the floor", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)
		r.diskErr = errNoDisk
		lanes := r.build()
		lanes.Finder.Plain = func(string) bool { return true }

		_, err := lanes.Ensure(t.Context(), "p", "bb-1", "", "")

		require.ErrorIs(t, err, errNoDisk)
		require.ErrorContains(t, err, "make the folder of item bb-1")
		assert.NoDirExists(t, filepath.Join(r.root, "p", "bb-1"))
	})

	t.Run("the folder of the trees is a file", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)
		require.NoError(t, os.WriteFile(r.root, []byte("a file"), 0o600))
		lanes := r.build()
		lanes.Finder.Plain = func(string) bool { return true }

		_, err := lanes.Ensure(t.Context(), "p", "bb-1", "", "")

		require.ErrorContains(t, err, "make the folder of item bb-1")
		assert.Empty(t, r.disks, "a folder that cannot be read needs no look at the disk")
	})

	t.Run("the folder of the project takes no new folder", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)
		project := filepath.Join(r.root, "p")
		require.NoError(t, os.MkdirAll(project, 0o700))
		require.NoError(t, exectest.ChmodFolder(project, 0o500))
		t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(project, 0o700)) })

		lanes := r.build()
		lanes.Finder.Plain = func(string) bool { return true }

		_, err := lanes.Ensure(t.Context(), "p", "bb-1", "", "")

		require.ErrorIs(t, err, os.ErrPermission)
		assert.ErrorContains(t, err, "make the folder of item bb-1")
	})
}

func TestLanes_AddMakesTheWorktreeFromTheLaneAndMarksOnlyARoundWorktree(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	first, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	lane := worktree.LaneOf(r.clone, "bb-1")
	other := filepath.Join(r.root, "p", "other")

	got, err := r.lanes.Add(t.Context(), lane, other, "other", "origin/main")
	require.NoError(t, err)

	assert.Equal(t, other, got)
	assert.Equal(t, out(t, first, "rev-parse", "HEAD"), out(t, other, "rev-parse", "HEAD"))
	assert.NotZero(t, placedMarkOf(t, other).ExitCode)

	round := filepath.Join(r.root, "p", "round")
	_, err = r.lanes.Add(t.Context(), lane, round, model.RoundItem("main"), "origin/main")
	require.NoError(t, err)

	assert.Equal(t, out(t, round, "rev-parse", "HEAD"), out(t, round, "rev-parse", worktree.PlacedMark))
	assert.Equal(t, "HEAD", out(t, round, "rev-parse", "--abbrev-ref", "HEAD"))
}

func TestLanes_AddIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	t.Run("the folder for the worktree cannot be made", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))

		_, err := r.lanes.Add(t.Context(), r.lane, filepath.Join(file, "x"), "bb-1", "origin/main")

		require.ErrorContains(t, err, "make the folder for the worktree of item bb-1")
	})

	t.Run("git refuses the worktree", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)

		_, err := r.lanes.Add(t.Context(), r.lane, filepath.Join(r.root, "p", "bb-1"), "bb-1", "origin/absent")

		require.ErrorContains(t, err, "git worktree in "+r.lane+" exited with code")
		assert.NoDirExists(t, filepath.Join(r.root, "p", "bb-1"))
	})

	t.Run("the mark of a round worktree fails", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)
		_, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
		require.NoError(t, err)

		round := filepath.Join(r.root, "p", "round")
		r.clones.Local = func(dir string) proc.Runner {
			if dir == round {
				return failing{dir: dir, fails: []string{"update-ref"}}
			}

			return gitexec.New(dir, 0)
		}
		lanes := r.build()

		_, err = lanes.Add(t.Context(), worktree.LaneOf(r.clone, "bb-1"), round, model.RoundItem("main"), "origin/main")

		require.ErrorContains(t, err, "git update-ref in "+round+" exited with code 1: boom")
	})

	t.Run("the records of removed folders cannot be pruned", func(t *testing.T) {
		t.Parallel()

		r := newLaneRig(t)
		first, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
		require.NoError(t, err)

		lane := worktree.LaneOf(r.clone, "bb-1")
		git(t, lane, "worktree", "remove", "--force", first)
		r.clones.Local = func(dir string) proc.Runner {
			if dir == lane {
				return pruneRefused{dir: dir}
			}

			return gitexec.New(dir, 0)
		}
		lanes := r.build()

		_, err = lanes.Add(t.Context(), lane, first, "bb-1", "origin/main")

		require.ErrorContains(t, err, "git worktree in "+lane+" exited with code 1: boom")
		assert.NoDirExists(t, first, "no worktree is added when the prune fails")
	})
}

func TestAbsent_IsAnErrorForAFolderThatExistsAndNamesIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeIn(t, dir)

	err := worktree.Absent(dir)

	require.ErrorIs(t, err, worktree.ErrNotListed)
	require.ErrorContains(t, err, dir)
	assert.NoError(t, worktree.Absent(filepath.Join(dir, "gone")), "control: a folder that is not there is absent")
}

func TestAbsent_RemovesAnEmptyFolderAndRefusesALinkToOne(t *testing.T) {
	t.Parallel()

	empty, link := filepath.Join(t.TempDir(), "empty"), filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Mkdir(empty, 0o700))
	require.NoError(t, os.Symlink(empty, link))

	require.ErrorIs(t, worktree.Absent(link), worktree.ErrNotListed)
	assert.DirExists(t, empty)

	require.NoError(t, worktree.Absent(empty))
	assert.NoDirExists(t, empty)
}

// An engine can end after it made the folder of a new worktree and after git wrote the record, and before git filled the folder.
func TestLanes_EnsureFillsAnEmptyFolderThatARecordNames(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	first, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	work := commit(t, first, "work")
	require.NoError(t, os.RemoveAll(first))
	require.NoError(t, os.Mkdir(first, 0o700))

	again, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	assert.Equal(t, first, again)
	assert.Equal(t, work, out(t, again, "rev-parse", "HEAD"))
}

func TestLaneOf_IsTheFolderOfTheLaneBesideTheCloneAndNamedForTheItem(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/repos/p.lane."+model.SafeName("round/main"), worktree.LaneOf("/repos/p", "round/main"))
	assert.NotEqual(t, worktree.LaneOf("/repos/p", "a"), worktree.LaneOf("/repos/p", "b"))
}

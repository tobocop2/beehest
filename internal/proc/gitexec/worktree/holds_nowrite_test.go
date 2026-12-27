package worktree_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// foldersOf returns every folder of the state of the rig: the clones, the push repository and the worktrees.
func foldersOf(t *testing.T, r *laneRig) []string {
	t.Helper()

	var folders []string

	for _, root := range []string{r.repos, filepath.Dir(r.push), r.root} {
		require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			// A rig with no push yet has no folder of the push repository.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			if err == nil && entry.IsDir() {
				folders = append(folders, path)
			}

			return err
		}))
	}

	return folders
}

func TestLanes_HoldsMakesNoFolder(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	dir := r.ensure(t, "bb-1")
	tip := workIn(t, dir, "one")
	r.removeTree(t, "bb-1", dir)
	other := r.advance(t, "bb-3")

	// The first read of a project makes its push repository.
	_, err := r.lanes.Holds(t.Context(), "p", "bb-1", "", tip)
	require.NoError(t, err)

	before := foldersOf(t, r)

	for item, at := range map[string]string{"bb-1": tip, "bb-3": other, "round/main": other} {
		_, err := r.lanes.Holds(t.Context(), "p", item, "", at)
		require.NoError(t, err, item)
	}

	assert.Equal(t, before, foldersOf(t, r))
}

func TestLanes_HoldsMakesNoCloneOfTheItemBelowTheDiskFloor(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.cloned(t)
	tip := r.advance(t, "bb-3")
	r.diskErr = errNoDisk
	before := foldersOf(t, r)

	held, err := r.lanes.Holds(t.Context(), "p", "bb-3", "", tip)

	require.ErrorIs(t, err, errNoDisk)
	assert.False(t, held)
	assert.NoDirExists(t, worktree.LaneOf(r.clone, "bb-3"))
	assert.Equal(t, before, foldersOf(t, r))
}

func TestLanes_HoldsLeavesTheNextEnsureAsItWas(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.cloned(t)

	old := filepath.Join(r.root, "p", "bb-2")
	git(t, r.clone, "worktree", "add", "-q", "-b", "bb-2", old, "origin/main")
	tip := out(t, old, "rev-parse", "HEAD")

	_, err := r.lanes.Ensure(t.Context(), "p", "bb-2", "", "")
	require.ErrorIs(t, err, worktree.ErrSharedLayout)

	_, err = r.lanes.Holds(t.Context(), "p", "bb-2", "", tip)
	require.NoError(t, err)

	_, err = r.lanes.Ensure(t.Context(), "p", "bb-2", "", "")
	require.ErrorIs(t, err, worktree.ErrSharedLayout)
}

// endsAt ends the context of the caller when git gets a call whose last argument is last, and then runs the call.
type endsAt struct {
	proc.Runner

	cancel func()
	last   string
}

func (e endsAt) Run(ctx context.Context, args []string) model.CommandResult {
	if args[len(args)-1] == e.last {
		e.cancel()
	}

	return e.Runner.Run(ctx, args)
}

func TestLanes_HoldsWithAContextThatEndedIsAnErrorAndNoAnswer(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	dir := r.ensure(t, "bb-1")
	tip := workIn(t, dir, "one")
	r.removeTree(t, "bb-1", dir)

	held, err := r.lanes.Holds(t.Context(), "p", "bb-1", "", tip)
	require.NoError(t, err)
	require.True(t, held)

	local := r.clones.Local

	// The branch is the last argument of the read of the branch and of the ancestor check, and the commit that of the read of the commit.
	for _, last := range []string{"refs/heads/bb-1", tip} {
		ctx, cancel := context.WithCancel(t.Context())
		r.clones.Local = func(folder string) proc.Runner {
			return endsAt{Runner: local(folder), cancel: cancel, last: last}
		}

		held, err := r.build().Holds(ctx, "p", "bb-1", "", tip)

		require.Error(t, err, last)
		require.Error(t, ctx.Err(), "the call that ends the context ran: %s", last)
		assert.False(t, held, last)
		cancel()
	}
}

func TestLanes_HoldsIsAnErrorWhenGitGivesNoAnswer(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	tip := workIn(t, r.ensure(t, "bb-1"), "one")

	held, err := r.lanes.Holds(t.Context(), "p", "bb-1", "", "no-object-name")
	require.Error(t, err)
	assert.False(t, held)

	// Git reads nothing in a clone whose config it cannot parse.
	config := filepath.Join(worktree.LaneOf(r.clone, "bb-1"), ".git", "config")
	require.NoError(t, os.WriteFile(config, []byte("["), 0o600))

	held, err = r.lanes.Holds(t.Context(), "p", "bb-1", "", tip)
	require.Error(t, err)
	assert.False(t, held)
}

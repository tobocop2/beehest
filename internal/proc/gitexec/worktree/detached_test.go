package worktree_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var errFull = errors.New("the disk is under its floor")

// detachedOf returns the detached worktrees over the clones of the rig, in a folder of their own, with a disk that has room and a folder that must be absent.
func detachedOf(r *cloneRig, root string) worktree.Detached {
	return worktree.Detached{
		Root:   root,
		Clones: r.clones,
		Check:  func(context.Context, string) error { return nil },
		Absent: func(dir string) error {
			if _, err := os.Lstat(dir); err == nil {
				return errors.New("the folder exists: " + dir)
			}

			return nil
		},
	}
}

func TestDetached_DetachMakesTheCloneAndAddsAWorktreeAtTheCommitAndDropRemovesIt(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	sha := out(t, r.remote, "rev-parse", "HEAD")
	detached := detachedOf(r, filepath.Join(t.TempDir(), "trees"))

	dir, err := detached.Detach(t.Context(), r.project, "own-1", sha)
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(detached.Root, "p", "own-1"), dir)
	assert.Equal(t, sha, out(t, dir, "rev-parse", "HEAD"))
	assert.Equal(t, "HEAD", out(t, dir, "rev-parse", "--abbrev-ref", "HEAD"), "the worktree is detached")
	assert.Equal(t, []string{"p"}, r.held, "the clone and the worktree are made under one hold of the lock")

	require.NoError(t, detached.Drop(t.Context(), "p", dir))

	assert.NoDirExists(t, dir)
	assert.Equal(t, []string{"p", "p"}, r.held, "the drop runs under the lock of the clone")
	assert.NotContains(t, out(t, r.clone, "worktree", "list", "--porcelain"), dir)
}

func TestDetached_DetachIsAnErrorWhenTheDiskIsFullTheCloneCannotBeMadeOrTheFolderExists(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	sha := out(t, r.remote, "rev-parse", "HEAD")
	detached := detachedOf(r, filepath.Join(t.TempDir(), "trees"))

	detached.Check = func(context.Context, string) error { return errFull }
	dir, err := detached.Detach(t.Context(), r.project, "own-1", sha)
	require.ErrorIs(t, err, errFull)
	require.ErrorContains(t, err, "add the worktree own-1")
	assert.Equal(t, filepath.Join(detached.Root, "p", "own-1"), dir, "the folder is named even when the disk is full")
	assert.Empty(t, r.held, "a full disk takes no lock")

	detached = detachedOf(r, filepath.Join(t.TempDir(), "trees"))
	missing := r.project
	missing.Source = filepath.Join(r.repos, "absent")
	_, err = detached.Detach(t.Context(), missing, "own-1", sha)
	require.ErrorContains(t, err, "git clone in")

	r.cloned(t)
	require.NoError(t, os.MkdirAll(filepath.Join(detached.Root, "p", "own-2"), 0o700))
	_, err = detached.Detach(t.Context(), r.project, "own-2", sha)
	require.ErrorContains(t, err, "the folder exists")
}

func TestDetached_DetachIsAnErrorWhenTheFolderOfTheWorktreesCannotBeMadeOrGitRefusesTheCommit(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	sha := out(t, r.remote, "rev-parse", "HEAD")
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := detachedOf(r, filepath.Join(file, "trees")).Detach(t.Context(), r.project, "own-1", sha)
	require.ErrorContains(t, err, "make the folder for the worktree own-1")

	_, err = detachedOf(r, filepath.Join(t.TempDir(), "trees")).Detach(t.Context(), r.project, "own-1", "0000000000000000000000000000000000000000")
	require.ErrorContains(t, err, "git worktree in")
}

func TestDetached_DropIsAnErrorWhenGitCannotRemoveTheWorktree(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	err := detachedOf(r, t.TempDir()).Drop(t.Context(), "p", filepath.Join(t.TempDir(), "never-added"))

	require.ErrorContains(t, err, "git worktree in")
}

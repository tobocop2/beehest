package worktree_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var errLock = errors.New("the lock is held")

// rig is a real clone with one commit, a trees folder, and a finder that lists the worktrees of the clone.
type rig struct {
	clone  string
	trees  string
	held   []string
	finder worktree.Finder
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	all := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)
	out := gitexec.New(dir, 0).Run(t.Context(), all)
	require.Zero(t, out.ExitCode, "git %v: %s", args, out.Stderr)
}

func newRig(t *testing.T) *rig {
	t.Helper()

	root := t.TempDir()
	r := &rig{clone: filepath.Join(root, "clone"), trees: filepath.Join(root, "trees")}

	require.NoError(t, os.MkdirAll(r.clone, 0o700))
	git(t, r.clone, "init", "-q", "-b", "main")
	git(t, r.clone, "commit", "-q", "--allow-empty", "-m", "first")

	r.finder = worktree.Finder{
		Root: r.trees,
		Git:  func(string) proc.Runner { return gitexec.New(r.clone, 0) },
		Hold: func(_ context.Context, project string, fn func(clone string) error) error {
			r.held = append(r.held, project)

			return fn(r.clone)
		},
		Plain: func(string) bool { return false },
	}

	return r
}

// writeIn makes the folder dir and one file in it.
func writeIn(t *testing.T, dir string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), nil, 0o600))
}

// add makes the worktree of an item in the item folder.
func (r *rig) add(t *testing.T, project, item string) string {
	t.Helper()

	dir := filepath.Join(r.trees, project, item)
	git(t, r.clone, "worktree", "add", "-q", "--detach", dir)

	return dir
}

func TestFinder_PathIsTheFolderThatGitListsAsAWorktree(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	listed := r.add(t, "p", "bb-1")
	writeIn(t, filepath.Join(r.trees, "p", "bb-2"))

	got, err := r.finder.Path(t.Context(), "p", "bb-1")
	require.NoError(t, err)
	assert.Equal(t, listed, got)
	assert.Equal(t, []string{"p"}, r.held)
}

func TestFinder_PathIsEmptyForAFolderThatGitDoesNotList(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	r.add(t, "p", "bb-1")
	writeIn(t, filepath.Join(r.trees, "p", "bb-2"))

	got, err := r.finder.Path(t.Context(), "p", "bb-2")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestFinder_PathIsEmptyForAnItemWithNoFolderAndTakesNoLock(t *testing.T) {
	t.Parallel()

	r := newRig(t)

	got, err := r.finder.Path(t.Context(), "p", "bb-9")
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Empty(t, r.held)
}

func TestFinder_PathRefusesAnItemFolderThatIsALink(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	real := r.add(t, "q", "bb-1")
	require.NoError(t, os.MkdirAll(filepath.Join(r.trees, "p"), 0o700))
	link := filepath.Join(r.trees, "p", "bb-1")
	require.NoError(t, os.Symlink(real, link))

	got, err := r.finder.Path(t.Context(), "p", "bb-1")
	require.ErrorIs(t, err, worktree.ErrLinkedFolder)
	require.ErrorContains(t, err, link)
	assert.Empty(t, got)

	r.finder.Plain = func(string) bool { return true }

	got, err = r.finder.Path(t.Context(), "p", "bb-1")
	require.NoError(t, err)

	want, err := filepath.EvalSymlinks(real)
	require.NoError(t, err)
	assert.Equal(t, want, got, "a project with no repository works in the folder that the owner linked")
}

func TestFinder_PathIsAnErrorWhenGitFails(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	r.add(t, "p", "bb-1")
	r.finder.Git = func(string) proc.Runner { return gitexec.New(t.TempDir(), 0) }

	got, err := r.finder.Path(t.Context(), "p", "bb-1")
	require.ErrorContains(t, err, "git worktree list in")
	require.ErrorContains(t, err, "exited with code 128")
	assert.Empty(t, got)
}

func TestFinder_PathIsAnErrorWhenTheFolderCannotBeRead(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	// A file where the project folder should be makes the item folder unreadable (ENOTDIR).
	require.NoError(t, os.WriteFile(r.trees, nil, 0o600))

	got, err := r.finder.Path(t.Context(), "p", "bb-1")
	require.ErrorContains(t, err, "read the folder")
	assert.Empty(t, got)
}

func TestFinder_PathIsAnErrorWhenTheLockIsRefused(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	r.add(t, "p", "bb-1")
	r.finder.Hold = func(context.Context, string, func(string) error) error { return errLock }

	got, err := r.finder.Path(t.Context(), "p", "bb-1")
	require.ErrorIs(t, err, errLock)
	assert.Empty(t, got)
}

func TestFinder_WithTreeRunsFnWhileTheLockIsHeld(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	listed := r.add(t, "p", "bb-1")

	var (
		inside  bool
		started int
		got     string
	)

	r.finder.Hold = func(_ context.Context, _ string, fn func(string) error) error {
		started++
		err := fn(r.clone)
		started--

		return err
	}

	require.NoError(t, r.finder.WithTree(t.Context(), "p", "bb-1", func(dir string) {
		inside = started == 1
		got = dir
	}))
	assert.True(t, inside)
	assert.Equal(t, listed, got)
}

func TestFinder_WithTreeGivesFnAnEmptyPathForAFolderThatGitDoesNotList(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	writeIn(t, filepath.Join(r.trees, "p", "bb-2"))

	got := "unset"

	require.NoError(t, r.finder.WithTree(t.Context(), "p", "bb-2", func(dir string) { got = dir }))
	assert.Empty(t, got)
}

func TestFinder_AnEmptyFolderIsNoWorktreeAndNeedsNoLockAndNoGit(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	require.NoError(t, os.MkdirAll(filepath.Join(r.trees, "p", "bb-2"), 0o700))

	r.finder.Git = func(string) proc.Runner { return scriptedFailure{} }

	got, err := r.finder.Path(t.Context(), "p", "bb-2")
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Empty(t, r.held)
}

func TestFinder_WithTreeAPlainProjectNeedsNoLockAndNoGit(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	plain := filepath.Join(r.trees, "p", "bb-1")
	require.NoError(t, os.MkdirAll(plain, 0o700))

	r.finder.Plain = func(project string) bool { return project == "p" }
	r.finder.Git = func(string) proc.Runner { return gitexec.New(t.TempDir(), 0) }

	var got string

	require.NoError(t, r.finder.WithTree(t.Context(), "p", "bb-1", func(dir string) { got = dir }))
	assert.Equal(t, plain, got)
	assert.Empty(t, r.held)
}

func TestFinder_WithTreeGivesFnAnEmptyPathForAnItemWithNoFolder(t *testing.T) {
	t.Parallel()

	r := newRig(t)

	got := "unset"

	require.NoError(t, r.finder.WithTree(t.Context(), "p", "bb-9", func(dir string) { got = dir }))
	assert.Empty(t, got)
	assert.Empty(t, r.held)
}

func TestFinder_LookupIsPathForACallerThatHoldsTheLock(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	listed := r.add(t, "p", "bb-1")
	writeIn(t, filepath.Join(r.trees, "p", "bb-2"))

	got, err := r.finder.Lookup(t.Context(), "p", "bb-1")
	require.NoError(t, err)
	assert.Equal(t, listed, got)

	got, err = r.finder.Lookup(t.Context(), "p", "bb-2")
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = r.finder.Lookup(t.Context(), "p", "bb-9")
	require.NoError(t, err)
	assert.Empty(t, got)

	assert.Empty(t, r.held)
}

func TestFinder_LookupIsAnErrorWhenTheFolderCannotBeReadOrGitFails(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	r.add(t, "p", "bb-1")
	r.finder.Git = func(string) proc.Runner { return scriptedFailure{} }

	_, err := r.finder.Lookup(t.Context(), "p", "bb-1")
	require.ErrorContains(t, err, "exited with code 7: boom")

	require.NoError(t, os.WriteFile(filepath.Join(r.trees, "x"), nil, 0o600))

	_, err = r.finder.Lookup(t.Context(), "x", "bb-1")
	require.ErrorContains(t, err, "read the folder")
}

type scriptedFailure struct{}

func (scriptedFailure) Run(context.Context, []string) model.CommandResult {
	return model.CommandResult{ExitCode: 7, Stderr: " boom \n"}
}

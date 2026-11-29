package fstree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/fstree"
)

func TestRemove_RemovesATreeWithAReadOnlyFolderInIt(t *testing.T) {
	t.Parallel()

	for name, readOnly := range map[string]bool{"writable": false, "read_only": true} {
		root := filepath.Join(t.TempDir(), "tree")
		locked := filepath.Join(root, "go", "pkg", "mod", "example.com", "m@v1")
		require.NoError(t, os.MkdirAll(locked, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(locked, "go.mod"), []byte("module m\n"), 0o600))

		if readOnly {
			require.NoError(t, exectest.ChmodFolder(locked, 0o500), "the test makes the folder read-only as the Go command does")
		}

		require.NoError(t, fstree.Remove(root), name)

		_, err := os.Stat(root)
		assert.ErrorIs(t, err, os.ErrNotExist, name)
	}
}

func TestRemove_AMissingTreeIsNoError(t *testing.T) {
	t.Parallel()

	assert.NoError(t, fstree.Remove(filepath.Join(t.TempDir(), "missing")))
}

func TestReadOnly_TakesTheWriteBitsFromEveryFileAndFolderAndLeavesTheTargetOfALink(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "tree")
	sub := filepath.Join(root, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o700))

	file := filepath.Join(sub, "a.txt")
	require.NoError(t, os.WriteFile(file, []byte("a"), 0o600))

	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("o"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "link")))

	require.NoError(t, fstree.ReadOnly(root))

	for _, path := range []string{root, sub, file} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Zero(t, info.Mode().Perm()&0o222, "%s keeps no write bit", path)
	}

	info, err := os.Stat(outside)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the target of a link outside the tree keeps its mode")
	require.NoError(t, fstree.Remove(root), "a read-only tree is still removable")
}

func TestReadOnly_ARootThatCannotBeOpenedIsAnError(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	require.Error(t, fstree.ReadOnly(filepath.Join(t.TempDir(), "missing")), "a folder that is gone")
	require.Error(t, fstree.ReadOnly(file), "a path that is a file")
}

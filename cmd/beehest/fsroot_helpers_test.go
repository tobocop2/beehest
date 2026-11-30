package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFSRoot_AnAbsolutePathOpensAsItselfAndAMissingOneIsNotExist(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "sub", "f")

	require.NoError(t, mkdirAllAt(filepath.Dir(file), 0o700))
	require.NoError(t, writeFileAt(file, []byte("x"), 0o600))

	got, err := readFileAt(file)
	require.NoError(t, err)
	assert.Equal(t, "x", string(got))

	info, err := statAt(file)
	require.NoError(t, err)
	assert.Equal(t, int64(1), info.Size())

	entries, err := readDirAt(filepath.Dir(file))
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	missing := filepath.Join(dir, "none")
	_, err = readFileAt(missing)
	require.Error(t, err)
	assert.True(t, os.IsNotExist(err), "a caller that tests the error with os.IsNotExist sees a missing file")
	require.ErrorIs(t, err, fs.ErrNotExist)

	var pathErr *fs.PathError

	require.ErrorAs(t, err, &pathErr, "the error is the path error of the call, not a joined error")

	_, err = readDirAt(missing)
	assert.True(t, os.IsNotExist(err))

	_, err = statAt(missing)
	assert.True(t, os.IsNotExist(err))

	assert.True(t, os.IsNotExist(removeAt(missing)))
}

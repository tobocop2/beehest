package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
)

func TestCheckSQLiteFile_RefusesTheNamesThatOpenRefusesAndMakesNoFile(t *testing.T) {
	t.Parallel()

	empty := t.TempDir()
	require.NoError(t, store.CheckSQLiteFile(empty, store.LocalFile))
	entries, err := os.ReadDir(empty)
	require.NoError(t, err)
	assert.Empty(t, entries)

	held := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(held, store.LocalFile), nil, 0o400))
	require.NoError(t, store.CheckSQLiteFile(held, store.LocalFile), "a run sets the mode of the file")

	folder := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(folder, store.LocalFile), 0o700))
	require.ErrorContains(t, store.CheckSQLiteFile(folder, store.LocalFile), "local.db is a folder. Move local.db")

	beside := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(beside, store.LocalFile+"-wal"), 0o700))
	require.ErrorContains(t, store.CheckSQLiteFile(beside, store.LocalFile), "local.db-wal is not a file. Remove local.db-wal")

	for _, name := range []string{"local.db", "local.db-wal", "local.db-shm"} {
		linked := t.TempDir()
		require.NoError(t, os.Symlink("gone", filepath.Join(linked, name)))

		require.ErrorContains(t, store.CheckSQLiteFile(linked, store.LocalFile), name+" is a symbolic link. Remove the link")
	}

	require.ErrorContains(t, store.CheckSQLiteFile(filepath.Join(held, store.LocalFile), store.LocalFile), "cannot read local.db: ", "a file in place of the folder")
}

package fstree_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/fstree"
)

func TestReadRegular_ReadsARegularFileAndNoOtherKind(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file, link, pipe := filepath.Join(dir, "file"), filepath.Join(dir, "link"), filepath.Join(dir, "pipe")
	require.NoError(t, os.WriteFile(file, []byte("text"), 0o600))
	require.NoError(t, os.Symlink(file, link))
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))

	for name, read := range map[string]func(string) ([]byte, error){"no link": fstree.ReadRegular, "linked": fstree.ReadLinkedRegular} {
		data, err := read(file)
		require.NoError(t, err, name)
		assert.Equal(t, "text", string(data), name)

		for _, other := range []string{dir, pipe} {
			_, err = read(other)
			require.ErrorIs(t, err, fstree.ErrNotRegular, name+" "+other)
		}

		_, err = read(filepath.Join(dir, "missing"))
		require.ErrorIs(t, err, os.ErrNotExist, name)
	}

	_, err := fstree.ReadRegular(link)
	require.ErrorIs(t, err, fstree.ErrNotRegular)

	data, err := fstree.ReadLinkedRegular(link)
	require.NoError(t, err)
	assert.Equal(t, "text", string(data))
}

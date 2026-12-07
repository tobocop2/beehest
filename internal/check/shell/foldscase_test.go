package shell_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/check/shell"
)

// plainFolds reports, without the code under test, whether the folder holds a file that its upper-case name also reaches.
func plainFolds(t *testing.T, dir string) bool {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "plainprobe"), nil, 0o600))

	_, err := os.Lstat(filepath.Join(dir, "PLAINPROBE"))

	return err == nil
}

func TestFoldsCase_AgreesWithAPlainProbeOfTheFolderWhateverTheFileSystem(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	want := plainFolds(t, dir)

	assert.Equal(t, want, shell.FoldsCase(dir), "the folder")
	assert.Equal(t, want, shell.FoldsCase(filepath.Join(dir, "plainprobe")), "a file in the folder")
	assert.Equal(t, want, shell.FoldsCase(filepath.Join(dir, "9", "8")), "a folder that does not exist yet")
}

func TestFoldsCase_AFolderWithNoLetterInItsPathAndNoEntryGetsTheAnswerOfItsFileSystem(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	want := plainFolds(t, dir)

	empty := filepath.Join(dir, "1", "2")
	require.NoError(t, os.MkdirAll(empty, 0o700))

	assert.Equal(t, want, shell.FoldsCase(empty))
}

func TestFoldsCase_TwoNamesForOneFileInACaseSensitiveFolderDoNotMakeItFoldCase(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if plainFolds(t, dir) {
		t.Skip("this file system folds case: a name and its upper-case form cannot be two names here")
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), nil, 0o600))
	require.NoError(t, os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "A")))

	assert.False(t, shell.FoldsCase(dir))
}

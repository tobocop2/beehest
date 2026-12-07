package shell_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/check/shell"
)

// plainFolds reports, without the code under test, whether the folder holds one file that its upper-case name also reaches.
func plainFolds(t *testing.T, dir string) bool {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "plainprobe"), nil, 0o600))

	_, err := os.Lstat(filepath.Join(dir, "PLAINPROBE"))

	return err == nil
}

func TestFoldsCase_ACaseSensitiveFolderAnswersNoWhateverTheShapeOfThePath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if plainFolds(t, dir) {
		t.Skip("this file system folds case: the case-sensitive answers need a file system that tells case apart")
	}

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "1", "2"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1", "2", "3"), nil, 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "mixed"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mixed", "1"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mixed", "b"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mixed", "B"), nil, 0o600))

	for name, path := range map[string]string{
		"folder_with_letters_in_its_entries":      dir,
		"folder_with_no_letter_in_its_name":       filepath.Join(dir, "1"),
		"folder_with_no_letter_in_any_entry":      filepath.Join(dir, "1", "2"),
		"file_with_no_letter_in_its_name":         filepath.Join(dir, "1", "2", "3"),
		"folder_whose_letter_names_are_two_files": filepath.Join(dir, "mixed"),
		"folder_that_does_not_exist_yet":          filepath.Join(dir, "1", "2", "9", "8"),
		"the_root":                                "/",
	} {
		assert.False(t, shell.FoldsCase(path), name)
	}
}

func TestFoldsCase_AFolderThatFoldsCaseInACaseSensitiveParentAnswersYesWithOrWithoutLettersInItsName(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if !plainFolds(t, dir) {
		t.Skip("the temp folder tells case apart: this test runs where the temp folder is a folder that folds case, as in the host job of the lane")
	}

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "1", "2"), 0o700))

	assert.True(t, shell.FoldsCase(os.TempDir()), "the temp folder itself, whatever the case of its own name and of its parent")
	assert.True(t, shell.FoldsCase(filepath.Join(dir, "1", "2")), "a folder with no letter in its name and none in its entries")
	assert.True(t, shell.FoldsCase(filepath.Join(dir, "1", "2", "9", "8")), "a folder that does not exist yet")
}

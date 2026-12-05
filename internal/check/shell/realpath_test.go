package shell_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/check/shell"
)

func TestRealPath_ARelativeLinkBehindALinkedParentStartsAtTheRealFolder(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	work := filepath.Join(root, "work")
	require.NoError(t, os.MkdirAll(filepath.Join(work, "a", "b"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join("work", "a", "b"), filepath.Join(root, "s")))
	require.NoError(t, os.Symlink(filepath.Join("..", "..", ".git", "hooks", "x"), filepath.Join(work, "a", "b", "link")))

	assert.Equal(t, filepath.Join(work, ".git", "hooks", "x"), shell.RealPath(filepath.Join(root, "s", "link")))
}

func TestRealPath_ALinkWhoseTargetDoesNotExistYetResolvesToTheTarget(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root, ".git", "hooks", "pre-commit"), filepath.Join(root, "abs")))
	require.NoError(t, os.Symlink(filepath.Join(".git", "hooks", "later", "x"), filepath.Join(root, "rel")))
	require.NoError(t, os.Symlink(filepath.Join(root, "loop"), filepath.Join(root, "loop")))

	assert.Equal(t, filepath.Join(root, ".git", "hooks", "pre-commit"), shell.RealPath(filepath.Join(root, "abs")))
	assert.Equal(t, filepath.Join(root, ".git", "hooks", "later", "x"), shell.RealPath(filepath.Join(root, "rel")))
	assert.Equal(t, filepath.Join(root, ".git", "hooks", "pre-commit", "deeper"), shell.RealPath(filepath.Join(root, "abs", "deeper")))
	assert.NotEmpty(t, shell.RealPath(filepath.Join(root, "loop")), "a loop of links ends")
}

func TestRealPath_ADotDotAfterALinkGoesToTheParentOfTheFolderTheLinkLeadsTo(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "src", "deep"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "elsewhere"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root, "src", "deep"), filepath.Join(root, "elsewhere", "link")))

	assert.Equal(t, filepath.Join(root, "src", "state"), shell.RealPath(filepath.Join(root, "elsewhere", "link")+"/../state"))
	assert.Equal(t, filepath.Join(root, "src"), shell.RealPath(filepath.Join(root, "elsewhere", "link")+"/.."))
}

func TestRealPath_ADotDotInTheTargetOfALinkWhoseTargetDoesNotExistYetFoldsAfterTheLinksBehindIt(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "src", "deep"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "work"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root, "src", "deep"), filepath.Join(root, "work", "hop")))
	require.NoError(t, os.Symlink(filepath.Join("hop", "..", "later"), filepath.Join(root, "work", "dangling")))

	assert.Equal(t, filepath.Join(root, "src", "later", "state"), shell.RealPath(filepath.Join(root, "work", "dangling", "state")))
}

func TestRealPath_APathThatDoesNotExistKeepsItsNameWhateverItsShape(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "no-such-relative-name-1452", shell.RealPath("no-such-relative-name-1452"))
	assert.Equal(t, "/no-such-top-folder-1452", shell.RealPath("/no-such-top-folder-1452"))
	assert.Equal(t, "/no-such-top-folder-1452/a", shell.RealPath("/no-such-top-folder-1452/a/"))
}

func TestInside_ComparesWholeFoldersAndIgnoresCaseOnlyWhenTheFileSystemDoes(t *testing.T) {
	t.Parallel()

	assert.True(t, shell.Inside("/a/src", "/a/src", false))
	assert.True(t, shell.Inside("/a/src/state", "/a/src", false))
	assert.False(t, shell.Inside("/a/src-x/state", "/a/src", false))
	assert.False(t, shell.Inside("/a/SRC/state", "/a/src", false))
	assert.True(t, shell.Inside("/a/SRC/state", "/a/src", true))
}

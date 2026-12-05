package worktree_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// copyProgram is the upload-pack program of the copy tests: the real one, which serves any commit of the folder by its id.
const copyProgram = "git -c uploadpack.allowAnySHA1InWant=true upload-pack"

func TestOpenPushRepository_MakesTheFolderOfThePushRepositoriesAndTheRepositoryForTheOwnerAloneWhateverTheUmask(t *testing.T) { //nolint:paralleltest // the test sets the umask of the process
	for _, mask := range []int{0o000, 0o002} {
		old := syscall.Umask(mask)
		t.Cleanup(func() { syscall.Umask(old) })

		root := filepath.Join(t.TempDir(), "push")
		dir := filepath.Join(root, "p.git")

		require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir), "umask %03o", mask)

		for _, folder := range []string{root, dir} {
			info, err := os.Stat(folder)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "%s under umask %03o", folder, mask)
		}
	}
}

func TestOpenPushRepository_RefusesAFolderThatTheGroupCanWrite(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "push")
	dir := filepath.Join(root, "p.git")
	require.NoError(t, os.MkdirAll(root, 0o700))
	require.NoError(t, exectest.ChmodFolder(root, 0o770))

	err := worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir)

	require.ErrorContains(t, err, "can be written by another user")
}

func TestFetchHead_BringsNoTagOfTheCloneIntoThePushRepository(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	git(t, source, "init", "-q", "-b", "main")
	git(t, source, "commit", "-q", "--allow-empty", "-m", "head")
	git(t, source, "tag", "lane-light")
	git(t, source, "tag", "-a", "-m", "note", "lane-note")
	head := out(t, source, "rev-parse", "HEAD")

	// Control: the same fetch without --no-tags brings both tags, so the empty list below is the work of the flag.
	plain := filepath.Join(t.TempDir(), "plain.git")
	git(t, filepath.Dir(plain), "init", "-q", "--bare", plain)
	git(t, plain, "fetch", "-q", "--upload-pack="+copyProgram, source, "+"+head+":refs/heads/fix-7")
	require.Equal(t, "lane-light\nlane-note", out(t, plain, "tag", "--list"), "control: git follows the tags of a head that it copies")

	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")

	require.NoError(t, worktree.FetchHead(t.Context(), root, dir, source, copyProgram, "fix-7", head))

	assert.Equal(t, head, out(t, dir, "rev-parse", "refs/heads/fix-7"))
	assert.Empty(t, out(t, dir, "for-each-ref", "refs/tags"), "the push repository holds no tag of the lane")
}

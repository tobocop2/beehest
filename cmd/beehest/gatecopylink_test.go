package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGateSandbox_AGateForgetsTheStaleRecordOfACopyFolderThatIsReachedThroughALink(t *testing.T) { //nolint:paralleltest // t.Setenv changes TMPDIR for the process
	repo := repoWithCommit(t)

	// The temporary folder is a link to a real folder, so the gate names its root through the link.
	real := evaluated(t, t.TempDir())
	link := filepath.Join(t.TempDir(), "tmp-link")
	require.NoError(t, os.Symlink(real, link))
	t.Setenv("TMPDIR", link)

	// The record of a killed gate names the real path, and the folder of its copy is gone.
	owned := "beehest-gate-" + strconv.Itoa(os.Getuid())
	// The root is made as the gate makes it: git would make it with the group-write bit of the umask, and the gate refuses that.
	root := filepath.Join(real, owned)
	require.NoError(t, os.Mkdir(root, 0o700))

	deadFolder := filepath.Join(root, "999999999-dead")
	runGit(t, repo, "worktree", "add", "--detach", "--quiet", filepath.Join(deadFolder, "work"), "HEAD")
	require.NoError(t, os.RemoveAll(deadFolder))
	require.NoError(t, os.Chmod(root, 0o700))

	_, err := os.Lstat(filepath.Join(link, owned))
	require.NoError(t, err, "the root of the gate copies is reached through the link")
	require.Len(t, worktreesOf(t, repo), 2, "the record of the killed gate exists before the next gate")

	// The second gate after the killed one.
	out, code := sandboxFor(t, &fakeEnforcer{}, nil).cloneOf(repo).run(t.Context(), "p", repo, []string{"true"}, nil, 0)
	require.Zero(t, code, out)

	assert.Equal(t, []string{repo}, worktreesOf(t, repo), "the record of the killed gate is forgotten through the link")
}

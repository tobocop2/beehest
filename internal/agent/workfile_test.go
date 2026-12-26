package agent_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/fstree"
)

func TestReadWorkFile_FollowsNoLinkAndReadsPlainFilesOnly(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "b", "plain"), []byte("text"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "large"), make([]byte, 1<<20+1), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(dir, "a"), filepath.Join(dir, "linked")))
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(dir, "a", "b", "plain"), filepath.Join(dir, "alias")))

	_, raw, err := agent.ReadWorkFile(dir, "a/b/plain")
	require.NoError(t, err)
	assert.Equal(t, "text", string(raw))

	_, _, err = agent.ReadWorkFile(dir, "a/none/plain")
	assert.True(t, agent.Absent(err))

	for rel, part := range map[string]string{"linked/b/plain": "linked", "alias": "alias", "file/plain": "file", "pipe": "pipe", "a/b": "a/b"} {
		path, _, err := agent.ReadWorkFile(dir, rel)
		require.ErrorIs(t, err, fstree.ErrNotRegular, rel)
		assert.Equal(t, filepath.Join(dir, part), path, rel)
	}

	_, _, err = agent.ReadWorkFile(dir, "large")
	require.ErrorIs(t, err, fstree.ErrTooLarge)
}

func TestReadFrontmatter_TellsAHeadThatDoesNotEnd(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]agent.Frontmatter{
		"no fence\n":                   {},
		"--- \nname: a\n---  \nbody\n": {Head: "name: a", Opened: true, Closed: true},
		"\ufeff---\r\nname: a\r\n---":  {Head: "name: a", Opened: true, Closed: true},
		"---\nname: a\n":               {Head: "name: a\n", Opened: true},
		"---\nname: a\n---x\n":         {Head: "name: a", Opened: true},
	} {
		assert.Equal(t, want, agent.ReadFrontmatter(text), "%q", text)
	}
}

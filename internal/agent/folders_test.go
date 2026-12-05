package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestFoldersOf_ReturnsEachFolderOnceInSortedOrder(t *testing.T) {
	t.Parallel()

	got := agent.FoldersOf([]string{"/out/b/result.json", "/out/a/one.txt", "/out/b/other.txt"})

	assert.Equal(t, []string{"/out/a", "/out/b"}, got)
}

func TestFoldersOf_NoFileGivesNoFolder(t *testing.T) {
	t.Parallel()

	assert.Empty(t, agent.FoldersOf(nil))
}

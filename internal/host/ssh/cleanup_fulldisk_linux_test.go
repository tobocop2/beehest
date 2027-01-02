package ssh_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// A folder in the place of the record gives each write to it an error, as a disk with no free block does.
func TestCleanup_ADiskThatTakesNoRecordKeepsTheResultAndTheQuietTime(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	require.NoError(t, os.Mkdir(filepath.Join(tools.root, ".beehest", "cleanup"), 0o750))

	h := tools.host(t, "echo ran >> "+tools.root+"/ran; exit 3")

	for range 3 {
		run, err := h.Cleanup(t.Context())
		require.NoError(t, err)
		assert.Equal(t, model.CleanupEnded, run.State, "the command ran, and no job holds the host")
		assert.Equal(t, 3, run.Exit)
	}

	text, err := os.ReadFile(filepath.Join(tools.root, "ran"))
	require.NoError(t, err)
	assert.Equal(t, "ran\n", string(text), "no other command starts in the quiet time")
}

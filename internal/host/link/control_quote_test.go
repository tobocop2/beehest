package link_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/link"
)

// The owner copies the command that the refusal names. A path with a space must reach chmod as one word.
func TestControlFolder_TheNamedCommandRepairsAFolderWhosePathHasASpace(t *testing.T) {
	t.Parallel()

	state := filepath.Join(t.TempDir(), "my state")
	require.NoError(t, os.Mkdir(state, 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(state, "ssh-control"), 0o500))

	_, err := link.ControlFolder(state)
	require.Error(t, err)

	_, command, found := strings.Cut(err.Error(), "(run: ")
	require.True(t, found, err.Error())

	out, runErr := exec.CommandContext(t.Context(), "/bin/sh", "-c", strings.TrimSuffix(command, ")")).CombinedOutput() //nolint:gosec // G204: the command is the one under test, on a folder of the test
	require.NoError(t, runErr, string(out))

	_, err = link.ControlFolder(state)
	require.NoError(t, err)
}

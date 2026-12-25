package gate

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// A step whose `timeout` cannot start must not pass: perl ends with status 0 when its exec fails and nothing sets the status.
func TestResetProbe_AProgramThatPerlCannotStartEndsWithStatus127AndNamesIt(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl on this machine")
	}

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "env"), "#!/bin/sh\nexit 125\n"))

	missing := filepath.Join(dir, "no-such-program")
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", resetProbe+`"$@" `+missing) //nolint:gosec // the words under test
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}

	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit, string(out))
	assert.Equal(t, 127, exit.ExitCode())
	assert.Contains(t, string(out), missing+": ")
}

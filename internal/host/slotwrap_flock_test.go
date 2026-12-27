package host_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// toolPath returns a folder that holds the programs of a waiting job and no flock. A flock that is not empty is a stand-in in the folder.
func toolPath(t *testing.T, flock string) string {
	t.Helper()

	dir := t.TempDir()

	for _, name := range []string{"date", "mkdir", "rm", "sleep"} {
		real, err := exec.LookPath(name)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(real, filepath.Join(dir, name)))
	}

	if flock != "" {
		require.NoError(t, exectest.Write(filepath.Join(dir, "flock"), "#!/bin/sh\n"+flock+"\n"))
	}

	return dir
}

func TestSlotWrap_AJobWhoseFlockCannotRunOrFailsEndsAndSaysWhy(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		flock  string
		onHost bool
		status int
		says   string
	}{
		"no flock":                   {status: 127, says: "Install util-linux (flock) on the host"},
		"no flock for a host job":    {onHost: true, status: 127, says: "each job on this host needs. Install util-linux (flock) on the host"},
		"a host job and a bad flock": {onHost: true, flock: "exit 65", status: 65, says: "cannot take a lock of this host: flock ended with exit 65"},
		"a flock that cannot be run": {flock: "exit 126", status: 126, says: "Install util-linux (flock) on the host"},
		"a flock that fails":         {flock: "exit 65", status: 65, says: "flock ended with exit 65"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			marker := filepath.Join(dir, "m.waiting")
			slot := model.Slot{Class: "bench", Count: 1}
			script := host.SlotWrap(slot, model.ShellQuote(filepath.Join(dir, "slots", "bench")), model.ShellQuote(marker), "echo ran")

			if test.onHost {
				script = host.GuardedJob{Slot: slot, State: dir, Unit: "m", Command: "echo ran"}.Script()
			}

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			job := exec.CommandContext(ctx, "/bin/sh", "-c", script) //nolint:gosec // the test runs the script that SlotWrap builds, under a real shell
			job.Env = []string{"PATH=" + toolPath(t, test.flock)}
			job.WaitDelay = time.Second

			var out strings.Builder

			job.Stdout, job.Stderr = &out, &out

			err := job.Run()

			require.NoError(t, ctx.Err(), "the job ends: %s", out.String())

			var exit *exec.ExitError

			require.ErrorAs(t, err, &exit)
			assert.Equal(t, test.status, exit.ExitCode(), out.String())
			assert.Contains(t, out.String(), test.says)
			assert.NotContains(t, out.String(), "waiting for")
			assert.NotContains(t, out.String(), "ran\n")
			assert.NoFileExists(t, marker)
		})
	}
}

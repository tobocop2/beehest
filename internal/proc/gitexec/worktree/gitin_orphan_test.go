package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGitIn_TheChildOfGitEndsWhenTheTestBinaryIsKilled runs the test with the looping child in a test binary of its own and kills the binary while
// the loop runs, as a time limit does. No cleanup of that binary runs.
func TestGitIn_TheChildOfGitEndsWhenTheTestBinaryIsKilled(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	require.NoError(t, err)

	folder := t.TempDir()
	run := exec.CommandContext(t.Context(), self, "-test.run=^TestGitIn_ReturnsWhenAChildOfGitKeepsTheOutputOpen$") //nolint:gosec // a test runs its own binary
	run.Env = append(os.Environ(), "TMPDIR="+folder, "GOTMPDIR="+folder)                                            //nolint:forbidigo // the binary keeps the environment of the test and gets a folder of its own for temporary files
	require.NoError(t, run.Start())

	var child int

	require.Eventually(t, func() bool {
		files, err := filepath.Glob(filepath.Join(folder, "*", "*", "child.pid"))
		if err != nil || len(files) != 1 {
			return false
		}

		text, err := os.ReadFile(files[0])
		if err != nil || !strings.HasSuffix(string(text), "\n") {
			return false
		}

		child, err = strconv.Atoi(strings.TrimSpace(string(text)))

		return err == nil
	}, 30*time.Second, time.Millisecond, "the loop did not start")
	// A loop that already ended gives ESRCH, which is the wanted case.
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) }) //nolint:errcheck // a loop that already ended is the wanted case

	require.NoError(t, run.Process.Kill())
	require.EqualError(t, run.Wait(), "signal: killed", "the test binary ended before the kill, so its cleanup ran")

	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(child, 0), syscall.ESRCH) }, 5*time.Second, 10*time.Millisecond, "the loop outlives its test binary")
}

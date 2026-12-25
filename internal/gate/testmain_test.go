package gate_test

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMain_EndsEverySleeperItStarts runs this test binary with no test, so only TestMain starts processes. Each is in the process group of the binary,
// and none of them is in that group after the binary ends.
func TestMain_EndsEverySleeperItStarts(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	require.NoError(t, err)

	run := exec.CommandContext(t.Context(), self, "-test.run=^$") //nolint:gosec // a test runs its own binary
	run.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, run.Start())

	group := run.Process.Pid
	// A group with no member left gives ESRCH, which is the wanted case.
	t.Cleanup(func() { _ = syscall.Kill(-group, syscall.SIGKILL) }) //nolint:errcheck // an empty group is the wanted case
	require.NoError(t, run.Wait())

	out, err := exec.CommandContext(context.Background(), "ps", "-axo", "pgid=,command=").Output()
	require.NoError(t, err)

	var left []string

	for _, line := range strings.Split(string(out), "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == strconv.Itoa(group) {
			left = append(left, strings.Join(fields[1:], " "))
		}
	}

	require.Empty(t, left, "processes of the test binary that live after its end")
}

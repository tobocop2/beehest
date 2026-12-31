package proc

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lockOwnerVariable marks a run of the test binary that only holds the lock of the system until somebody ends it.
const lockOwnerVariable = "BEEHEST_TEST_LOCK_OWNER"

// asserts waits until the system reads an assertion of the caffeinate with the process id pid.
func asserts(t *testing.T, pid int) {
	t.Helper()

	require.Eventually(t, func() bool {
		out, err := exec.CommandContext(t.Context(), "/usr/bin/pmset", "-g", "assertions").Output()

		return err == nil && strings.Contains(string(out), "pid "+strconv.Itoa(pid)+"(caffeinate)")
	}, 30*time.Second, 50*time.Millisecond, "no assertion of caffeinate %d", pid)
}

func TestSleepLock_ACaffeinateThatSomebodyEndsIsSaid(t *testing.T) {
	t.Parallel()

	var said []string

	lock := NewSleepLock("darwin", "/usr/bin", func(line string) { said = append(said, line) })
	t.Cleanup(lock.Release)
	lock.Hold()
	require.NotNil(t, lock.cmd, said)
	asserts(t, lock.cmd.Process.Pid)
	require.NoError(t, lock.cmd.Process.Kill())

	require.Eventually(t, func() bool {
		lock.Hold()

		return len(said) > 0
	}, 30*time.Second, 10*time.Millisecond)
	assert.Contains(t, said[0], "/usr/bin/caffeinate ended: signal: killed")
}

// TestSleepLock_OwnerProcess is no test of its own: it is the process that the test below ends.
func TestSleepLock_OwnerProcess(t *testing.T) {
	t.Parallel()

	if os.Getenv(lockOwnerVariable) == "" { //nolint:forbidigo // the mark of the helper process
		return
	}

	lock := NewSleepLock("darwin", "/usr/bin", func(string) {})
	lock.Hold()
	require.NotNil(t, lock.cmd)

	_, err := os.Stdout.WriteString("caffeinate " + strconv.Itoa(lock.cmd.Process.Pid) + "\n") //nolint:forbidigo // the test below reads it
	require.NoError(t, err)

	time.Sleep(time.Minute)
}

func TestSleepLock_AKillOfTheOwnerEndsCaffeinate(t *testing.T) {
	t.Parallel()

	owner := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSleepLock_OwnerProcess$") //nolint:gosec // the test binary
	owner.Env = append(os.Environ(), lockOwnerVariable+"=1")                                        //nolint:forbidigo // the environment of the test run
	out, err := owner.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, owner.Start())

	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "caffeinate ")))
	require.NoError(t, err, line)
	asserts(t, pid)

	require.NoError(t, owner.Process.Kill())
	require.Error(t, owner.Wait())

	require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, 30*time.Second, 50*time.Millisecond, "caffeinate %d lives on", pid)
}

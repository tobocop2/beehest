//go:build linux

package proc_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// requireCap skips a test on a machine where a systemd user scope with a task cap cannot start.
func requireCap(t *testing.T) {
	t.Helper()

	probe := exec.CommandContext(t.Context(), "systemd-run", "--user", "--scope", "--collect", "-p", "TasksMax=1", "--", "true")
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("no systemd user scope with a task cap here: %v: %s", err, out)
	}
}

// uniqueMark returns a word that only this test run writes, so a search of the process list finds this run alone.
func uniqueMark(t *testing.T) string {
	t.Helper()

	return fmt.Sprintf("p2a-%d", time.Now().UnixNano())
}

// markedPids returns the ids of the processes whose command line holds mark. It reads the process list with pgrep, which exits 1 when it finds nothing.
func markedPids(ctx context.Context, mark string) []int {
	out, _ := exec.CommandContext(ctx, "pgrep", "-f", mark).Output() //nolint:gosec,errcheck // the mark is made by the test; a failed pgrep reads as no process

	var pids []int

	for _, field := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(field); err == nil {
			pids = append(pids, pid)
		}
	}

	return pids
}

// stopMarked ends every process that holds mark. It is the clean-up of a test whose command may leave a process behind.
func stopMarked(t *testing.T, mark string) {
	t.Helper()

	ctx := context.WithoutCancel(t.Context())

	for _, pid := range markedPids(ctx, mark) {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Logf("could not stop %d: %v", pid, err)
		}
	}
}

// sessionScript starts a process in a new session, which a kill of the process group does not reach, then waits. Both processes hold mark.
func sessionScript(mark string) string {
	return "setsid sh -c 'sleep 60; : " + mark + "-a' & sleep 60; : " + mark + "-b"
}

func TestExecRunner_ACancelEndsAChildThatLeftTheProcessGroup(t *testing.T) {
	t.Parallel()
	requireCap(t)

	mark := uniqueMark(t)
	t.Cleanup(func() { stopMarked(t, mark) })

	running, cancel := context.WithCancel(t.Context())

	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for len(markedPids(running, mark)) < 2 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}

		cancel()
	}()

	done := proc.ExecRunner{Binary: "sh", Dir: t.TempDir(), Timeout: time.Minute, MaxNewProcesses: 10}.Run(running, []string{"-c", sessionScript(mark)})
	assert.Equal(t, 130, done.ExitCode)

	require.Eventually(t, func() bool { return len(markedPids(t.Context(), mark)) == 0 }, 10*time.Second, 100*time.Millisecond,
		"a child in its own session is still alive after the cancel")
}

// limitScript starts $0 sleeps and prints what the kernel counted in the control group of the script: the highest number of tasks and the number of refused starts.
// Its exit code proves nothing. After a refused start dash ends with an error, but bash waits and tries again, so it can also end with zero.
// The exit trap reads the files with the builtin read, which starts no process.
const limitScript = `read line < /proc/self/cgroup
group="/sys/fs/cgroup${line#0::}"
pids=
trap 'read peak < "$group/pids.peak"; read word refused < "$group/pids.events"; echo "peak=$peak refused=$refused"; kill $pids 2>/dev/null' EXIT
i=0
while [ $i -lt $0 ]; do
  sleep 3 >/dev/null 2>&1 &
  pids="$pids $!"
  i=$((i + 1))
done`

// startsUnderCap runs limitScript with a cap and returns the highest number of tasks in its scope and the number of starts that the kernel refused.
func startsUnderCap(t *testing.T, limit, starts int) (peak, refused int) {
	t.Helper()
	requireCap(t)

	done := proc.ExecRunner{Binary: "sh", Dir: t.TempDir(), Timeout: time.Minute, MaxNewProcesses: limit}.Run(t.Context(), []string{"-c", limitScript, strconv.Itoa(starts)})
	require.NoError(t, done.SetupErr)

	_, err := fmt.Sscanf(strings.TrimSpace(done.Stdout), "peak=%d refused=%d", &peak, &refused)
	require.NoError(t, err, "stdout %q, stderr %q", done.Stdout, done.Stderr)

	return peak, refused
}

func TestExecRunner_ACapKeepsTheTreeToTheCapPlusTheCommand(t *testing.T) {
	t.Parallel()

	const limit = 5

	peak, _ := startsUnderCap(t, limit, limit+3)
	assert.Equal(t, limit+1, peak, "the tree holds the command and %d more tasks at most", limit)
}

func TestExecRunner_AProcessCapStopsAStartPastIt(t *testing.T) {
	t.Parallel()

	const limit = 3

	_, refused := startsUnderCap(t, limit, limit)
	assert.Zero(t, refused, "each start up to the cap is allowed")

	_, refused = startsUnderCap(t, limit, limit+1)
	assert.Positive(t, refused, "the start past the cap is refused")
}

func TestProbeScope_AFolderWithNoUserBusFailsWithTheFix(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	err := proc.ProbeScope()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "agents.reap_leftovers = False", "the error names the key that turns the scope off")
}

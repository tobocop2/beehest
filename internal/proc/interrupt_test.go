package proc_test

import (
	"bufio"
	"context"
	"errors"
	"io"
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

// cancelled starts the shell line under a soft stop, waits for its first output line, cancels it and waits for its end. It returns the first line, the rest of
// the output and the time from the cancel to the end.
func cancelled(t *testing.T, line string, asks bool, grace time.Duration) (first, rest string, took time.Duration) {
	t.Helper()

	ctx, cancel := context.WithCancel(proc.WithInterrupt(t.Context(), func() bool { return asks }, grace))
	defer cancel()

	cmd := proc.GroupCommand(ctx, "sh", []string{"-c", line}, t.TempDir())
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	reader := bufio.NewReader(out)
	first, err = reader.ReadString('\n')
	require.NoError(t, err)

	start := time.Now()

	cancel()

	raw, err := io.ReadAll(reader)
	require.NoError(t, err)

	var exit *exec.ExitError

	if err := cmd.Wait(); !errors.As(err, &exit) {
		require.ErrorIs(t, err, context.Canceled)
	}

	return strings.TrimSpace(first), string(raw), time.Since(start)
}

// gone waits until the process has ended.
func gone(t *testing.T, pid string) {
	t.Helper()

	number, err := strconv.Atoi(pid)
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(number, 0), syscall.ESRCH) }, 10*time.Second, 20*time.Millisecond, "no process stays after the stop")
}

// closes is a shell line that writes "closing" on SIGINT and exits, after it says that it is ready.
const closes = `trap 'echo closing; exit 0' INT; echo ready; while :; do sleep 0.1; done`

func TestWithInterrupt_ACommandThatIsAskedWritesItsLastOutput(t *testing.T) {
	t.Parallel()

	_, rest, took := cancelled(t, closes, true, time.Minute)

	assert.Equal(t, "closing\n", rest)
	assert.Less(t, took, 30*time.Second, "the stop returns when the group is empty, not after the grace")
}

func TestWithInterrupt_ACommandThatIsNotAskedIsKilledAtOnce(t *testing.T) {
	t.Parallel()

	_, rest, _ := cancelled(t, closes, false, time.Minute)

	assert.Empty(t, rest)
}

func TestWithInterrupt_AGroupThatIgnoresTheSignalIsKilledAfterTheGrace(t *testing.T) {
	t.Parallel()

	pid, _, took := cancelled(t, `trap '' INT; echo $$; while :; do sleep 0.1; done`, true, time.Second)

	assert.GreaterOrEqual(t, took, time.Second)
	gone(t, pid)
}

// The leader ends on the signal and the command in it writes later, as under a sandbox program.
func TestWithInterrupt_AStopWaitsForTheWholeGroupAndNotForTheLeader(t *testing.T) {
	t.Parallel()

	inner := `trap 'sleep 0.5; echo closing; exit 0' INT; echo ready; while :; do sleep 0.1; done`

	_, rest, _ := cancelled(t, `sh -c "`+strings.ReplaceAll(inner, `"`, `\"`)+`" & wait`, true, time.Minute)

	assert.Equal(t, "closing\n", rest)
}

func TestWithInterrupt_AChildThatIgnoresTheSignalDoesNotOutliveTheGrace(t *testing.T) {
	t.Parallel()

	line := `sh -c 'trap "" INT; echo $$; while :; do sleep 0.1; done' >&1 & trap 'exit 0' INT; wait`

	pid, _, _ := cancelled(t, line, true, time.Second)

	gone(t, pid)
}

// With no member left, the stop finds no group to signal.
func TestWithInterrupt_ACancelAfterTheGroupEndedSaysThatNoneIsLeft(t *testing.T) {
	t.Parallel()

	ctx := proc.WithInterrupt(t.Context(), func() bool { return true }, time.Second)
	cmd := proc.GroupCommand(ctx, "true", nil, t.TempDir())
	require.NoError(t, cmd.Run())

	assert.ErrorIs(t, cmd.Cancel(), syscall.ESRCH)
}

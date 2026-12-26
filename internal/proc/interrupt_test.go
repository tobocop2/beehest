package proc_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// stopCommand starts the shell line under a soft stop, waits for its first output line, cancels it and waits for its end. It returns the first line, the rest of the output and the time from the cancel to the end.
func stopCommand(t *testing.T, line string, asks func() bool, grace time.Duration) (first, rest string, took time.Duration) {
	t.Helper()

	return stopUnder(t, func(ctx context.Context) context.Context { return proc.WithInterrupt(ctx, asks, grace) }, line)
}

// stopUnder is stopCommand under the soft stop that soften gives the context.
func stopUnder(t *testing.T, soften func(context.Context) context.Context, line string) (first, rest string, took time.Duration) {
	t.Helper()

	ctx, cancel := context.WithCancel(soften(t.Context()))
	defer cancel()

	cmd := proc.GroupCommand(ctx, "sh", []string{"-c", line}, t.TempDir())
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	reader := bufio.NewReader(out)
	first, err = reader.ReadString('\n')
	require.NoError(t, err)

	// A stop that does not end the command fails the test here, and not at the time limit of the test program.
	stuck := time.AfterFunc(30*time.Second, func() { assert.NoError(t, proc.KillGroup(cmd)) })
	start := time.Now()

	cancel()

	raw, err := io.ReadAll(reader)
	require.NoError(t, err)

	var exit *exec.ExitError

	if err := cmd.Wait(); !errors.As(err, &exit) {
		require.ErrorIs(t, err, context.Canceled)
	}

	assert.True(t, stuck.Stop(), "the stop ended the command")

	return strings.TrimSpace(first), string(raw), time.Since(start)
}

// gone waits until the process has ended.
func gone(t *testing.T, pid string) {
	t.Helper()

	number, err := strconv.Atoi(pid)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := syscall.Kill(number, syscall.SIGKILL); err != nil {
			assert.ErrorIs(t, err, syscall.ESRCH)
		}
	})
	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(number, 0), syscall.ESRCH) }, 10*time.Second, 20*time.Millisecond, "no process stays after the stop")
}

func yes() bool { return true }

// closes is a shell line that writes "closing" on SIGINT and exits, after it says that it is ready.
const closes = `trap 'echo closing; exit 0' INT; echo ready; while :; do sleep 0.1; done`

func TestWithInterrupt_ACommandThatIsAskedWritesItsLastOutput(t *testing.T) {
	t.Parallel()

	_, rest, took := stopCommand(t, closes, yes, time.Minute)

	assert.Equal(t, "closing\n", rest)
	assert.Less(t, took, 30*time.Second, "the stop returns when the group is empty, not after the grace")
}

func TestWithInterrupt_ACommandThatIsNotAskedIsKilledAtOnce(t *testing.T) {
	t.Parallel()

	var looks atomic.Int32

	// The answer at the moment of the stop counts: a yes after it sends no signal.
	_, rest, _ := stopCommand(t, closes, func() bool { return looks.Add(1) > 1 }, time.Minute)

	assert.Empty(t, rest)
}

func TestWithInterrupt_AGroupThatIgnoresTheSignalIsKilledAfterTheGrace(t *testing.T) {
	t.Parallel()

	pid, _, took := stopCommand(t, `trap '' INT; echo $$; while :; do sleep 0.1; done`, yes, time.Second)

	assert.GreaterOrEqual(t, took, time.Second)
	gone(t, pid)
}

// The leader ends on the signal and the command in it writes later, as under a sandbox program. xargs is the leader: a shell would start a command in the background with SIGINT ignored.
func TestWithInterrupt_AStopWaitsForTheWholeGroupAndNotForTheLeader(t *testing.T) {
	t.Parallel()

	inner := `trap 'sleep 0.5; echo closing; exit 0' INT; echo ready; while :; do sleep 0.1; done`

	_, rest, _ := stopCommand(t, `echo x > in; exec xargs sh -c "`+inner+`" < in`, yes, time.Minute)

	assert.Equal(t, "closing\n", rest)
}

func TestWithInterrupt_AChildThatIgnoresTheSignalDoesNotOutliveTheGrace(t *testing.T) {
	t.Parallel()

	line := `sh -c 'trap "" INT; echo $$; while :; do sleep 0.1; done' >&1 & trap 'exit 0' INT; wait`

	pid, _, _ := stopCommand(t, line, yes, time.Second)

	gone(t, pid)
}

// The leader ends on the signal and is waited for, while a child with no pipe to it stays in the group.
func TestWithInterrupt_AChildThatStaysAfterTheLeaderIsGoneIsKilledAfterTheGrace(t *testing.T) {
	t.Parallel()

	line := `sh -c 'trap "" INT; echo $$; exec > /dev/null 2>&1; while :; do sleep 0.1; done' & trap 'exit 0' INT; wait`

	pid, _, _ := stopCommand(t, line, yes, time.Second)

	gone(t, pid)
}

func TestWithInterrupt_AStopThatIsNoLongerAskedKillsTheGroupAtOnce(t *testing.T) {
	t.Parallel()

	var looks atomic.Int32

	asks := func() bool { return looks.Add(1) < 5 }

	pid, _, took := stopCommand(t, `trap '' INT; echo $$; while :; do sleep 0.1; done`, asks, time.Minute)

	assert.Less(t, took, 20*time.Second)
	gone(t, pid)
}

func TestWithTerminate_ACommandWritesItsLastOutputOnSIGTERM(t *testing.T) {
	t.Parallel()

	line := `trap 'echo closing; exit 0' TERM; echo ready; while :; do sleep 0.1; done`

	_, rest, took := stopUnder(t, func(ctx context.Context) context.Context { return proc.WithTerminate(ctx, time.Minute) }, line)

	assert.Equal(t, "closing\n", rest)
	assert.Less(t, took, 30*time.Second, "the stop returns when the group is empty, not after the grace")
}

// With no member left, the stop finds no group to signal.
func TestWithInterrupt_ACancelAfterTheGroupEndedSaysThatNoneIsLeft(t *testing.T) {
	t.Parallel()

	ctx := proc.WithInterrupt(t.Context(), func() bool { return true }, time.Second)
	cmd := proc.GroupCommand(ctx, "true", nil, t.TempDir())
	require.NoError(t, cmd.Run())

	assert.ErrorIs(t, cmd.Cancel(), syscall.ESRCH)
}

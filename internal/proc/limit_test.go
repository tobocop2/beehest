package proc_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

const droppedLine = "[the start of the output is dropped: it is longer than the limit]\n"

// shellWithLimit returns a runner of sh that holds limit bytes of each stream.
func shellWithLimit(limit int) proc.ExecRunner {
	runner := proc.NewExecRunner("/bin/sh", "")
	runner.Limit = limit

	return runner
}

func TestExecRunner_AStdoutLongerThanTheLimitFailsTheCallAndKeepsItsEnd(t *testing.T) {
	t.Parallel()

	done := shellWithLimit(8).Run(t.Context(), []string{"-c", "printf 'aaaaaaaa\\nbb\\n'; exit 3"})

	assert.Equal(t, model.ExitOutputTooLong, done.ExitCode)
	assert.Equal(t, droppedLine+"bb\n", done.Stdout)
	assert.Contains(t, done.Stderr, "on stdout and ended with exit code 3, so the output is not whole")
}

func TestExecRunner_ATimedOutCallWithALongStdoutNamesBothCauses(t *testing.T) {
	t.Parallel()

	runner := shellWithLimit(8)
	runner.Timeout = time.Second

	done := runner.Run(t.Context(), []string{"-c", "printf 0123456789abcdef; exec sleep 30"})

	assert.Equal(t, model.ExitOutputTooLong, done.ExitCode)
	assert.Contains(t, done.Stderr, "; printed more than")
	assert.Contains(t, done.Stderr, "ended with exit code 124")
}

func TestExecRunner_AStderrLongerThanTheLimitKeepsItsEndAndTheCode(t *testing.T) {
	t.Parallel()

	done := shellWithLimit(8).Run(t.Context(), []string{"-c", "printf 'aaaaaaaa\\nbb\\n' >&2; printf ok"})

	assert.Equal(t, 0, done.ExitCode)
	assert.Equal(t, "ok", done.Stdout)
	assert.Equal(t, droppedLine+"bb\n", done.Stderr)
}

func TestExecRunner_AStdoutAtTheLimitIsWhole(t *testing.T) {
	t.Parallel()

	done := shellWithLimit(8).Run(t.Context(), []string{"-c", "printf abcdefgh"})

	assert.Equal(t, 0, done.ExitCode)
	assert.Equal(t, "abcdefgh", done.Stdout)
}

func TestExecRunner_WithNoLimitSetHoldsNoMoreThanTheOutputLimit(t *testing.T) {
	t.Parallel()

	runner := proc.NewExecRunner("/bin/sh", "")
	print := func(size int) model.CommandResult {
		return runner.Run(t.Context(), []string{"-c", "head -c " + strconv.Itoa(size) + " /dev/zero"})
	}

	whole := print(model.OutputLimit)
	require.Equal(t, 0, whole.ExitCode, whole.Stderr)
	assert.Len(t, whole.Stdout, model.OutputLimit)

	long := print(model.OutputLimit + 1)
	assert.Equal(t, model.ExitOutputTooLong, long.ExitCode)
	assert.Contains(t, long.Stderr, "printed more than 16 MiB on stdout")
	assert.Less(t, len(long.Stdout), model.OutputLimit)
}

func TestExecRunner_ACanceledCallWithALongStdoutKeepsTheCodeOfTheCancel(t *testing.T) {
	t.Parallel()

	printed := filepath.Join(t.TempDir(), "printed")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() {
		for _, err := os.Stat(printed); err != nil && ctx.Err() == nil; _, err = os.Stat(printed) {
			time.Sleep(10 * time.Millisecond)
		}

		cancel()
	}()

	done := shellWithLimit(8).Run(ctx, []string{"-c", "printf 0123456789abcdef; : > " + printed + "; exec sleep 30"})

	assert.Equal(t, 130, done.ExitCode, done.Stderr)
}

func TestTail_SaysThatItDroppedOutputAndMarksIt(t *testing.T) {
	t.Parallel()

	tail := proc.NewTail(4)
	_, err := tail.Write([]byte("a bc"))
	require.NoError(t, err)
	assert.False(t, tail.Cut())
	assert.Equal(t, "a bc", tail.MarkedText())

	_, err = tail.Write([]byte("d"))
	require.NoError(t, err)
	assert.True(t, tail.Cut())
	assert.Equal(t, droppedLine+"bcd", tail.MarkedText())

	// A write of more than twice the limit drops the bytes before the text at once.
	long := proc.NewTail(4)
	_, err = long.Write([]byte("abcdefg x y"))
	require.NoError(t, err)
	assert.Equal(t, droppedLine+"x y", long.MarkedText())
}

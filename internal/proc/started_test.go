package proc

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecRunner_TheStartOfAJobIsNotedWithTheIdOfItsProcessGroup(t *testing.T) {
	t.Parallel()

	var pids []int

	ctx := WithStarted(t.Context(), func(pid int, scope string) {
		pids = append(pids, pid)

		assert.Empty(t, scope, "a job that asks for no scope has none")
	})

	job := ExecRunner{Binary: "sh", Job: true}.Run(ctx, []string{"-c", "ps -o pgid= -p $$"})
	require.Zero(t, job.ExitCode, job.Stderr)

	plain := ExecRunner{Binary: "sh"}.Run(ctx, []string{"-c", "true"})
	require.Zero(t, plain.ExitCode)

	require.Len(t, pids, 1, "a command that is no job is not noted")
	assert.Equal(t, strconv.Itoa(pids[0]), strings.TrimSpace(job.Stdout))
}

func TestExecRunner_AJobThatCannotStartIsNotNoted(t *testing.T) {
	t.Parallel()

	noted := false
	ctx := WithStarted(t.Context(), func(int, string) { noted = true })

	result := ExecRunner{Binary: "true", Dir: t.TempDir() + "/missing", Job: true}.Run(ctx, nil)

	assert.NotZero(t, result.ExitCode)
	assert.False(t, noted)
}

func TestExecRunner_TheStarterStartsTheProcessThatTheCallWaitsFor(t *testing.T) {
	t.Parallel()

	asked := ""
	run := ExecRunner{Binary: "sh", Starter: func(ctx context.Context, cmd *exec.Cmd) (*exec.Cmd, error) {
		asked = strings.Join(cmd.Args, " ")
		other := GroupCommand(ctx, "sh", []string{"-c", "echo other; exit 4"}, "")
		other.Stdout = cmd.Stdout

		return other, other.Start()
	}}

	out := run.Run(t.Context(), []string{"-c", "echo own"})
	assert.Equal(t, "sh -c echo own", asked)
	assert.Equal(t, "other\n", out.Stdout)
	assert.Equal(t, 4, out.ExitCode)
}

func TestNoteStarted_DoesNothingWithNoFunctionInTheContext(t *testing.T) {
	t.Parallel()

	assert.NotPanics(t, func() { NoteStarted(context.Background(), &exec.Cmd{}, "") })
}

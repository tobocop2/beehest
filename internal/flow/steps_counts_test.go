package flow

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
)

// commandLine is the step line of a command call in the class mutation that printed the output and ended with the exit code, as the store records it and the client reads it with the module list of the binary.
func commandLine(t *testing.T, out CommandOutput) StepLine {
	t.Helper()

	data, err := json.Marshal(stepResult{Outputs: commandOutputs(out, 1), Class: mutation.Class})
	require.NoError(t, err)

	registry, err := step.NewRegistry(flowModules())
	require.NoError(t, err)

	lines := stepLines(registry, []dbos.StepInfo{{StepName: "command:work#1", Output: string(data)}}, runDone, false, time.Now())
	require.Len(t, lines, 1)

	return lines[0]
}

// numbersOf returns the four numbers on the line, or nil when the line has none.
func numbersOf(t *testing.T, line StepLine) *mutation.Counts {
	t.Helper()

	if len(line.Fields) == 0 {
		return nil
	}

	var counts mutation.Counts

	require.Len(t, line.Fields, 4)

	for i, into := range []*int{&counts.Applied, &counts.Killed, &counts.Lived, &counts.TimedOut} {
		value, err := strconv.Atoi(line.Fields[i].Value.String())
		require.NoError(t, err)

		*into = value
	}

	return &counts
}

func TestStepLine_ACommandThatPrintedAWholeMutationLogShowsTheFourNumbersOfItsCountsLine(t *testing.T) {
	t.Parallel()

	line := commandLine(t, CommandOutput{Stdout: "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\nmutation-pr: end count=0 printed=0\n"})

	require.NotNil(t, numbersOf(t, line))
	assert.Equal(t, mutation.Counts{Applied: 8, Killed: 6, Lived: 0, TimedOut: 2}, *numbersOf(t, line))

	data, err := json.Marshal(line)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"fields":{"applied":8,"killed":6,"lived":0,"timed_out":2}`, "the four numbers are the fields of the step line, in this order, and a zero shows")
}

func TestStepLine_ACommandWithALivedMutantShowsTheNumbersBesideItsExitCode(t *testing.T) {
	t.Parallel()

	line := commandLine(t, CommandOutput{RC: 1, Stdout: "mutation-pr: applied=8 killed=4 lived=2 timed_out=2\nmutation-pr: lived a.go:3 X\nmutation-pr: lived a.go:4 Y\nmutation-pr: end count=2 printed=2\n"})

	require.NotNil(t, numbersOf(t, line))
	assert.Equal(t, 2, numbersOf(t, line).Lived)
	require.NotNil(t, line.ExitCode)
	assert.Equal(t, 1, *line.ExitCode)
}

func TestStepLine_ACommandWhoseLogIsCutOrHasNoCountsLineShowsNoNumbers(t *testing.T) {
	t.Parallel()

	for name, out := range map[string]CommandOutput{
		"a cut log":                  {Stdout: "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\n"},
		"a log of another tool":      {Stdout: "Killed: 2, Lived: 0\n"},
		"not applicable":             {Stdout: "mutation-pr: not applicable: no change\nmutation-pr: end count=0 printed=0\n"},
		"no candidate":               {Stdout: "mutation-pr: no candidate: no function\nmutation-pr: end count=0 printed=0\n"},
		"a tool error with its code": {RC: 1, Stdout: "mutation-pr: error: no test file names a.go\n"},
		"no output":                  {},
	} {
		line := commandLine(t, out)

		assert.Nil(t, numbersOf(t, line), name)
		require.NotNil(t, line.ExitCode, name)

		data, err := json.Marshal(line)
		require.NoError(t, err)
		assert.NotContains(t, string(data), `"fields"`, name)
	}
}

func TestStepLine_ACommandWhoseStderrHoldsTextShowsNoNumbers(t *testing.T) {
	t.Parallel()

	whole := "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\nmutation-pr: end count=0 printed=0\n"

	refused := commandLine(t, CommandOutput{Stdout: whole, Stderr: "beehest: the log of the host job could not be read: connection reset"})

	assert.Nil(t, numbersOf(t, refused), "the step refuses this log as unreadable, so the line shows no numbers")
	require.NotNil(t, refused.ExitCode)

	blank := commandLine(t, CommandOutput{Stdout: whole, Stderr: " \n"})

	assert.NotNil(t, numbersOf(t, blank), "a blank standard error is no text, as in the step")

	failed := commandLine(t, CommandOutput{RC: 2, Stdout: whole, Stderr: "make: *** [Makefile:136: mutation-pr] Error 1"})

	require.NotNil(t, numbersOf(t, failed), "a failed run keeps its numbers: the step reads its findings, and the standard error of make is no refusal")
	assert.Equal(t, 8, numbersOf(t, failed).Applied)
}

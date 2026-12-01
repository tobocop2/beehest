package flow

import (
	"encoding/json"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/mutation"
)

// commandLine is the step line of a command call that printed the output and ended with the exit code, as the store records it.
func commandLine(t *testing.T, out CommandOutput) StepLine {
	t.Helper()

	data, err := json.Marshal(stepResult{Outputs: commandOutputs(out, 1)})
	require.NoError(t, err)

	return callLine([]dbos.StepInfo{{StepName: "command:mutation#1", Output: string(data)}}, "command:mutation#1")
}

func TestStepLine_ACommandThatPrintedAWholeMutationLogShowsTheFourNumbersOfItsCountsLine(t *testing.T) {
	t.Parallel()

	line := commandLine(t, CommandOutput{Stdout: "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\nmutation-pr: end count=0 printed=0\n"})

	require.NotNil(t, line.Counts)
	assert.Equal(t, mutation.Counts{Applied: 8, Killed: 6, Lived: 0, TimedOut: 2}, *line.Counts)

	data, err := json.Marshal(line)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"applied":8,"killed":6,"lived":0,"timed_out":2`, "the four numbers are fields of the step line, and a zero shows")
}

func TestStepLine_ACommandWithALivedMutantShowsTheNumbersBesideItsExitCode(t *testing.T) {
	t.Parallel()

	line := commandLine(t, CommandOutput{RC: 1, Stdout: "mutation-pr: applied=8 killed=4 lived=2 timed_out=2\nmutation-pr: lived a.go:3 X\nmutation-pr: lived a.go:4 Y\nmutation-pr: end count=2 printed=2\n"})

	require.NotNil(t, line.Counts)
	assert.Equal(t, 2, line.Lived)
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

		assert.Nil(t, line.Counts, name)
		require.NotNil(t, line.ExitCode, name)

		data, err := json.Marshal(line)
		require.NoError(t, err)
		assert.NotContains(t, string(data), `"applied"`, name)
	}
}

func TestStepLine_ACommandWhoseStderrHoldsTextShowsNoNumbers(t *testing.T) {
	t.Parallel()

	whole := "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\nmutation-pr: end count=0 printed=0\n"

	refused := commandLine(t, CommandOutput{Stdout: whole, Stderr: "beehest: the log of the host job could not be read: connection reset"})

	assert.Nil(t, refused.Counts, "the step refuses this log as unreadable, so the line shows no numbers")
	require.NotNil(t, refused.ExitCode)

	blank := commandLine(t, CommandOutput{Stdout: whole, Stderr: " \n"})

	assert.NotNil(t, blank.Counts, "a blank standard error is no text, as in the step")

	failed := commandLine(t, CommandOutput{RC: 2, Stdout: whole, Stderr: "make: *** [Makefile:136: mutation-pr] Error 1"})

	require.NotNil(t, failed.Counts, "a failed run keeps its numbers: the step reads its findings, and the standard error of make is no refusal")
	assert.Equal(t, 8, failed.Applied)
}

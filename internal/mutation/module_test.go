package mutation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/step"
)

func TestStepModule_OwnsTheClassAndAnswersADryRunWithAWholeLog(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{StepModule()})
	require.NoError(t, err)

	answer, owned := registry.DryAnswer(Class)

	require.True(t, owned, "the module owns the class")
	assert.Equal(t, 0, answer.RC)
	assert.True(t, strings.HasSuffix(answer.Stdout, "mutation-pr: end count=0 printed=0\n"), "the log ends with the end marker")
	assert.Contains(t, answer.Stdout, "mutation-pr: not applicable", "a result line comes before the marker")
}

func TestStepModule_ASecondModuleThatOwnsTheClassIsRefused(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{StepModule(), {Name: "counts", Commands: []step.CommandClass{{Class: Class}}}})

	require.ErrorContains(t, err, `both own the command class "mutation"`)
}

func TestStepModule_TheLineReadsTheFourNumbersOfAWholeLogInTheDeclaredOrderAndAZeroStaysANumber(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{StepModule()})
	require.NoError(t, err)

	line, owned := registry.Line(Class)
	require.True(t, owned)

	fields, err := line.Decode(step.CommandRecord{Stdout: "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\n" + endClean})
	require.NoError(t, err)

	data, err := json.Marshal(fields)
	require.NoError(t, err)
	assert.Equal(t, `{"applied":8,"killed":6,"lived":0,"timed_out":2}`, string(data))
}

func TestStepModule_TheLineReadsNoFieldFromAnOutputThatIsNotAWholeLogWithACountsLine(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{StepModule()})
	require.NoError(t, err)

	line, _ := registry.Line(Class)
	whole := "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\n" + endClean

	for name, record := range map[string]step.CommandRecord{
		"a cut log":                     {Stdout: "mutation-pr: applied=8 killed=6 lived=0 timed_out=2\n"},
		"no counts line":                {Stdout: "mutation-pr: not applicable: x\n" + endClean},
		"no output":                     {},
		"text on stderr at exit code 0": {Stdout: whole, Stderr: "log could not be read"},
		"another tool":                  {Stdout: "Killed: 2, Lived: 0\n"},
	} {
		fields, err := line.Decode(record)

		require.NoError(t, err, name)
		assert.Empty(t, fields, name)
	}

	for name, record := range map[string]step.CommandRecord{
		"blank stderr":                  {Stdout: whole, Stderr: " \n"},
		"text on stderr at exit code 2": {RC: 2, Stdout: whole, Stderr: "make: Error 1"},
	} {
		fields, err := line.Decode(record)

		require.NoError(t, err, name)
		assert.Len(t, fields, 4, name)
	}
}

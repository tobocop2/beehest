package mutation_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
)

func TestStepModule_OwnsTheClassAndAnswersADryRunWithAWholeLog(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{mutation.StepModule()})
	require.NoError(t, err)

	answer, owned := registry.DryAnswer(mutation.Class)

	require.True(t, owned, "the module owns the class")
	assert.Equal(t, 0, answer.RC)
	assert.True(t, strings.HasSuffix(answer.Stdout, "mutation-pr: end count=0 printed=0\n"), "the log ends with the end marker")
	assert.Contains(t, answer.Stdout, "mutation-pr: not applicable", "a result line comes before the marker")
}

func TestStepModule_ASecondModuleThatOwnsTheClassIsRefused(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{mutation.StepModule(), {Name: "counts", Commands: []step.CommandClass{{Class: mutation.Class}}}})

	require.ErrorContains(t, err, `both own the command class "mutation"`)
}

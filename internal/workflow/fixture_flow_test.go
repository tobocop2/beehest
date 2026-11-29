package workflow_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/workflow"
)

func TestFixture_AgreesWithTheFlowModule(t *testing.T) {
	t.Parallel()

	module := flow.StepModule()
	table := workflow.FixtureTable()
	want := []string{"json", "struct"}
	repository := map[string]string{}

	for _, builtin := range module.Builtins {
		want = append(want, builtin.Name)

		params, _ := table.Signature(builtin.Name)
		assert.Equal(t, builtin.Params, params, "the signature of %s", builtin.Name)

		results, _ := table.ResultFields(builtin.Name)
		assert.Equal(t, builtin.Results, results, "the result fields of %s", builtin.Name)

		if builtin.NeedsRepository {
			repository[builtin.Name] = builtin.ExemptKeyword
		}
	}

	got := workflow.FixtureBuiltins()
	slices.Sort(got)
	slices.Sort(want)

	assert.Equal(t, want, got, "the fixture names the builtins of the flow module, json and struct")
	assert.Equal(t, repository, workflow.FixtureRepository(), "the fixture marks the builtins of the flow module that need a repository")
}

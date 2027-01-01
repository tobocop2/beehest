package remediation_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

// builtinNames lists the builtins of the flow module, which the example workflows call.
func builtinNames() []string {
	var names []string

	for _, b := range flow.StepModule().Builtins {
		names = append(names, b.Name)
	}

	return names
}

// moduleChecker returns the checker over the flow module, as the binary builds it.
func moduleChecker(t *testing.T) workflow.Checker {
	t.Helper()

	checker, err := flow.CheckerOf([]step.Module{flow.StepModule()})
	require.NoError(t, err)

	return checker
}

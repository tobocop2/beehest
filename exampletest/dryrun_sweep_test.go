package examples_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
)

func TestDryRun_EveryExampleThatNeedsNoServiceRunsToTheEnd(t *testing.T) {
	t.Parallel()

	envs := map[string]map[string]string{
		"local":    {},
		"one-item": {},
		"research": {"RESEARCH_TOOLS": "/tools", "RESEARCH_OUT": "/out"},
	}

	for name, env := range envs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			modules := []step.Module{flow.StepModule(), mutation.StepModule()}

			require.NoError(t, flow.DryRun(t.Context(), modules, filepath.Join(name, "workflow.star"), "12", env, &out), out.String())
		})
	}
}

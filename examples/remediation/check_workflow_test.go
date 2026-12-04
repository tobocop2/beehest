package remediation_test

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/step"
)

func TestCheckWorkflow_ExitsZeroForTheRemediationExample(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "workflow.star"}, cli.BuildInfo{Registry: config.Adapters{}, Version: "x", Modules: []step.Module{flow.StepModule()}}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	require.Empty(t, stdout.String())
	require.Empty(t, stderr.String())
}

func TestExampleRound_ACheckWorkflowOfTheExampleAcceptsRoundPassAndNextPass(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	for _, call := range []string{"round_pass(", "next_pass("} {
		require.Contains(t, string(source), call, "the round of the example is a chain of passes: it calls %s", call)
	}

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "workflow.star"}, cli.BuildInfo{Registry: config.Adapters{}, Version: "x", Modules: []step.Module{flow.StepModule()}}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	require.Empty(t, stdout.String())
	require.Empty(t, stderr.String())
}

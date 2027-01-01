package remediation_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// An agent call of workflow.star that takes its runner from a step of the settings must take the fallback of the same step.
func TestExampleFallback_EachAgentCallOfWorkflowStarThatNamesTheRunnerOfAStepPassesItsFallback(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	stepsOf := func(keyword, helper string) []string {
		var steps []string

		for _, found := range regexp.MustCompile(`(?m)^\s+`+keyword+` = `+helper+`\(round_settings, (.+)\),$`).FindAllStringSubmatch(string(source), -1) {
			steps = append(steps, found[1])
		}

		return steps
	}

	runners := stepsOf("runner", "_runner")
	require.NotEmpty(t, runners)
	require.Equal(t, runners, stepsOf("fallback", "_fallback"))
}

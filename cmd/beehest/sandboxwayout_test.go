package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// The refusal of an agent with no sandbox names each agent of the table that has one, and no agent that has none.
// The text in internal/agent cannot read the table, so this test keeps the two in step.
func TestSandboxRefusalOf_TheWayOutNamesEachAgentWithASandbox(t *testing.T) {
	t.Parallel()

	var boxed, unboxed []string

	for name, entry := range agentEntries(nil) {
		if entry.build().Profile().Sandbox {
			boxed = append(boxed, string(name))
		} else {
			unboxed = append(unboxed, string(name))
		}
	}

	require.NotEmpty(t, boxed)
	require.NotEmpty(t, unboxed)

	for _, name := range unboxed {
		profile := agentEntries(nil)[model.Agent(name)].build().Profile()
		got := agent.SandboxRefusal(agent.Spec{Sandbox: &agent.SandboxPlan{}}, profile, "linux")

		require.Contains(t, got, "or use a runner whose agent has a sandbox: ")

		_, list, _ := strings.Cut(got, "whose agent has a sandbox: ")

		for _, want := range boxed {
			assert.Contains(t, list, want, "the way out of %s names %s", name, want)
		}

		for _, other := range unboxed {
			assert.NotContains(t, list, other, "the way out of %s names %s, which has no sandbox", name, other)
		}
	}
}

package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// planRowsMarker is a phrase that only the plan prompt of the example holds.
const planRowsMarker = "put the rows in that text, one line for each component"

func TestExample_TheImplementPromptPrintsTheEndOfTurnTextOfThePlan(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rows := "ROW-SENTINEL: component x, feature y, citation z, verdict replace"
	prior := rig.h.agents.result

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := prior(request)
		if strings.Contains(request.Prompt, planRowsMarker) {
			result.Text = rows
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	implemented := 0

	for _, request := range rig.h.agents.requests {
		if strings.Contains(request.Prompt, implementMarker) && !strings.Contains(request.Prompt, fixMarker) {
			implemented++

			assert.Contains(t, request.Prompt, "The plan:\n\n"+rows, "the implement step receives the end-of-turn text of the plan step")
		}
	}

	assert.Equal(t, 1, implemented, "one implement step ran")
}

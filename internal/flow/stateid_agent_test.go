package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentRequest_TheAgentStepsOfTwoStateFoldersAreNamedApart(t *testing.T) {
	t.Parallel()

	stateOf := func() string {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, bodyFlow(`agent(model = "m", prompt = "prompts/a.md", inputs = {"what": "x"}, name = "a")`), writeTo)
		require.NoError(t, err)

		seen := rig.h.agents.seen()
		require.Len(t, seen, 1)

		return seen[0].StateID
	}

	first, second := stateOf(), stateOf()

	assert.NotEmpty(t, first)
	assert.NotEqual(t, first, second)
}

package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentStep_AContextLimitThatTheRunComputesOutsideZeroToOneHundredIsRefusedBeforeTheAgentStarts(t *testing.T) {
	t.Parallel()

	for _, percent := range []string{"100 + 1", "0 - 1"} {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow("max_context_percent = "+percent+", "), "x")

		require.ErrorContains(t, err, "max_context_percent must be a whole number from 0 (no limit) to 100", percent)
		assert.Empty(t, rig.h.agents.seen(), percent)
	}

	rig := newAgentRig(t)
	rig.reply("", exited)

	_, err := rig.run(t, agentFlow("max_context_percent = 100, "), "x")

	require.NoError(t, err, "100 is the top of the range")
	assert.Equal(t, 100, rig.h.agents.seen()[0].MaxContextPercent)
}

func TestAgentStep_ALabelChangesNoFieldOfTheRequestOfTheAgent(t *testing.T) {
	t.Parallel()

	request := func(extra string) AgentRequest {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow(extra), "x")

		require.NoError(t, err)
		require.Len(t, rig.h.agents.seen(), 1)

		return rig.h.agents.seen()[0]
	}

	plain, labeled := request(""), request(`label = "a free text", `)

	assert.Equal(t, plain.Call, labeled.Call)
	assert.Equal(t, plain.Prompt, labeled.Prompt)
	assert.Equal(t, plain.Model, labeled.Model)
	assert.Equal(t, plain.Login, labeled.Login)
	assert.Equal(t, plain.NoEdits, labeled.NoEdits)
	assert.Equal(t, plain.Timeout, labeled.Timeout)
	assert.InDelta(t, plain.MaxBudget, labeled.MaxBudget, 0)
	assert.Equal(t, plain.MaxContextPercent, labeled.MaxContextPercent)
	assert.Equal(t, plain.Skills, labeled.Skills)
	assert.Equal(t, plain.Outputs, labeled.Outputs)
}

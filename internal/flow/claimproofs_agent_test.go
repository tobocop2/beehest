package flow

import (
	"strings"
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

		// Two set functions never compare equal, so the comparison of the whole request leaves them out.
		seen := rig.h.agents.seen()[0]
		seen.Started, seen.Prepared, seen.Named, seen.Said, seen.Redact = nil, nil, nil, nil, nil
		// Each rig has its own state folder, so the comparison reads the output file from that folder.
		seen.OutputFile = strings.TrimPrefix(seen.OutputFile, rig.h.opts.StateDir)

		return seen
	}

	assert.Equal(t, request(""), request(`label = "a free text", `))
}

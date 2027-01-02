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

	request := func(extra string) (AgentRequest, []bool) {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow(extra), "x")

		require.NoError(t, err)
		require.Len(t, rig.h.agents.seen(), 1)

		seen := rig.h.agents.seen()[0]
		// Each rig has its own state folder, so the comparison reads the output file from that folder and takes out the id of the folder.
		require.Equal(t, stateIDOf(rig.h.opts.StateDir), seen.StateID)
		seen.OutputFile, seen.StateID = strings.TrimPrefix(seen.OutputFile, rig.h.opts.StateDir), ""

		return seen, takeFuncs(&seen)
	}

	plain, plainFuncs := request("")
	labeled, labeledFuncs := request(`label = "a free text", `)

	assert.Equal(t, plain, labeled)
	assert.Equal(t, plainFuncs, labeledFuncs)
}

// takeFuncs sets each function field of the request and of its talk to nil, because two functions never compare equal.
// It returns which of them were set. A function field that this list does not name fails the comparison of the two requests.
func takeFuncs(request *AgentRequest) []bool {
	set := []bool{
		request.Started != nil, request.Replaced != nil, request.Prepared != nil, request.Named != nil,
		request.Said != nil, request.Redact != nil, request.Warn != nil, request.Paid != nil, request.Stopped != nil,
	}
	request.Started, request.Replaced, request.Prepared, request.Named = nil, nil, nil, nil
	request.Said, request.Redact, request.Warn, request.Paid, request.Stopped = nil, nil, nil, nil, nil

	if request.Talk != nil {
		talk := *request.Talk
		set = append(set, talk.Due != nil, talk.Told != nil, talk.Held != nil, talk.Cut != nil)
		talk.Due, talk.Told, talk.Held, talk.Cut = nil, nil, nil, nil
		request.Talk = &talk
	}

	return set
}

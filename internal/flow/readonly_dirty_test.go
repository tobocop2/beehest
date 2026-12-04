package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// dirtyRig is a tracked rig whose tracked file already differs from HEAD when the call starts.
func dirtyRig(t *testing.T) (*agentRig, string) {
	t.Helper()

	rig, file := trackedRig(t)
	rig.put(file, "earlier")

	return rig, file
}

func TestAgentStep_AReadOnlyCallThatLeavesAFileChangedBeforeItsStartAsItWasHasNoViolation(t *testing.T) {
	t.Parallel()

	rig, _ := dirtyRig(t)
	rig.reply("", exited)

	_, err := rig.run(t, readOnlyFlow("edits = False, "), "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show "}, rig.h.commands.ran())
}

func TestAgentStep_AReadOnlyCallThatChangesAgainAFileChangedBeforeItsStartHasAViolation(t *testing.T) {
	t.Parallel()

	rig, file := dirtyRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		rig.put(file, "later")

		return exited
	}

	_, err := rig.run(t, readOnlyFlow("edits = False, "), "x")

	require.NoError(t, err)
	require.Len(t, rig.h.commands.ran(), 1)
	assert.Contains(t, rig.h.commands.ran()[0], "changed the item folder")
}

func TestAgentStep_AReadOnlyCallThatRestoresAFileChangedBeforeItsStartToHeadHasAViolation(t *testing.T) {
	t.Parallel()

	rig, file := dirtyRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		rig.put(file, "one")

		return exited
	}

	_, err := rig.run(t, readOnlyFlow("edits = False, "), "x")

	require.NoError(t, err)
	require.Len(t, rig.h.commands.ran(), 1)
	assert.Contains(t, rig.h.commands.ran()[0], "changed the item folder")
}

func TestAgentStep_AReadOnlyCallThatCommitsAFileChangedBeforeItsStartHasAViolation(t *testing.T) {
	t.Parallel()

	rig, _ := dirtyRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		gitIn(t, rig.dir, "commit", "-q", "-a", "-m", "earlier")

		return exited
	}

	_, err := rig.run(t, readOnlyFlow("edits = False, "), "x")

	require.NoError(t, err)
	require.Len(t, rig.h.commands.ran(), 1)
	assert.Contains(t, rig.h.commands.ran()[0], "changed the item folder")
}

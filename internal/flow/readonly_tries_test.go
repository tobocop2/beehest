package flow

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// triesFlow is a read-only call with two output tries and a command that shows its violations.
func triesFlow() string {
	return bodyFlow("a = " + agentCallText(`edits = False, outputs = ["verdict"], output_tries = 2, `) + `command(run = ["show", a.verdict, "\n".join(a.violations)])` + "\n")
}

// firstTryChanges runs a read-only call whose first try changes file and leaves no output, and whose second try writes a valid output and changes nothing.
// It returns the commands that the flow ran.
func firstTryChanges(t *testing.T, rig *agentRig, file string) []string {
	t.Helper()

	var tries atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if tries.Add(1) == 1 {
			rig.put(file, "changed by try one")

			return exited
		}

		rig.put(outputPath(request.Prompt), `{"verdict":"approve"}`)

		return exited
	}

	_, err := rig.run(t, triesFlow(), "Write to {{ .output_file }}\n")
	require.NoError(t, err)
	require.EqualValues(t, 2, tries.Load())

	return rig.h.commands.ran()
}

func TestAgentStep_AFirstTryThatChangesAFileFromACleanStartIsStillAViolationAfterTheSecondTry(t *testing.T) {
	t.Parallel()

	rig, file := trackedRig(t)
	ran := firstTryChanges(t, rig, file)

	require.Len(t, ran, 1)
	assert.Contains(t, ran[0], "changed the item folder", "the second try compares with the start of the call, not with the folder that the first try left")
}

func TestAgentStep_AFirstTryThatChangesAFileThatWasDirtyAtTheStartIsStillAViolationAfterTheSecondTry(t *testing.T) {
	t.Parallel()

	rig, file := dirtyRig(t)
	ran := firstTryChanges(t, rig, file)

	require.Len(t, ran, 1)
	assert.Contains(t, ran[0], "changed the item folder")
}

func TestAgentStep_ATwoTryCallThatChangesNoFileHasNoViolationAfterTheSecondTry(t *testing.T) {
	t.Parallel()

	rig, _ := dirtyRig(t)

	var tries atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if tries.Add(1) == 2 {
			rig.put(outputPath(request.Prompt), `{"verdict":"approve"}`)
		}

		return exited
	}

	_, err := rig.run(t, triesFlow(), "Write to {{ .output_file }}\n")
	require.NoError(t, err)
	require.EqualValues(t, 2, tries.Load())
	require.Len(t, rig.h.commands.ran(), 1)
	assert.NotContains(t, rig.h.commands.ran()[0], "changed the item folder")
}

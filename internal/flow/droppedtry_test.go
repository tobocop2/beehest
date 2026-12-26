package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestResume_AReadOfTheEarlierRunsThatFailsIsNamed(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.repliesInTurn(1, goodVerdict)
	engine := rig.h.engine(t)
	flow := bodyFlow(agentCallText(`outputs = ["verdict"], `))

	_, err := engine.RunFile(testItem, testProject, flowFile(t, flow, "Write to {{ .output_file }}\n"), modeOff())
	require.NoError(t, err)

	later, err := engine.runsAfter(testRun, 0, aStep)
	require.NoError(t, err)
	require.Len(t, later, 1)

	for name, none := range map[string]struct {
		here int
		call string
	}{"no run after the step": {1000, aStep}, "another call": {0, "agent:b#1"}} {
		later, err = engine.runsAfter(testRun, none.here, none.call)
		require.NoError(t, err)
		require.Empty(t, later, name)
	}

	failing := func(at int) *Engine { return &Engine{ctx: &failingRead{Context: engine.ctx, at: at}} }

	_, err = failing(1).runsAfter(testRun, 0, aStep)
	require.ErrorContains(t, err, "list the earlier agent runs of run "+testRun+": the store failed")

	_, err = failing(2).runsAfter(testRun, 0, aStep)
	require.ErrorContains(t, err, "read the earlier agent runs of run "+testRun+": the store failed")

	_, err = (&script{e: failing(1), ctx: engine.ctx}).readyOutput(t.Context(), agentArgs{declared: []workflow.Output{{Name: "verdict"}}}, PhaseInput{})
	require.ErrorContains(t, err, "the store failed")

	_, err = runsOfCall([]dbos.WorkflowStatus{{ID: "phase-x", Input: "not a phase", Output: "{}"}}, aStep)
	require.ErrorContains(t, err, "read the agent run phase-x")
}

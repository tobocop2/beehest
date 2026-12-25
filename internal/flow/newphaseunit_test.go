package flow

import (
	"context"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

func TestNewPhase_AReadOfTheStoreThatFailsIsNamed(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, capFile(t, bodyFlow(agentCallText(""))), modeOff())
	require.ErrorContains(t, err, "refused")

	phases := phaseRows(t, engine, testRun)
	require.Len(t, phases, 1)

	failing := func(at int) *failingRead { return &failingRead{Context: engine.ctx, at: at} }

	_, err = (&Engine{ctx: failing(2)}).freePhaseID(phases[0].ID)
	require.ErrorContains(t, err, "read the phase "+phases[0].ID+"-r2: the store failed")

	_, _, err = (&Client{flow: failing(1)}).canceledPhaseStep(testRun)
	require.ErrorContains(t, err, "read the steps of "+testRun)

	_, _, err = (&Client{flow: failing(2)}).canceledPhaseStep(testRun)
	require.ErrorContains(t, err, "read workflow "+phases[0].ID)

	counted := &failingRead{Context: engine.ctx}
	_, err = (&Client{flow: counted}).leaseCut(testRun)
	require.NoError(t, err)

	err = (&Client{flow: failing(counted.seen + 1)}).resumeCanceled(testRun, "")
	require.ErrorContains(t, err, "the store failed")
}

func TestNewPhase_ACanceledRunGoesToTheQueueItIsGiven(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)
	engine := canceledAtTheAgent(t, rig, capFile(t, bodyFlow(agentCallText(""))))
	require.NoError(t, engine.Shutdown(t.Context()))

	client := rig.h.client(t, testVersion)
	require.NotEqual(t, itemsQueueOf(0), storedRun(t, client, testRun).QueueName)

	require.NoError(t, client.resumeCanceled(testRun, itemsQueueOf(0)))
	require.Equal(t, itemsQueueOf(0), storedRun(t, client, testRun).QueueName)
}

func TestNewPhase_ARunWhoseRecordsCannotBeReadProvesNoStopAtTheContextCap(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.engine(t)
	failing := &failingRead{Context: engine.ctx, at: 1}

	require.Empty(t, (&Engine{ctx: failing}).firstUnreported([]ledger.Unpriced{{Run: testRun, Name: "a"}}).why)
	require.Equal(t, 1, failing.seen, "the read ran")
}

func TestNewPhase_APhaseWhoseInputIsNotReadableIsNamed(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)
	_, err := dbos.Enqueue[any](client.flow, queueName, phaseName, "not a phase", dbos.WithEnqueueWorkflowID("phase-x"), dbos.WithEnqueueQueuePartitionKey(testLogin))
	require.NoError(t, err)

	records := []dbos.StepInfo{{StepName: phaseName, ChildWorkflowID: "phase-x"}}

	require.ErrorContains(t, showNewPhases(client.store(), testRun, records, nil), "read the input of phase-x")
}

func TestNewPhase_AnEngineThatStopsBeforeThePhaseStartsLeavesTheRunOpen(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	holdClaim(engine, "", claimHold{renewed: time.Now()})

	_, err = engine.queuePhase(engine.ctx, PhaseInput{Item: testItem, Project: testProject, Login: testLogin})
	require.ErrorContains(t, err, "queue the agent step of item 12")
	require.NotErrorIs(t, err, context.Canceled)

	require.NoError(t, engine.Shutdown(t.Context()))
	holdClaim(engine, "", claimHold{renewed: time.Now()})

	_, err = engine.queuePhase(engine.ctx, PhaseInput{Item: testItem, Project: testProject, Login: testLogin})
	require.ErrorIs(t, err, context.Canceled, "the library records a run as failed for any other error")
}

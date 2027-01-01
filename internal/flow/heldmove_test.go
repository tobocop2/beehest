package flow

import (
	"fmt"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldJob is the build job of a held gate as the store holds it: where it queues, and what it recorded.
type heldJob struct {
	row   dbos.WorkflowStatus
	steps []string
}

// jobOfGate reads the one build job of the test store.
func jobOfGate(t *testing.T, client *Client) heldJob {
	t.Helper()

	rows, err := client.store().Exact(dbos.WithFilterName(hostJobName))
	require.NoError(t, err)
	require.Len(t, rows, 1, "the gate has one build job")

	steps, err := dbos.GetWorkflowSteps(client.flow, rows[0].ID, dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	job := heldJob{row: rows[0]}
	for _, step := range steps {
		job.steps = append(job.steps, fmt.Sprintf("%d %s %v", step.StepID, step.StepName, step.Output))
	}

	return job
}

func TestHeldGateMove_AReleaseStartsTheJobOnTheBuildOfTheRunAndTheRunEnds(t *testing.T) {
	t.Parallel()

	for name, canceled := range map[string]bool{"move": false, "cancel_then_move": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				heldGateMove(t, h, canceled)
			})
		})
	}
}

// heldGateMove holds the gate of a run, moves the run to another build, after a cancel when canceled, releases the gate and waits for the end of the run.
func heldGateMove(t *testing.T, h *harness, canceled bool) {
	t.Helper()

	gate := newMachineGate(t)
	h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
	engine := nextEngine(t, h, gate)
	client := h.client(t, testVersion)

	first := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))
	gate.awaitPoll(t, first, 0)
	require.NoError(t, client.HoldGate(testItem))
	h.tick(t)
	waitOn(t, condition(gate.stopped))

	if canceled {
		require.NoError(t, client.Cancel(testItem))
		h.tick(t)
		require.Error(t, receive(t, first).err)
	}

	require.NoError(t, engine.Shutdown(t.Context()))

	if !canceled {
		require.Error(t, receive(t, first).err)
	}

	held := jobOfGate(t, client)
	require.NotEmpty(t, held.steps, "the job recorded the start of its program")

	expireLease(h)

	moved := h.client(t, otherBuild)
	require.NoError(t, moved.ResumeOnThisBuild(testItem))

	h.opts.Version = otherBuild
	next := nextEngine(t, h, gate)

	open, ok, err := moved.readGate(testItem)
	require.NoError(t, err)
	require.True(t, ok && open.held(), "the move keeps the gate on hold")
	require.Equal(t, 1, gate.jobs(), "a held gate starts no job")

	require.NoError(t, moved.ReleaseGate(testItem))
	waitOn(t, condition(func() bool { return gate.polls(1) > 0 }))
	gate.finish(1)

	var last run

	waitOn(t, condition(func() bool {
		got, found, err := latestRun(next.store(), testItem)
		last = got

		return err == nil && found && got.terminal()
	}))

	assert.Equal(t, runDone, stateOf(last.Status.Status), "the run ends: %v", last.Status.Error)
	assert.Equal(t, 2, gate.jobs(), "the host ran the job before the hold and one job after the release")
	assert.EqualValues(t, 2, gate.submits.Load(), "no job was submitted a third time")

	after := jobOfGate(t, moved)
	assert.Equal(t, held.row.ID, after.row.ID, "the release opens the same job")
	assert.Equal(t, moved.version, after.row.ApplicationVersion, "the job runs on the build of the run")
	assert.Equal(t, held.row.QueueName, after.row.QueueName, "the job keeps the queue of the slots of its host")
	assert.Equal(t, held.row.QueuePartitionKey, after.row.QueuePartitionKey, "the job keeps the slot of its host")
	require.Greater(t, len(after.steps), len(held.steps))
	assert.Equal(t, held.steps, after.steps[:len(held.steps)], "the job keeps the record of what it did before the move")
}

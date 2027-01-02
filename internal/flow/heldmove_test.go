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

func TestGateCommand_ACommandInTheMiddleOfAMoveLeavesTheGateOnTheBuildOfTheRun(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		held    bool
		command func(*Client) error
		refused string
	}{
		"release":  {held: true, command: func(c *Client) error { return c.ReleaseGate(testItem) }},
		"hold":     {command: func(c *Client) error { return c.HoldGate(testItem) }, refused: "waits for its host and does not run"},
		"priority": {command: func(c *Client) error { return c.SetGatePriority(testItem, "P0") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				gate := newMachineGate(t)
				h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
				engine := nextEngine(t, h, gate)
				first := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))
				gate.awaitPoll(t, first, 0)

				if test.held {
					holdUntilStopped(t, h, gate)
				}

				require.NoError(t, engine.Shutdown(t.Context()))
				require.Error(t, receive(t, first).err)
				expireLease(h)

				moved, other := h.client(t, otherBuild), h.client(t, otherBuild)
				commanded := make(chan error, 1)

				// The command starts after the cancel of the move and before its first rewind. The move goes on when the command ended or waits for the lock of the move.
				spyOn(t, moved).onCanceled = func() {
					ids := make(chan string, 1)

					go func() {
						ids <- goroutineID()
						commanded <- test.command(other)
					}()

					waits := blockedIn(receive(t, ids), "flock.(*Flock).Lock")
					waitOn(t, condition(func() bool { return len(commanded) > 0 || waits() }))
				}

				require.NoError(t, moved.ResumeOnThisBuild(testItem))

				err := receive(t, commanded)
				if test.refused == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, test.refused)
				}

				rows, err := moved.store().Exact(dbos.WithFilterName(exclusiveName))
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Equal(t, moved.version, rows[0].ApplicationVersion, "the gate moved with its run")

				h.opts.Version = otherBuild
				finishJobsUntilDone(t, nextEngine(t, h, gate), gate)
			})
		})
	}
}

// holdUntilStopped holds the gate of the item and waits for the stop of its job.
func holdUntilStopped(t *testing.T, h *harness, gate *machineGate) {
	t.Helper()
	require.NoError(t, h.client(t, testVersion).HoldGate(testItem))
	h.tick(t)
	waitOn(t, condition(gate.stopped))
}

// finishJobsUntilDone ends each job of the gate until the run of the item is done.
func finishJobsUntilDone(t *testing.T, engine *Engine, gate *machineGate) {
	t.Helper()

	waitOn(t, condition(func() bool {
		for n := range gate.jobs() {
			gate.finish(n)
		}

		last, found, err := latestRun(engine.store(), testItem)

		return err == nil && found && stateOf(last.Status.Status) == runDone
	}))
}

// openJobInHook is the hook of a hold rig that opens the canceled job itself, on the build that version names, before the gate does. It sends the error of the open.
func openJobInHook(version func(*Engine) string, opened chan<- error) func(*Engine, dbos.Context) {
	return func(engine *Engine, ctx dbos.Context) {
		id, err := dbos.GetWorkflowID(ctx)
		if err != nil {
			opened <- err

			return
		}

		jobs, err := engine.store().List(dbos.WithFilterName(hostJobName), dbos.WithFilterParentWorkflowID(id))
		if err != nil || len(jobs) != 1 {
			opened <- fmt.Errorf("read the job of %s: %d jobs: %w", id, len(jobs), err)

			return
		}

		steps, err := dbos.GetWorkflowSteps(engine.ctx, jobs[0].ID)
		if err == nil {
			_, err = dbos.RewindWorkflow[ExclusiveOutput](engine.ctx, jobs[0].ID, dbos.WithRewindStartStep(uint(stepsEnd(steps))),
				dbos.WithRewindQueue(jobs[0].QueueName), dbos.WithRewindApplicationVersion(version(engine)))
		}

		opened <- err
	}
}

// holdAndRelease holds the running gate of item 1 and releases it after its job ended.
func holdAndRelease(t *testing.T, rig holdRig) {
	t.Helper()

	rig.expect(t, "start 1")

	running := rig.attemptsOfRunningJob(t)

	require.NoError(t, rig.client.HoldGate("1"))
	rig.h.tick(t)
	receive(t, running)
	require.NoError(t, rig.client.ReleaseGate("1"))
}

func TestHeldGateMove_AJobThatIsOpenAlreadyOnThisBuildRunsOnce(t *testing.T) {
	t.Parallel()

	gated := newStopGate("1")
	opened := make(chan error, 1)
	rig := newStoppedHoldRig(t, gated, openJobInHook(func(engine *Engine) string { return engine.version }, opened))

	ended := rig.queue("1")
	holdAndRelease(t, rig)
	require.NoError(t, receive(t, opened))

	rig.expect(t, "start 1")
	rig.let("1")
	rig.expect(t, "end 1")
	require.NoError(t, receive(t, ended).err, "the gate takes the result of the job that is open")
	assert.Empty(t, gated.events, "the program runs once after the release")
}

func TestHeldGateMove_AJobThatIsOpenOnAnotherBuildFailsTheGate(t *testing.T) {
	t.Parallel()

	opened := make(chan error, 1)
	rig := newStoppedHoldRig(t, newStopGate("1"), openJobInHook(func(*Engine) string { return applicationVersion(otherBuild) }, opened))

	ended := rig.queue("1")
	holdAndRelease(t, rig)
	require.NoError(t, receive(t, opened))

	require.ErrorContains(t, receive(t, ended).err, "reopen the canceled job", "no engine of this build takes the job, so the gate does not wait for it")
}

func TestHeldGateMove_TheStepsThatOpenAJobAgainCountAsItsWait(t *testing.T) {
	t.Parallel()

	var after []dbos.StepInfo
	for _, name := range []string{resultStepName, jobStopStepName, rewindStepName, jobOpenStepName, resultStepName, "gate:next"} {
		after = append(after, dbos.StepInfo{StepName: name, ChildWorkflowID: map[bool]string{true: "g"}[name == resultStepName]})
	}

	assert.Equal(t, len(after)-1, waitsOf(after, "g"))
}

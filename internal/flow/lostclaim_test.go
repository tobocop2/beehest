package flow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// writingGate is a gate on this machine whose step writes to a file until its context ends or the test lets it pass.
type writingGate struct {
	cleanTree

	file    string
	started chan struct{}
	stopped chan error
	pass    atomic.Bool
}

func newWritingGate(t *testing.T) *writingGate {
	t.Helper()

	return &writingGate{file: filepath.Join(t.TempDir(), "written"), started: make(chan struct{}, 8), stopped: make(chan error, 8)}
}

func (*writingGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (*writingGate) Submit(context.Context, string, string, string, string, string, string, model.Slot) (GateJob, error) {
	return GateJob{Head: gatedHead}, nil
}

func (g *writingGate) Run(ctx context.Context, _, _, _ string, _ GateJob) (GateResult, error) {
	g.started <- struct{}{}

	for !g.pass.Load() {
		if err := g.write(); err != nil {
			return GateResult{}, err
		}

		select {
		case <-ctx.Done():
			g.stopped <- context.Cause(ctx)

			return GateResult{}, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}

	return GateResult{Passed: true, Head: gatedHead, Steps: commandStep(true)}, nil
}

// write adds one byte to the file.
func (g *writingGate) write() error {
	file, err := os.OpenFile(g.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, privateMode)
	if err != nil {
		return err
	}

	_, err = file.WriteString("x")

	return errors.Join(err, file.Close())
}

// size is the number of bytes that the gate wrote.
func (g *writingGate) size(t *testing.T) int64 {
	t.Helper()

	info, err := os.Stat(g.file)
	require.NoError(t, err)

	return info.Size()
}

// claimLosses are the ways that a run loses its claim while it runs. Each needs one tick after it.
var claimLosses = map[string]func(h *harness, clk *leaseClock){
	"another engine took it": func(h *harness, _ *leaseClock) {
		h.beats.fail(testOwner+testItem, "another engine holds the claim", nil)
	},
	"it expired": func(_ *harness, clk *leaseClock) { clk.advance(trustLimit) },
}

// onLosses runs the case for each way to lose a claim, on both stores.
func onLosses(t *testing.T, run func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock))) {
	t.Helper()

	for name, lose := range claimLosses {
		onStores(t, name, 1, func(t *testing.T, on func(*harness)) {
			t.Helper()
			run(t, on, lose)
		})
	}
}

// lostEngine is an engine over the harness with the gate and a clock that the test moves.
func lostEngine(t *testing.T, h *harness, gate Gate) (*Engine, *leaseClock) {
	t.Helper()

	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	deps := h.deps()
	deps.Gate = gate
	clk.install(&deps.Clock)

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	dbos.RegisterWorkflow(engine.ctx, gateQueuer{engine}.queue, dbos.WithWorkflowName("test-queue-gate"))
	dbos.RegisterWorkflow(engine.ctx, gateCutter{engine}.cut, dbos.WithWorkflowName("test-cut-gates"))
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

	return engine, clk
}

// gateCutter is a run that cancels the gates of another run, for a test that calls the cancel again.
type gateCutter struct{ engine *Engine }

func (g gateCutter) cut(ctx dbos.Context, run string) (string, error) {
	return "", g.engine.cancelGates(ctx, run)
}

// cutGates cancels the gates of the run in a run of its own.
func cutGates(t *testing.T, engine *Engine, run string) {
	t.Helper()

	handle, err := dbos.RunWorkflow(engine.ctx, gateCutter{engine}.cut, run)
	require.NoError(t, err)

	_, err = resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)
}

// stepsOf reads the recorded steps of the test run with their outputs.
func stepsOf(t *testing.T, engine *Engine) []dbos.StepInfo {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun, dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	return steps
}

// lostGateRows lists the gates of the test run in the store.
func lostGateRows(t *testing.T, engine *Engine) []dbos.WorkflowStatus {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(exclusiveName), dbos.WithFilterParentWorkflowID(testRun))
	require.NoError(t, err)

	return rows
}

// endsLost waits for the end of the run, and requires that it lost its claim and that its one gate is canceled at that moment.
func endsLost(t *testing.T, engine *Engine, run <-chan runOutcome) {
	t.Helper()

	require.ErrorIs(t, receive(t, run).err, errClaimLost)

	rows := lostGateRows(t, engine)
	require.Len(t, rows, 1)
	require.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status, "the gate of a run that lost its claim is canceled before the run ends")
}

func TestLostClaim_AGateOnThisMachineStopsItsWritesAndAResumeRunsItAgain(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		h := newHarness(t)
		on(h)

		gate := newWritingGate(t)
		engine, clk := lostEngine(t, h, gate)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(`command(name = "before", run = ["before"])
g = gate(name = "check")
command(name = "after", run = ["after", str(g.passed)])
`)))

		receive(t, gate.started)
		lose(h, clk)
		h.tick(t)

		endsLost(t, engine, run)
		h.tick(t)
		require.ErrorIs(t, receive(t, gate.stopped), gatepkg.ErrCanceled, "the gate stops for the reason that a cancel by the user gives")

		written := gate.size(t)

		h.tick(t)
		assert.Equal(t, written, gate.size(t), "a stopped gate writes nothing")

		h.beats.fail("", "", nil)
		gate.pass.Store(true)

		_, err := resumeAndJoin(t, engine, h.client(t, testVersion))

		require.NoError(t, err, "the resumed run runs the canceled gate again and goes on")
		assert.Equal(t, []string{"before", "after True"}, h.commands.ran(), "no finished step runs again")

		rows := lostGateRows(t, engine)
		require.Len(t, rows, 1, "the same gate runs again")
		assert.Negative(t, gateCut(stepsOf(t, engine), -1), "the resume drops the record of the cancel")
	})
}

func TestLostClaim_AQueuedGateNeverStarts(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		h := newHarness(t)
		on(h)

		gate := newWritingGate(t)
		engine, clk := lostEngine(t, h, gate)

		first := queueHostGate(engine, testProject, "other", "A", "")
		receive(t, gate.started)

		run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))
		waitOn(t, condition(exclusiveQueued(engine, 1)))
		lose(h, clk)
		h.tick(t)

		endsLost(t, engine, run)

		gate.pass.Store(true)
		require.NoError(t, receive(t, first).err, "the gate of another run goes on")
		assert.Empty(t, gate.started, "the canceled gate never starts")
	})
}

func TestLostClaim_AGateOnABuildHostStopsItsJob(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		gate := newMachineGate(t)
		h := newHarness(t)
		on(h)
		h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)

		engine, clk := lostEngine(t, h, gate)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))

		gate.awaitPoll(t, run, 0)
		lose(h, clk)
		h.tick(t)

		endsLost(t, engine, run)
		h.tick(t)
		waitOn(t, condition(gate.stopped))
	})
}

// causeCommands runs each program until its context ends, and reports the cause of the end.
type causeCommands struct {
	*fakeCommands

	started chan struct{}
	causes  chan error
}

func (c causeCommands) Run(ctx context.Context, _ CommandRequest) (CommandOutput, error) {
	c.started <- struct{}{}
	<-ctx.Done()
	c.causes <- context.Cause(ctx)

	return CommandOutput{}, ctx.Err()
}

func TestLostClaim_AGateProgramEndsWithTheCauseThatStopsAHostJob(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		h := newHarness(t)
		on(h)

		programs := causeCommands{fakeCommands: h.commands, started: make(chan struct{}, 1), causes: make(chan error, 1)}
		clk := &leaseClock{now: time.Unix(1_000_000, 0)}
		engine := launchedWith(t, h, func(deps *Deps) {
			clk.install(&deps.Clock)
			deps.Commands = programs
		})
		run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check", run = ["check"])`)))

		receive(t, programs.started)
		lose(h, clk)
		h.tick(t)

		endsLost(t, engine, run)
		h.tick(t)

		cause := receive(t, programs.causes)
		require.ErrorIs(t, cause, host.ErrCanceled)
		assert.ErrorIs(t, cause, gatepkg.ErrCanceled)
	})
}

func TestLostClaim_AStopOfTheEngineCancelsNoGate(t *testing.T) {
	t.Parallel()

	onStores(t, "stop", 1, func(t *testing.T, on func(*harness)) {
		t.Helper()

		h := newHarness(t)
		on(h)

		gate := newWritingGate(t)
		engine, _ := lostEngine(t, h, gate)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

		receive(t, gate.started)
		require.NoError(t, engine.Shutdown(t.Context()))
		require.Error(t, receive(t, run).err)

		rows, err := h.client(t, testVersion).store().List(dbos.WithFilterName(exclusiveName))
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, dbos.WorkflowStatusPending, rows[0].Status, "the next engine runs the gate")
	})
}

// refuseCancel makes the state database refuse each cancel of a run.
const refuseCancel = `CREATE TRIGGER refuse_cancel BEFORE UPDATE OF status ON workflow_status WHEN NEW.status = 'CANCELLED' BEGIN SELECT RAISE(ABORT, 'no cancel'); END`

// refusedCuts is the number of tries to cancel the gates of a lost run that the engine of h logged as refused.
func refusedCuts(t *testing.T, h *harness) int {
	t.Helper()

	log, err := os.ReadFile(filepath.Join(h.opts.StateDir, logFileName))
	require.NoError(t, err)

	return strings.Count(string(log), "cannot cancel the gates of a run that lost its claim")
}

func TestLostClaim_AStoreThatRefusesTheCancelIsAskedAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	gate := newWritingGate(t)
	engine, clk := lostEngine(t, h, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

	receive(t, gate.started)
	refuseAttributes(t, h, refuseCancel)
	claimLosses["it expired"](h, clk)
	h.tick(t)
	waitOn(t, condition(func() bool { return refusedCuts(t, h) > 1 }))
	assert.Empty(t, run, "the run does not end while its gate still runs")

	refuseAttributes(t, h, `DROP TRIGGER refuse_cancel`)
	endsLost(t, engine, run)
	h.tick(t)
	require.ErrorIs(t, receive(t, gate.stopped), gatepkg.ErrCanceled)
	gate.pass.Store(true)

	_, err := resumeAndJoin(t, engine, h.client(t, testVersion))
	require.NoError(t, err, "the refused tries leave nothing that the resume stops at")
}

// A canceled run is not the run of this execution any more, so the library refuses each cancel that it asks for. The tries must end at the first refusal.
func TestLostClaim_ACanceledRunThatLosesItsClaimTriesNoSecondCancel(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		h := newHarness(t)
		on(h)

		gate := newWritingGate(t)
		engine, clk := lostEngine(t, h, gate)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

		receive(t, gate.started)
		require.NoError(t, dbos.CancelWorkflows(engine.ctx, []string{testRun}))
		lose(h, clk)
		h.tick(t)

		require.Error(t, receive(t, run).err)
		assert.Zero(t, refusedCuts(t, h), "the run is left, so no try comes after the first")
		assert.Equal(t, dbos.WorkflowStatusPending, lostGateRows(t, engine)[0].Status, "the refused cancel changes nothing")

		gate.pass.Store(true)
	})
}

func TestLostClaim_AStopOfTheEngineEndsTheTries(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, engine.cancelGates(engine.ctx, testRun), "the store of a stopped engine takes no cancel")

	ended := make(chan struct{})

	go func() {
		defer close(ended)

		engine.stopLostGates(engine.ctx, testRun, testItem, testProject)
	}()

	receive(t, ended)
}

func TestLostClaim_AQueuedMergeOfTheRunIsNotCanceled(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	gate := newWritingGate(t)
	engine, _ := lostEngine(t, h, gate)
	first := queueHostGate(engine, testProject, "other", "A", "")
	receive(t, gate.started)

	const parent = "queue-lost-merge"

	gateEndsMu.Lock()
	gateEnds[parent] = make(chan gateEnd, 1)
	gateEndsMu.Unlock()

	_, err := dbos.RunWorkflow(engine.ctx, gateQueuer{engine}.queue, ExclusiveInput{Kind: kindMerge, Run: parent, RunItem: testItem, Project: testProject, Item: "2", Head: "A"}, dbos.WithWorkflowID(parent))
	require.NoError(t, err)
	waitOn(t, condition(exclusiveQueued(engine, 1)))

	cutGates(t, engine, parent)
	assert.True(t, exclusiveQueued(engine, 1)(), "a merge reads the claim when it starts, so the loss does not cancel it")

	gate.pass.Store(true)
	require.NoError(t, receive(t, first).err)
}

// runWithLostClaim gives the harness and the engine of an ended run that lost its claim while its gate ran on this machine. The gate passes when it runs again.
func runWithLostClaim(t *testing.T) (*harness, *Engine) {
	t.Helper()

	h := newHarness(t)

	return h, lostClaimOn(t, h)
}

// lostClaimOn is runWithLostClaim on the harness h.
func lostClaimOn(t *testing.T, h *harness) *Engine {
	t.Helper()

	gate := newWritingGate(t)
	engine, clk := lostEngine(t, h, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

	receive(t, gate.started)
	claimLosses["it expired"](h, clk)
	h.tick(t)
	endsLost(t, engine, run)
	h.tick(t)
	require.ErrorIs(t, receive(t, gate.stopped), gatepkg.ErrCanceled)
	gate.pass.Store(true)

	return engine
}

func TestLostClaim_AResumeThatStopsAfterTheGateIsHealedByTheNextOne(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)

	require.NoError(t, client.reopenCutGates(stepsOf(t, engine)))
	assert.NotEqual(t, dbos.WorkflowStatusCancelled, lostGateRows(t, engine)[0].Status, "the gate is back at work and the run is not")

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)
	assert.Len(t, lostGateRows(t, engine), 1)
}

func TestLostClaim_AResumeThatCannotReopenTheGateKeepsTheRecord(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)

	refuseAttributes(t, h, `CREATE TRIGGER keep_canceled BEFORE UPDATE OF status ON workflow_status WHEN OLD.status = 'CANCELLED' BEGIN SELECT RAISE(ABORT, 'no reopen'); END`)
	require.ErrorContains(t, client.reopen(testRun), "reopen the gate")
	assert.Positive(t, gateCut(stepsOf(t, engine), -1), "the next resume finds the gate by the recorded cancel")

	refuseAttributes(t, h, `DROP TRIGGER keep_canceled`)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)
}

func TestLostClaim_AGateCanceledAfterTheResumeStaysCanceled(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	execStore(t, engine, `UPDATE workflow_status SET status = 'CANCELLED' WHERE workflow_uuid = '`+lostGateRows(t, engine)[0].ID+`'`)
	require.NoError(t, client.reopenCutGates(stepsOf(t, engine)))

	assert.Equal(t, dbos.WorkflowStatusCancelled, lostGateRows(t, engine)[0].Status)
}

// A person can hold the gate after the engine read the gates of the lost run and before it cancels them.
func TestLostClaim_AGateHeldInTheMomentOfTheCancelIsHeldAfterTheResume(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)
	execStore(t, engine, `UPDATE workflow_status SET queue_name = '`+heldQueueName+`' WHERE workflow_uuid = '`+lostGateRows(t, engine)[0].ID+`'`)
	require.NoError(t, client.reopenCutGates(stepsOf(t, engine)), "a resume that stops after the gate")

	handle := resumeRun(t, engine, client)
	row := lostGateRows(t, engine)[0]
	require.Equal(t, dbos.WorkflowStatusEnqueued, row.Status)
	require.Equal(t, heldQueueName, row.QueueName)

	require.NoError(t, client.ReleaseGate(testItem))

	_, err := resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)
}

func TestLostClaim_ARunThatAUserCanceledAfterTheRecordGoesOnAfterOneResume(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	execStore(t, engine, `UPDATE workflow_status SET status = 'CANCELLED', error = NULL WHERE workflow_uuid = '`+testRun+`'`)

	_, err := resumeAndJoin(t, engine, h.client(t, testVersion))
	require.NoError(t, err)
	assert.Len(t, lostGateRows(t, engine), 1, "the run waits for the same gate")
}

func TestLostClaim_AResumeOnAnotherBuildMovesTheGateToThatBuild(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	other := h.client(t, otherBuild)

	require.NoError(t, other.reopen(testRun, dbos.WithRewindApplicationVersion(other.version)))

	row := lostGateRows(t, engine)[0]
	assert.Equal(t, other.version, row.ApplicationVersion, "an engine of the other build runs the gate")
	assert.Equal(t, dbos.WorkflowStatusEnqueued, row.Status)
}

func TestLostClaim_AStoreThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := idleEngine(t, h)
	client, err := OpenClient(t.Context(), h.opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	cut := func(output string) []dbos.StepInfo {
		return []dbos.StepInfo{{StepName: gateCutStepName, Output: output}}
	}
	require.ErrorContains(t, client.reopenCutGates(cut(`["gate-1"]`)), "reopen the gate gate-1")
	require.ErrorContains(t, client.reopenCutGates(cut("no list")), "read the canceled gates of step 0")

	execStore(t, engine, `ALTER TABLE workflow_status RENAME COLUMN parent_workflow_id TO parent_away`)
	require.ErrorContains(t, engine.cancelGates(engine.ctx, testRun), "read the gates of "+testRun)
	execStore(t, engine, `ALTER TABLE workflow_status RENAME COLUMN parent_away TO parent_workflow_id`)
	require.NoError(t, engine.cancelGates(engine.ctx, testRun), "a run with no gate has nothing to cancel")

	require.Error(t, engine.passRecorded(engine.ctx, testRun), "a call outside a run has no step to pass")
	execStore(t, engine, `ALTER TABLE operation_outputs RENAME TO outputs_away`)
	require.ErrorContains(t, engine.passRecorded(engine.ctx, testRun), "read the steps of "+testRun)
	execStore(t, engine, `ALTER TABLE outputs_away RENAME TO operation_outputs`)
}

func TestLostClaim_ARunThatHoldsItsClaimKeepsItsGate(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	gate := newWritingGate(t)
	engine, _ := lostEngine(t, h, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

	receive(t, gate.started)
	engine.stopLostGates(engine.ctx, testRun, testItem, testProject)
	assert.Equal(t, dbos.WorkflowStatusPending, lostGateRows(t, engine)[0].Status)
	require.Error(t, engine.cancelGates(engine.ctx, testRun), "a call outside a run cannot record the cancel")
	assert.Equal(t, dbos.WorkflowStatusPending, lostGateRows(t, engine)[0].Status, "a cancel with no record cancels no gate")

	gate.pass.Store(true)
	require.NoError(t, receive(t, run).err)
}

func TestLostClaim_ACanceledGateWhoseJobIsStillOpenIsCanceledAgain(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h := newHarness(t)
	h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
	engine, clk := lostEngine(t, h, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))

	gate.awaitPoll(t, run, 0)
	claimLosses["it expired"](h, clk)
	h.tick(t)
	endsLost(t, engine, run)
	h.tick(t)
	waitOn(t, condition(gate.stopped))

	job := func() dbos.WorkflowStatusType {
		rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(hostJobName))
		require.NoError(t, err)
		require.Len(t, rows, 1)

		return rows[0].Status
	}

	execStore(t, engine, `UPDATE workflow_status SET status = 'PENDING' WHERE name = '`+hostJobName+`'`)
	cutGates(t, engine, "item-99-r1")
	assert.Equal(t, dbos.WorkflowStatusPending, job(), "the gate of another run is not touched")

	cutGates(t, engine, testRun)
	assert.Equal(t, dbos.WorkflowStatusCancelled, job())
}

// runsAtWork is the number of runs that the engine still counts as at work.
func runsAtWork(engine *Engine) int {
	engine.holds.mu.Lock()
	defer engine.holds.mu.Unlock()

	return len(engine.holds.rows)
}

// A machine that slept wakes after another engine took the database and continued the same run. Its claim is lost, and the gate of the run is now the gate of the other engine.
func TestLostClaim_AnEngineThatWakesCancelsNoGateOfTheNextEngine(t *testing.T) {
	t.Parallel()

	for name, lose := range claimLosses {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := postgresHarness(t)
			database := h.opts.Database
			wire, behind := through(t, database)
			h.opts.Database = behind

			gate, clk := newWritingGate(t), &leaseClock{now: time.Unix(1_000_000, 0)}
			first := wakingEngine(t, h.opts, h.deps(), gate, clk)
			runInBackground2(first, writeFlow(t, bodyFlow(`gate(name = "check")`)))
			receive(t, gate.started)

			wire.end()
			soon(t, func() bool { return lockSession(t, database) == 0 }, "the server frees the lock of the engine that sleeps")

			opts, deps := h.opts, h.deps()
			opts.StateDir, opts.Database = filepath.Join(t.TempDir(), "state"), sameDatabase(t, database)
			deps.Beats, deps.Clock.Tick = &fakeBeats{}, make(chan time.Time)
			next := newWritingGate(t)
			second := wakingEngine(t, opts, deps, next, &leaseClock{now: time.Unix(1_000_000, 0)})
			receive(t, next.started)

			wire.mend()
			lose(h, clk)
			h.tick(t)
			soon(t, func() bool { return runsAtWork(first) == 0 }, "the engine that woke gives the run up")

			rows := lostGateRows(t, second)
			require.Len(t, rows, 1)
			require.Equal(t, dbos.WorkflowStatusPending, rows[0].Status, "the gate that the next engine runs is not canceled")

			next.pass.Store(true)

			handle, err := dbos.RetrieveWorkflow[ItemResult](second.ctx, testRun)
			require.NoError(t, err)

			_, err = resultOfHandle(t, second.ctx, handle)
			require.NoError(t, err, "the run goes on to its end on the next engine")
		})
	}
}

// wakingEngine is an engine over the options with the gate and the clock. Its stop can fail, because the test cuts its database.
func wakingEngine(t *testing.T, opts Options, deps Deps, gate Gate, clk *leaseClock) *Engine {
	t.Helper()

	deps.Gate = gate
	clk.install(&deps.Clock)

	engine, err := NewEngine(t.Context(), opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { t.Log("stop of the engine:", engine.Shutdown(context.WithoutCancel(t.Context()))) })

	return engine
}

func TestLostClaim_AHeldGateStaysHeldThroughTheLossAndAResume(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		gate := newMachineGate(t)
		h := newHarness(t)
		on(h)
		h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
		engine, clk := lostEngine(t, h, gate)
		client := h.client(t, testVersion)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))

		gate.awaitPoll(t, run, 0)
		require.NoError(t, client.HoldGate(testItem))
		h.tick(t)
		waitOn(t, condition(gate.stopped))

		held := func(when string) {
			rows := lostGateRows(t, engine)
			require.Len(t, rows, 1)
			require.Equal(t, dbos.WorkflowStatusEnqueued, rows[0].Status, when)
			require.Equal(t, heldQueueName, rows[0].QueueName, when)
			require.Empty(t, rows[0].Attributes, when)
		}

		held("before the loss")
		lose(h, clk)
		h.tick(t)
		require.ErrorIs(t, receive(t, run).err, errClaimLost)
		held("after the loss")

		h.beats.fail("", "", nil)

		handle := resumeRun(t, engine, client)
		held("after the resume")

		require.NoError(t, client.ReleaseGate(testItem))
		waitOn(t, condition(func() bool { return gate.jobs() == 2 }))
		gate.finish(1)

		_, err := resultOfHandle(t, engine.ctx, handle)
		require.NoError(t, err, "the released gate runs again and the run goes on")
	})
}

// lostAtTheStart gives the next engine over the state of h, after the claim of its run went to another engine while no engine ran. The gate of the run was open.
func lostAtTheStart(t *testing.T, h *harness, gate *writingGate) *Engine {
	t.Helper()

	first, _ := lostEngine(t, h, gate)
	run := runInBackground2(first, writeFlow(t, bodyFlow(`command(name = "before", run = ["before"])
gate(name = "check")
`)))

	receive(t, gate.started)
	require.NoError(t, first.Shutdown(t.Context()))
	require.Error(t, receive(t, run).err)

	claimLosses["another engine took it"](h, nil)

	next, _ := lostEngine(t, h, gate)

	return next
}

func TestLostClaim_AContinuedRunThatLosesItsClaimFirstRunsNoFinishedStepAgain(t *testing.T) {
	t.Parallel()

	onStores(t, "continued", 1, func(t *testing.T, on func(*harness)) {
		t.Helper()

		h := newHarness(t)
		on(h)

		folders := newRepos(t)
		h.trees = presentTrees(folders.tree)
		gate := newWritingGate(t)
		engine := lostAtTheStart(t, h, gate)

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)
		require.ErrorContains(t, err, errClaimLost.Error())
		require.Equal(t, dbos.WorkflowStatusCancelled, lostGateRows(t, engine)[0].Status)

		steps := stepsOf(t, engine)
		assert.Equal(t, gateCutStepName, steps[len(steps)-1].StepName, "the cancel comes after each step that the first engine recorded")
		assert.Zero(t, refusedCuts(t, h), "the first try takes a step id that is free")

		assert.DirExists(t, folders.tree, "the resume goes on in the worktree of the run")

		h.tick(t)
		h.beats.fail("", "", nil)
		gate.pass.Store(true)

		_, err = resumeAndJoin(t, engine, h.client(t, testVersion))
		require.NoError(t, err)
		assert.Equal(t, []string{"before"}, h.commands.ran(), "no finished step runs again")
	})
}

// An engine can stop after it canceled the gates of a lost run and before the run ended. The next engine continues the run.
func TestLostClaim_ARunWhoseEngineStoppedAfterTheCancelStaysLost(t *testing.T) {
	t.Parallel()

	h, first := runWithLostClaim(t)
	execStore(t, first, `UPDATE workflow_status SET status = 'PENDING', error = NULL WHERE workflow_uuid = '`+testRun+`'`)
	require.NoError(t, first.Shutdown(t.Context()))

	folders := newRepos(t)
	h.trees = presentTrees(folders.tree)
	gate := newWritingGate(t)
	gate.pass.Store(true)

	next, _ := lostEngine(t, h, gate)
	handle, err := dbos.RetrieveWorkflow[ItemResult](next.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, next.ctx, handle)
	require.ErrorContains(t, err, "canceled the gates of the run and stopped before the run ended")
	require.ErrorContains(t, err, errClaimLost.Error())
	assert.Empty(t, gate.started, "the canceled gate does not run before the resume")
	assert.DirExists(t, folders.tree, "the resume goes on in the worktree of the run")

	_, err = resumeAndJoin(t, next, h.client(t, testVersion))
	require.NoError(t, err)
}

// The state database can refuse the cancel, and the engine can stop before it tries again. The gate is then still open.
func TestLostClaim_ARunWhoseCancelWasRefusedSaysSoAndItsGateIsCanceledNow(t *testing.T) {
	t.Parallel()

	onStoreCases(t, newHarness, func(t *testing.T, c *storeCase) {
		t.Helper()

		first := lostClaimOn(t, c.harness)
		open := lostGateRows(t, first)[0].ID
		require.NoError(t, first.Shutdown(t.Context()))

		c.exec(t, `UPDATE %soperation_outputs SET output = NULL, error = 'no cancel' WHERE function_name = '`+gateCutStepName+`'`)
		c.exec(t, `UPDATE %sworkflow_status SET status = 'PENDING', error = NULL WHERE workflow_uuid IN ('`+testRun+`', '`+open+`')`)

		folders := newRepos(t)
		c.trees = presentTrees(folders.tree)
		gate := newWritingGate(t)

		c.next(t)
		next, _ := lostEngine(t, c.harness, gate)
		handle, err := dbos.RetrieveWorkflow[ItemResult](next.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, next.ctx, handle)
		require.ErrorContains(t, err, errClaimLost.Error())
		require.ErrorContains(t, err, "tried to cancel the gates of the run, but the state database refused the cancel")
		assert.Equal(t, dbos.WorkflowStatusCancelled, lostGateRows(t, next)[0].Status, "the gate that stayed open is canceled before the run ends")

		c.tick(t)
		gate.pass.Store(true)

		_, err = resumeAndJoin(t, next, c.client(t, testVersion))
		require.NoError(t, err)
	})
}

func TestLostClaim_ARunThatFailsWithItsClaimKeepsItsGate(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	gate := newWritingGate(t)
	first, _ := lostEngine(t, h, gate)
	text := bodyFlow(`gate(name = "check")`)
	file := writeFlow(t, text)
	run := runInBackground2(first, file)

	receive(t, gate.started)
	require.NoError(t, first.Shutdown(t.Context()))
	require.Error(t, receive(t, run).err)
	acc933Write(t, file, strings.Replace(text, "gate(", "now()\n    gate(", 1))

	next, _ := lostEngine(t, h, gate)
	handle, err := dbos.RetrieveWorkflow[ItemResult](next.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, next.ctx, handle)
	require.ErrorContains(t, err, "changed since the run started")
	assert.NotEqual(t, dbos.WorkflowStatusCancelled, lostGateRows(t, next)[0].Status, "a run that failed for another reason cancels no gate")
	assert.Negative(t, gateCut(stepsOf(t, next), -1))

	gate.pass.Store(true)
}

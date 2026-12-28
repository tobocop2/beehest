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
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

	return engine, clk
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
		assert.False(t, stoppedForClaim(rows[0]), "the resume clears the mark")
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

// refuseLostMark makes the state database refuse each write that marks a gate of a lost claim.
const refuseLostMark = `CREATE TRIGGER refuse_lost_mark BEFORE UPDATE OF attributes ON workflow_status WHEN json_extract(NEW.attributes, '$.lost_claim') IS NOT NULL BEGIN SELECT RAISE(ABORT, 'no lost mark'); END`

func TestLostClaim_AStoreThatRefusesTheMarkIsAskedAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	gate := newWritingGate(t)
	engine, clk := lostEngine(t, h, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

	receive(t, gate.started)
	refuseAttributes(t, h, refuseLostMark)
	claimLosses["it expired"](h, clk)
	h.tick(t)
	waitOn(t, condition(func() bool {
		log, err := os.ReadFile(filepath.Join(h.opts.StateDir, logFileName))

		return err == nil && strings.Count(string(log), "cannot cancel the gates of a run that lost its claim") > 1
	}))
	assert.Empty(t, run, "the run does not end while its gate still runs")

	refuseAttributes(t, h, `DROP TRIGGER refuse_lost_mark`)
	endsLost(t, engine, run)
}

func TestLostClaim_AStopOfTheEngineEndsTheTries(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, engine.cancelGates(t.Context(), testRun), "the store of a stopped engine takes no cancel")

	ended := make(chan struct{})

	go func() {
		defer close(ended)

		engine.stopLostGates(testRun, testItem)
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

	require.NoError(t, engine.cancelGates(t.Context(), parent))
	assert.True(t, exclusiveQueued(engine, 1)(), "a merge reads the claim when it starts, so the loss does not cancel it")

	gate.pass.Store(true)
	require.NoError(t, receive(t, first).err)
}

// runWithLostClaim gives the harness and the engine of an ended run that lost its claim while its gate ran on this machine. The gate passes when it runs again.
func runWithLostClaim(t *testing.T) (*harness, *Engine) {
	t.Helper()

	h := newHarness(t)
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

	return h, engine
}

func TestLostClaim_AResumeThatStopsBeforeTheClearIsHealedByTheNextOne(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)

	refuseAttributes(t, h, `CREATE TRIGGER keep_lost_mark BEFORE UPDATE OF attributes ON workflow_status WHEN json_extract(OLD.attributes, '$.lost_claim') IS NOT NULL AND json_extract(NEW.attributes, '$.lost_claim') IS NULL BEGIN SELECT RAISE(ABORT, 'no clear'); END`)
	require.ErrorContains(t, client.reopen(testRun), "reopen the gate")

	row := lostGateRows(t, engine)[0]
	assert.NotEqual(t, dbos.WorkflowStatusCancelled, row.Status, "the gate is back at work")
	assert.True(t, stoppedForClaim(row))

	refuseAttributes(t, h, `DROP TRIGGER keep_lost_mark`)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)
	assert.False(t, stoppedForClaim(lostGateRows(t, engine)[0]))
}

func TestLostClaim_AResumeThatCannotReopenTheGateKeepsTheMark(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)

	refuseAttributes(t, h, `CREATE TRIGGER keep_canceled BEFORE UPDATE OF status ON workflow_status WHEN OLD.status = 'CANCELLED' BEGIN SELECT RAISE(ABORT, 'no reopen'); END`)
	require.ErrorContains(t, client.reopen(testRun), "reopen the gate")
	assert.True(t, stoppedForClaim(lostGateRows(t, engine)[0]), "the next resume finds the gate by its mark")

	refuseAttributes(t, h, `DROP TRIGGER keep_canceled`)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)
}

func TestLostClaim_AGateCanceledAfterTheResumeStaysCanceled(t *testing.T) {
	t.Parallel()

	h, engine := runWithLostClaim(t)
	client := h.client(t, testVersion)
	require.NoError(t, client.reopenLostGates(testRun))

	id := lostGateRows(t, engine)[0].ID
	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, id, map[string]any{"other": true}, dbos.WithMergeAttributes()))
	execStore(t, engine, `UPDATE workflow_status SET status = 'CANCELLED' WHERE workflow_uuid = '`+id+`'`)
	require.NoError(t, client.reopenLostGates(testRun))

	assert.Equal(t, dbos.WorkflowStatusCancelled, lostGateRows(t, engine)[0].Status)
}

func TestLostClaim_AStoreThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := idleEngine(t, h)
	client, err := OpenClient(t.Context(), h.opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())
	require.ErrorContains(t, client.reopenLostGates(testRun), "read the gates of "+testRun)

	execStore(t, engine, `ALTER TABLE workflow_status RENAME COLUMN parent_workflow_id TO parent_away`)
	require.Error(t, engine.cancelGates(t.Context(), testRun))
	execStore(t, engine, `ALTER TABLE workflow_status RENAME COLUMN parent_away TO parent_workflow_id`)
	require.NoError(t, engine.cancelGates(t.Context(), testRun), "a run with no gate has nothing to cancel")
}

func TestLostClaim_ARunThatHoldsItsClaimKeepsItsGate(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	gate := newWritingGate(t)
	engine, _ := lostEngine(t, h, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(`gate(name = "check")`)))

	receive(t, gate.started)
	engine.stopLostGates(testRun, testItem)
	assert.Equal(t, dbos.WorkflowStatusPending, lostGateRows(t, engine)[0].Status)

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
	require.NoError(t, engine.cancelGates(t.Context(), "item-99-r1"))
	assert.Equal(t, dbos.WorkflowStatusPending, job(), "the gate of another run is not touched")

	require.NoError(t, engine.cancelGates(t.Context(), testRun))
	assert.Equal(t, dbos.WorkflowStatusCancelled, job())
}

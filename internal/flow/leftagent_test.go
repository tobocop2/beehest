package flow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
)

// keptRig is an engine whose run of the test item failed beside an agent that an earlier engine left and that still runs.
type keptRig struct {
	h      *harness
	engine *Engine
	client *Client
	shown  *safeBuffer
	file   string
	tree   string
	pid    int
	done   <-chan runOutcome
}

// newKeptRig starts the run and returns when its work ended. The agent step fails at the stop limit, because the left agent holds its item.
func newKeptRig(t *testing.T, newOn func(*testing.T) *harness) keptRig {
	t.Helper()

	rig := keptRig{h: newOn(t), shown: &safeBuffer{}, file: capFile(t, oneAgentFlow)}
	rig.h.opts.Progress = rig.shown
	rig.h.jobStop = time.Second
	rig.tree = realTree(t, rig.h)
	rig.engine = rig.h.opened(t)
	rig.client = rig.h.client(t, testVersion)

	pid, row := leaveAgent(t, rig.engine.dir)
	rig.pid, rig.engine.procs.rows = pid, []groupRow{row}
	require.NoError(t, rig.engine.Launch())

	rig.done = startFile(rig.engine, testItem, testProject, rig.file)
	waitOn(t, condition(func() bool { return strings.Contains(rig.shown.String(), rig.told()) || len(rig.done) == 1 }))

	return rig
}

// told is what the terminal says while the ended run keeps its item.
func (r keptRig) told() string {
	return fmt.Sprintf("the work of run item-12-r1 has ended, and an agent of item 12 that an earlier start of beehest left still runs. The worktree and the claim of item 12 stay until that process ends. Stop the process of that agent (process %d) to free them", r.pid)
}

// requireKept fails unless the run is open and its worktree and its claim stay.
func (r keptRig) requireKept(t *testing.T) {
	t.Helper()

	require.Empty(t, r.done, "the run stays open while the agent runs")
	require.Empty(t, r.h.life.releasedBy(), "the claim stays while the agent runs")
	require.DirExists(t, r.tree)
}

// shownHeld returns what the status shows of the agent that keeps the item of the test run.
func shownHeld(t *testing.T, client *Client) *HeldAgent {
	t.Helper()

	infos, err := client.Status()
	require.NoError(t, err)
	require.Len(t, infos, 1)

	return infos[0].Held
}

func TestRun_AFailedStepKeepsItsItemUntilTheAgentThatStillRunsEnds(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			rig := newKeptRig(t, open)
			rig.requireKept(t)

			beats := len(rig.h.beats.seen())
			waitOn(t, condition(func() bool { rig.h.tick(t); return len(rig.h.beats.seen()) > beats }))
			require.Error(t, rig.client.Resume(testItem), "an open run is not resumed")
			assert.Equal(t, &HeldAgent{Process: rig.pid}, shownHeld(t, rig.client))

			// A new start of the item joins the open run and takes nothing.
			joined := startFile(rig.engine, testItem, testProject, rig.file)

			rig.requireKept(t)
			stopAgent(t, rig.pid)

			failure := receive(t, rig.done).err
			require.ErrorContains(t, failure, fmt.Sprintf("process %d", rig.pid))
			require.Error(t, receive(t, joined).err)
			assert.Equal(t, []string{"owner-12"}, rig.h.life.releasedBy())
			assert.NoDirExists(t, rig.tree)
			assert.Empty(t, rig.h.agents.seen(), "no agent starts beside the one that still runs")
			assert.Equal(t, 1, strings.Count(rig.shown.String(), rig.told()), "the terminal says it once")
			assert.Nil(t, shownHeld(t, rig.client))
		})
	}
}

func TestShutdown_ARunThatWaitsForALeftAgentKeepsItsItemAndEndsAfterTheNextStart(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			rig := newKeptRig(t, open)
			rig.requireKept(t)

			require.NoError(t, rig.engine.Shutdown(t.Context()))
			require.Error(t, receive(t, rig.done).err)
			assert.Empty(t, rig.h.life.releasedBy(), "a stop gives nothing back")
			assert.DirExists(t, rig.tree)
			assert.True(t, alive(rig.pid))

			// The start ends the left agent by its record, and the run then ends as it would have.
			rig.h.engine(t)
			waitOn(t, condition(func() bool { return len(rig.h.life.releasedBy()) > 0 }))
			requireDies(t, rig.pid)
			waitOn(t, condition(func() bool {
				infos, err := rig.client.Status()

				return err == nil && len(infos) == 1 && infos[0].State == runFailed
			}))
			assert.Equal(t, []string{"owner-12"}, rig.h.life.releasedBy())
			assert.NoDirExists(t, rig.tree)
		})
	}
}

func TestCancel_ARunThatWaitsForALeftAgentGoesBackAfterTheAgentEnds(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			rig := newKeptRig(t, open)
			rig.requireKept(t)

			require.NoError(t, rig.client.Cancel(testItem))
			waitOn(t, condition(func() bool { rig.h.tick(t); return len(rig.done) == 1 }))
			require.Error(t, receive(t, rig.done).err)
			waitOn(t, condition(func() bool { return shownHeld(t, rig.client) != nil }))
			assert.Equal(t, &HeldAgent{Process: rig.pid}, shownHeld(t, rig.client))
			assert.Empty(t, rig.h.life.releasedBy())
			assert.DirExists(t, rig.tree)

			stopAgent(t, rig.pid)
			waitOn(t, condition(func() bool { return !markedOn(t, rig.client.flow, testRun) }))
			assert.Equal(t, []string{"owner-12"}, rig.h.life.releasedBy())
			assert.NoDirExists(t, rig.tree)
			assert.Nil(t, shownHeld(t, rig.client))
		})
	}
}

// Another run can hold the item after the claim is lost, so the run that waited releases nothing.
func TestRun_AClaimThatIsLostDuringTheWaitForAnAgentEndsTheRunWithThatError(t *testing.T) {
	t.Parallel()

	rig := newKeptRig(t, newHarness)
	rig.requireKept(t)

	rig.engine.holds.mu.Lock()
	holder, _, found := rig.engine.holds.find(testRun)
	rig.engine.holds.mu.Unlock()
	require.True(t, found)

	rig.engine.holds.fail(holder, "the tracker says so")
	stopAgent(t, rig.pid)

	require.ErrorIs(t, receive(t, rig.done).err, errClaimLost)
}

// The runner stops its agent at a limit or a cap with no cancel. The stop limit starts there, and the item of the failed step stays until the agent ends.
func TestPhase_AnAgentThatItsRunnerStoppedFailsTheStepAtTheStopLimitAndKeepsTheItem(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			rig := newStuckRig(t, open, func(*harness) {}, "21")
			hold := rig.h.agents.talk
			rig.h.agents.talk = func(ctx context.Context, request AgentRequest) {
				request.Stopped()
				hold(ctx, request)
			}

			done := rig.start("21")
			rig.agents(t, 1)

			told := "the work of run item-21-r1 has ended, and the agent of item 21 in run item-21-r1 still runs"
			waitOn(t, condition(func() bool { return strings.Contains(rig.shown.String(), told) || len(done) == 1 }))
			require.Empty(t, done, "the run stays open while the agent runs")
			assert.Contains(t, rig.shown.String(), "the agent of item 21 in run item-21-r1 was told to stop and still runs")
			assert.Empty(t, rig.h.life.releasedBy())

			rig.free["21"]()
			require.ErrorContains(t, receive(t, done).err, "the agent of item 21 in run item-21-r1 was told to stop, did not stop within 2s and still runs")
			assert.Len(t, rig.h.life.releasedBy(), 1)
		})
	}
}

// The stop of the engine waits a moment for an agent that did not stop. The cost of an agent that ends in that time replaces its bound.
func TestShutdown_TheSpendOfAnAgentThatEndsDuringTheStopIsRecorded(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			rig := newStuckRig(t, open, func(h *harness) {
				h.jobStop = 100 * time.Millisecond
				h.agents.result = func(AgentRequest) agent.Result { return costing(1.25) }
			}, "21")
			first := rig.start("21")
			rig.agents(t, 1)
			rig.cancelAndName(t, "21", first)
			rig.markedStuck(t)
			require.False(t, spendRows(t, rig.engine)[0].Cost.Valid, "the cost is not known while the agent runs")

			stopped := make(chan error, 1)

			go func() { stopped <- rig.engine.Shutdown(context.Background()) }()

			waitOn(t, condition(func() bool { return rig.engine.ctx.Err() != nil }))
			rig.free["21"]()
			require.NoError(t, receive(t, stopped))

			assert.InDelta(t, 1.25, storedCost(t, rig.h), 0.001)
		})
	}
}

// storedCost opens the ledger of a stopped engine and returns the cost of its one agent run.
func storedCost(t *testing.T, h *harness) float64 {
	t.Helper()

	held, err := ledger.Open(t.Context(), h.opts.Database, h.opts.StateDir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	rows := spendRows(t, &Engine{ledger: held})
	require.Len(t, rows, 1)
	require.True(t, rows[0].Cost.Valid, "the cost is recorded")

	return rows[0].Cost.Float64
}

func TestStatus_AnAgentThatKeepsItsItemAndCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	rig := newKeptRig(t, newHarness)
	rig.requireKept(t)

	path := rig.client.dir
	rig.client.dir = rig.file
	_, err := rig.client.Status()
	require.ErrorContains(t, err, "read the agent process file")

	rig.client.dir = path

	require.NoError(t, dbos.SetWorkflowAttributes(rig.engine.ctx, testRun, map[string]any{awaitedAttribute: "no number"}, dbos.WithMergeAttributes()))
	_, err = rig.client.Status()
	require.ErrorContains(t, err, "read the process that run item-12-r1 waits for")

	stopAgent(t, rig.pid)
	require.Error(t, receive(t, rig.done).err)
}

func TestRun_AWaitForAnAgentThatCannotBeRecordedIsLoggedAndTriedAgain(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	logged := &safeBuffer{}
	engine.logger = newLogger(logged, runRedactor(nil))

	assert.Zero(t, engine.noteAwaited(t.Context(), "", 7, 0))
	assert.Contains(t, logged.String(), "beehest status does not show it")
}

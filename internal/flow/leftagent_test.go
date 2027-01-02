package flow

import (
	"context"
	"database/sql"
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
	rig.engine = rig.h.engine(t)
	rig.client = rig.h.client(t, testVersion)

	// The start ends each left agent that it can, so this one gets its row after the start, as one that the start could not end.
	pid, row := leaveAgent(t, rig.engine.dir)
	rig.pid = pid

	rig.engine.procs.mu.Lock()
	rig.engine.procs.rows = []groupRow{row}
	rig.engine.procs.mu.Unlock()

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
			requireDies(t, rig.pid)

			// The stop ended the agent by its record, so the next start has nothing to wait for and the run ends as it would have.
			rig.h.engine(t)
			waitOn(t, condition(func() bool { return len(rig.h.life.releasedBy()) > 0 }))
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

	rig.engine.lose(holder, "the tracker says so")

	require.ErrorIs(t, receive(t, rig.done).err, errClaimLost)
	assert.Empty(t, rig.h.life.releasedBy())
	assert.True(t, alive(rig.pid), "the run does not wait for the agent without its claim")
	assert.Nil(t, shownHeld(t, rig.client), "an ended run holds no item")
	stopAgent(t, rig.pid)
}

// runnerStopped starts item 21, whose runner stops its agent with no cancel, and returns when the run waits for that agent after its step failed.
func runnerStopped(t *testing.T, newOn func(*testing.T) *harness, set func(*harness)) (stuckRig, <-chan runOutcome) {
	t.Helper()

	rig := newStuckRig(t, newOn, set, "21")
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

	return rig, done
}

// leftByRunner leaves an agent step that failed at the stop limit after its runner stopped the agent. Its run is open and waits for the agent.
func leftByRunner(t *testing.T, newOn func(*testing.T) *harness) leftWork {
	t.Helper()

	pid := startSleeper(t)
	rig, _ := runnerStopped(t, newOn, func(h *harness) {
		h.agents.pid = pid
		h.jobStop = 100 * time.Millisecond
	})

	return leftWork{h: rig.h, engine: rig.engine, free: rig.free["21"]}
}

// The runner stops its agent at a limit or a cap with no cancel. The stop limit starts there, and the item of the failed step stays until the agent ends.
func TestPhase_AnAgentThatItsRunnerStoppedFailsTheStepAtTheStopLimitAndKeepsTheItem(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			rig, done := runnerStopped(t, open, func(*harness) {})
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
			require.False(t, costIn(t, rig.engine.ledger).Valid, "the cost is not known while the agent runs")

			stopped := make(chan error, 1)

			go func() { stopped <- rig.engine.Shutdown(context.Background()) }()

			waitOn(t, condition(func() bool { return rig.engine.ctx.Err() != nil }))
			rig.free["21"]()
			require.NoError(t, receive(t, stopped))

			held, err := ledger.Open(t.Context(), rig.h.opts.Database, rig.h.opts.StateDir)
			require.NoError(t, err)

			defer func() { require.NoError(t, held.Close()) }()

			assert.Equal(t, sql.NullFloat64{Float64: 1.25, Valid: true}, costIn(t, held))
		})
	}
}

// costIn returns the cost of the one agent run in the ledger.
func costIn(t *testing.T, held *ledger.Ledger) sql.NullFloat64 {
	t.Helper()

	var cost sql.NullFloat64

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT cost FROM spend`).Scan(&cost))

	return cost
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

	// The note of an earlier wait stays on a run that is resumed, and its item can have another agent then.
	require.NoError(t, dbos.SetWorkflowAttributes(rig.engine.ctx, testRun, map[string]any{awaitedAttribute: rig.pid + 1}, dbos.WithMergeAttributes()))
	assert.Nil(t, shownHeld(t, rig.client), "only the noted process holds the item")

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

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	engine.noteAwaited(ended, "", 7, 0)
	assert.NotContains(t, logged.String(), "beehest status does not show it", "a run that ended waits for no process")

	assert.Zero(t, engine.noteAwaited(t.Context(), "", 7, 0))
	assert.Contains(t, logged.String(), "beehest status does not show it")
}

// awayWait is the wait of the test run for a left agent on an engine whose Postgres went away before the wait and stays away.
type awayWait struct {
	shown *safeBuffer
	pid   int
	end   context.CancelFunc
	done  <-chan bool
}

func waitWithNoStore(t *testing.T, stop time.Duration) awayWait {
	t.Helper()

	h, wait := postgresHarness(t), awayWait{shown: &safeBuffer{}}
	h.opts.Progress, h.jobStop = wait.shown, stop
	wire, behind := through(t, h.opts.Database)
	h.opts.Database = behind
	engine := h.engine(t)

	t.Cleanup(wire.mend)

	pid, row := leaveAgent(t, engine.dir)
	wait.pid = pid

	engine.procs.mu.Lock()
	engine.procs.rows = []groupRow{row}
	engine.procs.mu.Unlock()

	wire.drop()

	ctx, end := context.WithCancel(t.Context())
	t.Cleanup(end)

	done := make(chan bool, 1)
	wait.end, wait.done = end, done

	go func() {
		done <- engine.awaitLeftAgent(ctx, &attempt{id: testRun, in: ItemInput{Item: testItem, Project: testProject}})
	}()

	return wait
}

// The stop limit is an hour, so only the end of the run can end the write of the process.
func TestRun_TheEndOfARunEndsItsWaitForAnAgentWhileTheStoreIsAway(t *testing.T) {
	t.Parallel()

	wait := waitWithNoStore(t, time.Hour)
	wait.end()

	assert.True(t, receive(t, wait.done))
	assert.True(t, alive(wait.pid), "the wait ended before the agent")
}

func TestRun_AWaitForAnAgentNamesItsProcessWhileTheStoreIsAway(t *testing.T) {
	t.Parallel()

	wait := waitWithNoStore(t, time.Second)
	waitOn(t, condition(func() bool { return strings.Contains(wait.shown.String(), fmt.Sprintf("(process %d)", wait.pid)) }))

	stopAgent(t, wait.pid)
	assert.True(t, receive(t, wait.done))
}

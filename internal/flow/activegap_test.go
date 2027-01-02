package flow

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusedThenHeld refuses the first claim of item 21 when gate closes, with no end notice to the parent, and holds each later claim of it until free closes.
type refusedThenHeld struct {
	*lateRefusal

	takes atomic.Int32
	free  chan struct{}
}

func (l *refusedThenHeld) Claim(ctx context.Context, project, item, key string) (string, error) {
	if item == l.item && l.takes.Add(1) > 1 {
		<-l.free

		return l.fakeLifecycle.Claim(ctx, project, item, key)
	}

	return l.lateRefusal.Claim(ctx, project, item, key)
}

// typedEvents reads an event with its type from real: dbos.GetEvent accepts no other value from a context that is not its own.
type typedEvents struct {
	dbos.Context

	real dbos.Context
}

func (e typedEvents) GetEvent(_ dbos.Client, id, key string, timeout time.Duration) (any, error) {
	if key == askKey {
		return dbos.GetEvent[Asked](e.real, id, key, timeout)
	}

	return dbos.GetEvent[string](e.real, id, key, timeout)
}

// hookedEngine is an engine of h whose next list of runs, once hook is armed, runs hook.run after the read.
func hookedEngine(t *testing.T, h *harness, change func(*Engine)) (*Engine, *listHook) {
	t.Helper()

	hook := &listHook{run: func() {}}
	engine := h.engineWith(t, func(e *Engine) {
		change(e)

		hook.Context = e.ctx
		e.ctx = typedEvents{Context: hook, real: hook.Context}
	})

	return engine, hook
}

// activeAt asks Active while during runs between the list of the open runs and the reads that follow it.
func activeAt(t *testing.T, engine *Engine, hook *listHook, during func()) bool {
	t.Helper()

	hook.run = during
	hook.armed.Store(true)

	active, err := engine.Active()
	require.NoError(t, err)
	require.False(t, hook.armed.Load(), "the list ran the step between")

	return active
}

// The list lacks the ended child, and the read after it finds the child open.
func TestActive_AChildThatIsOpenedAgainAfterTheListIsWork(t *testing.T) {
	t.Parallel()

	onStoreCases(t, newHarness, func(t *testing.T, h *storeCase) {
		t.Helper()
		h.flowIs(t, endingWorker+"    first_of(runs = runs, name = \"next\")\n")
		life := &refusedThenHeld{lateRefusal: &lateRefusal{fakeLifecycle: h.life, item: "21", gate: make(chan struct{})}, free: make(chan struct{})}
		engine, hook := hookedEngine(t, h.harness, func(e *Engine) { e.deps.Lifecycle = life })
		t.Cleanup(func() { close(life.free) })

		child := runID("21", 1)

		runInBackground(engine, testItem)
		waitOn(t, condition(func() bool { return marked(engine, testRun) }))
		close(life.gate)
		statusIs(t, engine, child, dbos.WorkflowStatusError)
		h.beside(t)

		client := h.client(t, testVersion)
		active := activeAt(t, engine, hook, func() {
			require.NoError(t, client.Resume("21"))
		})

		rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterWorkflowIDs(child))
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.False(t, run{Status: rows[0]}.terminal(), "the child is open again")

		assert.True(t, active)
	})
}

// A run starts a child run and asks a person in one moment: the list lacks the child, and the read after it finds the question.
func TestActive_ARunThatStartsAChildAndAsksAfterTheListIsWork(t *testing.T) {
	t.Parallel()

	onStoreCases(t, newHarness, func(t *testing.T, h *storeCase) {
		t.Helper()
		h.flowIs(t, "def worker(item):\n    command(name = \"w\", run = [\"w\"])\n\n"+
			"def main(item):\n    command(name = \"g\", run = [\"g\"])\n    spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    wait(name = \"held\", question = \"Parent?\")\n")

		holds := map[string]chan struct{}{testItem: make(chan struct{}), "21": make(chan struct{})}
		started := make(chan string, 2)
		h.commands.before = func(ctx context.Context, request CommandRequest) error {
			started <- request.Item

			select {
			case <-holds[request.Item]:
			case <-ctx.Done():
			}

			return nil
		}

		engine, hook := hookedEngine(t, h.harness, func(*Engine) {})
		t.Cleanup(func() { close(holds["21"]) })

		runInBackground(engine, testItem)
		require.Equal(t, testItem, <-started)
		h.beside(t)

		client := h.client(t, testVersion)
		active := activeAt(t, engine, hook, func() {
			close(holds[testItem])
			require.Equal(t, "21", <-started, "the child works")
			shows(t, client, func(info RunInfo) bool { return info.Item == testItem && info.Question != "" })
		})

		assert.True(t, active)
	})
}

// A run that asks has a child that ended, or a child that asks too: neither one is work.
func TestActive_ARunThatAsksBesideAChildWithNoWorkIsNotActive(t *testing.T) {
	t.Parallel()

	for name, worker := range map[string]string{
		"a_child_that_ended": "    return None\n",
		"a_child_that_asks":  "    wait(name = \"held\", question = \"Child?\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onStoreCases(t, newHarness, func(t *testing.T, h *storeCase) {
				t.Helper()
				h.flowIs(t, "def worker(item):\n"+worker+
					"\ndef main(item):\n    spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    wait(name = \"held\", question = \"Parent?\")\n")
				engine := h.engine(t)

				runInBackground(engine, testItem)
				h.beside(t)
				shows(t, h.client(t, testVersion), func(info RunInfo) bool { return info.Item == testItem && info.Question != "" })

				activeIs(t, engine, false)
			})
		})
	}
}

// A move is over for a run that is open again, whether its mark is still there or the row that was read is out of date.
func TestActive_ARunThatIsOpenAgainIsNotUnderAMove(t *testing.T) {
	t.Parallel()

	_, engine, _ := sleepingEngine(t)
	mark := map[string]any{moveAttribute: moveMark{To: engine.version, Queue: itemsQueueName}}
	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, mark, dbos.WithMergeAttributes()))

	rewound, err := engine.allMoving([]string{testRun})
	require.NoError(t, err)
	assert.False(t, rewound, "the run is open and keeps its mark for a moment")

	require.NoError(t, dbos.CancelWorkflow(engine.ctx, testRun))

	rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)

	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, map[string]any{moveAttribute: nil}, dbos.WithMergeAttributes()))
	_, err = dbos.ResumeWorkflow[ItemResult](engine.ctx, testRun)
	require.NoError(t, err)

	// A read of the engine holds the lock for a moment, and the old row reads as moving then.
	waitOn(t, condition(func() bool {
		moving, err := engine.store().underMove(rows[0])

		return err == nil && !moving
	}))
}

// A watched run that the store does not hold is not under a move.
func TestActive_AWatchedRunWithNoRowIsNotUnderAMove(t *testing.T) {
	t.Parallel()

	_, engine, _ := sleepingEngine(t)

	moving, err := engine.allMoving([]string{"item-99-r1"})

	require.NoError(t, err)
	assert.False(t, moving)
}

// A read that Active cannot make is an error, not an idle machine.
func TestActive_AChildRunThatCannotBeListedIsAnError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    wait(name = \"held\", question = \"Parent?\")\n")

	var failing atomic.Bool

	engine := h.engineWith(t, func(e *Engine) {
		e.ctx = typedEvents{Context: failingRunsRead{Context: e.ctx, from: "flow.(*Engine).noChildBeyond", armed: &failing}, real: e.ctx}
	})

	runInBackground(engine, testItem)
	shows(t, h.client(t, testVersion), func(info RunInfo) bool { return info.Item == testItem && info.Question != "" })
	failing.Store(true)

	_, err := engine.Active()

	require.ErrorContains(t, err, "list the child runs of a run that asks")

	failing.Store(false)
}

func TestActive_AWatchedRunThatCannotBeListedIsAnError(t *testing.T) {
	t.Parallel()

	var failing atomic.Bool

	_, engine, _ := sleepingEngine(t, func(e *Engine) {
		e.ctx = failingRunsRead{Context: e.ctx, from: "flow.(*Engine).allMoving", armed: &failing}
	})
	failing.Store(true)

	_, err := engine.allMoving([]string{testRun})

	require.ErrorContains(t, err, "read the child runs that a run waits for")
	require.ErrorContains(t, err, "the store failed")
}

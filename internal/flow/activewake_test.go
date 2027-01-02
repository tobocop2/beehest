package flow

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/claim"
)

// lateRefusal refuses the claim of one item, but only after gate closes, so the parent of its run is in its wait by then.
type lateRefusal struct {
	*fakeLifecycle

	item string
	gate chan struct{}
}

func (l *lateRefusal) Claim(ctx context.Context, project, item, key string) (string, error) {
	if item != l.item {
		return l.fakeLifecycle.Claim(ctx, project, item, key)
	}

	<-l.gate

	return "", &claim.Error{Code: claim.CodeHeld, Message: "item " + item + " is held by another run"}
}

// endingWorker is a flow whose main starts the run of item 21 with a worker that returns at once. A test adds the wait of main.
const endingWorker = "def worker(item):\n    return None\n\ndef asker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n"

// marked reports whether the run is marked as one that only waits for its child runs.
func marked(engine *Engine, run string) bool {
	_, waits := engine.childWaits.Load(run)

	return waits
}

// statusIs waits until the run of id has the status in the store.
func statusIs(t *testing.T, engine *Engine, id string, status dbos.WorkflowStatusType) {
	t.Helper()

	waitOn(t, condition(func() bool {
		rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterWorkflowIDs(id))

		return err == nil && len(rows) == 1 && rows[0].Status == status
	}))
}

// The child ends with no notice to its parent, so the parent stays in its wait and has work to do.
func TestActive_AFirstOfWhoseChildEndsWithNoNoticeIsActive(t *testing.T) {
	t.Parallel()

	for name, flow := range map[string]string{
		"alone": endingWorker + "    first_of(runs = runs, name = \"next\")\n",
		"beside_a_child_that_asks": endingWorker +
			"    first_of(runs = runs.runs + spawn(items = [\"22\"], entry = \"asker\", name = \"other\").runs, name = \"next\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, flow)
			life := &lateRefusal{fakeLifecycle: h.life, item: "21", gate: make(chan struct{})}
			engine := h.engineWith(t, func(e *Engine) { e.deps.Lifecycle = life })

			runInBackground(engine, testItem)
			waitOn(t, condition(func() bool { return marked(engine, testRun) }))
			close(life.gate)
			statusIs(t, engine, runID("21", 1), dbos.WorkflowStatusError)

			staysActive(t, engine)
		})
	}
}

// The canceled call of first_of still waits out its turn, and the resumed run has the same id.
func TestActive_AFirstOfParentThatIsResumedAtOnceIsActive(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, firstOfWorkers)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	runInBackground(engine, testItem)
	shows(t, client, func(info RunInfo) bool { return info.Item == "21" && info.Question != "" })
	activeIs(t, engine, false)
	require.NoError(t, client.Cancel(testItem))
	require.NoError(t, client.Resume(testItem))

	staysActive(t, engine)
}

func TestActive_AFirstOfWhoseRetriedChildAsksIsNotActive(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	failTimes(h, "21", 1)
	h.flowIs(t, "def worker(item):\n    command(name = \"w\", run = [\"w\"])\n    wait(name = \"held\", question = \"Child?\")\n\n"+
		"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", retries = 1, name = \"fan\")\n    first_of(runs = runs, name = \"next\")\n")
	engine := h.engine(t)

	runInBackground(engine, testItem)
	shows(t, h.client(t, testVersion), func(info RunInfo) bool { return info.Item == "21" && info.Question != "" })

	activeIs(t, engine, false)
}

// The first call returns the run of item 22, and the second one waits for the run of item 21 only.
func TestActive_AFirstOfAfterARunThatAnEarlierCallReturnedIsNotActive(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def asker(item):\n    wait(name = \"held\", question = \"Child?\")\n\ndef quick(item):\n    pass\n\n"+
		"def main(item):\n    held = spawn(items = [\"21\"], entry = \"asker\", name = \"fan\")\n    ended = spawn(items = [\"22\"], entry = \"quick\", name = \"short\")\n"+
		"    first_of(runs = held.runs + ended.runs, name = \"one\")\n    first_of(runs = held.runs + ended.runs, name = \"next\")\n")
	engine := h.engine(t)

	runInBackground(engine, testItem)
	shows(t, h.client(t, testVersion), func(info RunInfo) bool { return info.Item == "21" && info.Question != "" })
	looks(t, engine, "next")

	activeIs(t, engine, false)
}

// A message ends the call while the child still asks, so the mark of the call must end with it.
func TestActive_AFirstOfThatReturnsAMessageLeavesNoMark(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n"+
		"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, topics = [\"go\"], name = \"next\")\n    sleep(\"1h\", name = \"own\")\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)

	runInBackground(engine, testItem)
	shows(t, client, func(info RunInfo) bool { return info.Item == "21" && info.Question != "" })
	activeIs(t, engine, false)

	_, err := client.Send(testItem, Outgoing{Topic: "go", Value: text(t, "x")})
	require.NoError(t, err)
	shows(t, client, func(info RunInfo) bool { return info.Item == testItem && !info.Deadline.IsZero() })

	staysActive(t, engine)
}

// sleepingEngine leaves one open run that waits on the clock, and starts an engine whose next list of runs runs hook.run after the read.
func sleepingEngine(t *testing.T, changes ...func(*Engine)) (*harness, *Engine, *listHook) {
	t.Helper()

	h := newHarness(t)
	interruptedAfterTheDeadlineIsRecorded(t, h, writeFlow(t, hourNap))

	hook := &listHook{run: func() {}}
	// The run of the engine reads its fields from the launch on, so a test changes them here and not later.
	engine := h.engineWith(t, func(e *Engine) {
		for _, change := range changes {
			change(e)
		}

		hook.Context = e.ctx
		e.ctx = hook
	})

	return h, engine, hook
}

// A run can enter or leave its wait while Active reads the list, so only one wait that holds on both sides of the list counts.
func TestActive_AMarkThatChangesDuringTheListDoesNotHideTheRun(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct {
		marked bool
		during func(engine *Engine, done func())
	}{
		"the_run_enters_its_wait": {during: func(engine *Engine, _ func()) { engine.onlyWaitsForChildren(testRun, nil) }},
		"the_run_leaves_its_wait": {marked: true, during: func(_ *Engine, done func()) { done() }},
		// The next wait can have a new child that the list lacks.
		"the_run_enters_its_next_wait": {marked: true, during: func(engine *Engine, done func()) {
			done()
			engine.onlyWaitsForChildren(testRun, nil)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, engine, hook := sleepingEngine(t)

			done := func() {}
			if row.marked {
				done = engine.onlyWaitsForChildren(testRun, nil)
			}

			hook.run = func() { row.during(engine, done) }
			hook.armed.Store(true)
			active, err := engine.Active()

			require.NoError(t, err)
			assert.True(t, active)
		})
	}
}

// A run that a live mover has canceled and not yet rewound did not end.
func TestActive_AWatchedChildUnderAMoveDidNotEnd(t *testing.T) {
	t.Parallel()

	_, engine, _ := sleepingEngine(t)
	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, map[string]any{moveAttribute: moveMark{To: engine.version, Queue: itemsQueueName}}, dbos.WithMergeAttributes()))

	held := lockFile(engine.dir, moveLockName)
	taken, err := held.TryLock()
	require.NoError(t, err)
	require.True(t, taken)
	require.NoError(t, dbos.CancelWorkflow(engine.ctx, testRun))

	open, err := engine.allMoving([]string{testRun, testRun})
	require.NoError(t, err)
	assert.True(t, open, "the mover lives, and a call can name a run twice")

	require.NoError(t, held.Unlock())

	// A read of the engine holds the lock for a moment, and the run reads as moving then.
	waitOn(t, condition(func() bool {
		open, err := engine.allMoving([]string{testRun})

		return err == nil && !open
	}))

	open, err = engine.allMoving([]string{"run-gone"})
	require.NoError(t, err)
	assert.False(t, open, "the store has no such run")
}

func TestActive_AWatchedRunThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	_, engine, _ := sleepingEngine(t)
	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, map[string]any{moveAttribute: moveMark{To: engine.version, Queue: itemsQueueName}}, dbos.WithMergeAttributes()))
	require.NoError(t, dbos.CancelWorkflow(engine.ctx, testRun))

	lock := filepath.Join(engine.dir, moveLockName)
	require.NoError(t, os.Mkdir(lock, 0o700))
	t.Cleanup(func() { assert.NoError(t, os.Remove(lock)) })

	_, err := engine.allMoving([]string{testRun})

	require.ErrorContains(t, err, "read the child runs that a run waits for")
}

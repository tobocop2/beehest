package flow

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const askingWorker = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    gather(runs, name = \"fan\", failure = \"return\")\n"

const workingParent = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    sleep(\"1h\", name = \"own\")\n    gather(runs, name = \"fan\", failure = \"return\")\n"

const sleepingWorker = "def worker(item):\n    sleep(\"1h\", name = \"nap\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    gather(runs, name = \"fan\", failure = \"return\")\n"

const firstOfWorkers = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, name = \"next\")\n"

const firstOfSleeper = "def worker(item):\n    sleep(\"1h\", name = \"nap\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, name = \"next\")\n"

const firstOfWithTimeout = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, timeout = \"1h\", name = \"next\")\n"

const firstOfWithTopics = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, topics = [\"go\"], name = \"next\")\n"

// The second first_of has no open run left, so it waits for a message only.
const firstOfWithNoOpenRun = "def worker(item):\n    return None\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, name = \"one\")\n" +
	"    first_of(runs = runs, topics = [\"go\"], name = \"next\")\n"

// The run of item 22 ends, so first_of returns and the parent goes on while the run of item 21 asks.
const firstOfThenWork = "def asker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def quick(item):\n    pass\n\n" +
	"def main(item):\n    held = spawn(items = [\"21\"], entry = \"asker\", name = \"fan\")\n    ended = spawn(items = [\"22\"], entry = \"quick\", name = \"short\")\n" +
	"    first_of(runs = held.runs + ended.runs, name = \"next\")\n    sleep(\"1h\", name = \"own\")\n"

const nestedAsk = "def leaf(item):\n    wait(name = \"held\", question = \"Grandchild?\")\n\n" +
	"def worker(item):\n    runs = spawn(items = [\"31\"], entry = \"leaf\", name = \"deep\")\n    first_of(runs = runs, name = \"deeper\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, name = \"next\")\n"

const nestedSleep = "def leaf(item):\n    sleep(\"1h\", name = \"nap\")\n\n" +
	"def worker(item):\n    runs = spawn(items = [\"31\"], entry = \"leaf\", name = \"deep\")\n    first_of(runs = runs, name = \"deeper\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    first_of(runs = runs, name = \"next\")\n"

const gatherWithTimeout = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    gather(runs, timeout = \"1h\", name = \"fan\", failure = \"return\")\n"

// The run of item 22 ends with no question, and the run of item 21 asks.
const gatherWithAnEndedRun = "def asker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def quick(item):\n    pass\n\n" +
	"def main(item):\n    held = spawn(items = [\"21\"], entry = \"asker\", name = \"fan\")\n    ended = spawn(items = [\"22\"], entry = \"quick\", name = \"short\")\n" +
	"    gather(held.runs + ended.runs, name = \"fan\", failure = \"return\")\n"

// looks waits until the run of testItem has recorded a turn of the first_of call of name, so the call is in its wait.
func looks(t *testing.T, engine *Engine, name string) {
	t.Helper()

	waitOn(t, condition(func() bool {
		steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)

		return err == nil && slices.ContainsFunc(steps, func(step dbos.StepInfo) bool {
			return strings.Contains(step.StepName, name) && strings.Contains(step.StepName, lookSuffix)
		})
	}))
}

// staysActive fails when the engine reads its runs as not active in the next second, which is long enough for a turn to mark its run.
func staysActive(t *testing.T, engine *Engine) {
	t.Helper()

	require.Never(t, func() bool {
		active, err := engine.Active()

		return err != nil || !active
	}, time.Second, 10*time.Millisecond)
}

// activeIs waits until the engine reads its runs as active or not, and fails on a read that fails.
func activeIs(t *testing.T, engine *Engine, want bool) {
	t.Helper()

	waitOn(t, condition(func() bool {
		active, err := engine.Active()

		return err == nil && active == want
	}))
}

// shows waits until status reads a run that is is true of.
func shows(t *testing.T, client *Client, is func(RunInfo) bool) {
	t.Helper()

	waitOn(t, condition(func() bool {
		infos, err := client.Status()
		if err != nil {
			return false
		}

		for _, info := range infos {
			if is(info) {
				return true
			}
		}

		return false
	}))
}

func TestActive_AnEngineWithNoRunIsNotActive(t *testing.T) {
	t.Parallel()

	active, err := newHarness(t).engine(t).Active()

	require.NoError(t, err)
	assert.False(t, active)
}

func TestActive_ARunThatWaitsOnTheClockIsActiveAndOneThatWaitsForAPersonIsNot(t *testing.T) {
	t.Parallel()

	asking := func(item string) func(RunInfo) bool {
		return func(info RunInfo) bool { return info.Item == item && info.Question != "" }
	}
	asleep := func(item string) func(RunInfo) bool {
		return func(info RunInfo) bool { return info.Item == item && !info.Deadline.IsZero() }
	}

	for name, row := range map[string]struct {
		flow   string
		shown  func(RunInfo) bool
		active bool
		// waits is the name of the first_of call that the run of testItem must be in before an active run is read.
		waits string
	}{
		"a_sleep":                    {flow: hourNap, shown: asleep(testItem), active: true},
		"a_question":                 {flow: "def main(item):\n    wait(name = \"ask\", question = \"Go?\")\n", shown: asking(testItem)},
		"a_round_whose_child_asks":   {flow: askingWorker, shown: asking("21")},
		"a_round_whose_child_sleeps": {flow: sleepingWorker, shown: asleep("21"), active: true},
		// The parent goes on after spawn, so its own work counts while its child asks.
		"a_round_whose_parent_works_and_whose_child_asks": {flow: workingParent, shown: asleep(testItem), active: true},

		// The parent read the ended run, so only the run that asks is left.
		"a_round_with_an_ended_run_and_a_child_that_asks": {flow: gatherWithAnEndedRun, shown: asking("21")},

		"a_first_of_whose_child_asks":                             {flow: firstOfWorkers, shown: asking("21")},
		"a_first_of_whose_child_sleeps":                           {flow: firstOfSleeper, shown: asleep("21"), active: true, waits: "next"},
		"a_first_of_whose_childs_child_asks":                      {flow: nestedAsk, shown: asking("31")},
		"a_first_of_whose_childs_child_sleeps":                    {flow: nestedSleep, shown: asleep("31"), active: true, waits: "next"},
		"a_first_of_with_a_timeout_whose_child_asks":              {flow: firstOfWithTimeout, shown: asking("21"), active: true, waits: "next"},
		"a_first_of_with_topics_whose_child_asks":                 {flow: firstOfWithTopics, shown: asking("21")},
		"a_first_of_with_no_open_run_left":                        {flow: firstOfWithNoOpenRun, shown: func(RunInfo) bool { return true }, active: true, waits: "next"},
		"a_parent_that_works_after_first_of_and_whose_child_asks": {flow: firstOfThenWork, shown: asleep(testItem), active: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, row.flow)
			engine := h.engine(t)

			runInBackground(engine, testItem)
			shows(t, h.client(t, testVersion), row.shown)

			if row.flow == workingParent || row.flow == firstOfThenWork {
				shows(t, h.client(t, testVersion), asking("21"))
			}

			if row.waits != "" {
				looks(t, engine, row.waits)
				staysActive(t, engine)
			}

			activeIs(t, engine, row.active)
		})
	}
}

func TestActive_AGatherWithATimeoutWhoseChildAsksIsActive(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, gatherWithTimeout)
	engine := h.engine(t)

	runInBackground(engine, testItem)
	shows(t, h.client(t, testVersion), func(info RunInfo) bool { return info.Item == "21" && info.Question != "" })
	waitOn(t, condition(func() bool {
		steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)

		return err == nil && slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return strings.HasSuffix(step.StepName, deadlineSuffix) })
	}))

	staysActive(t, engine)
}

// The next read of gather comes after an hour, so the run that ends stays unread. The run of item 21 ends when its claim is refused, which needs no poll.
func TestActive_AGatherWhoseRunEndedIsActiveBeforeItReadsIt(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct {
		gather string
		// asks says that the run of item 22 asks a question beside the run that ends.
		asks bool
	}{
		"each_run_ended": {gather: "    gather(runs, name = \"fan\", failure = \"return\")\n"},
		"one_ended_beside_one_asker": {
			gather: "    gather(runs.runs + spawn(items = [\"22\"], entry = \"asker\", name = \"other\").runs, name = \"fan\", failure = \"return\")\n",
			asks:   true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, endingWorker+row.gather)
			life := &lateRefusal{fakeLifecycle: h.life, item: "21", gate: make(chan struct{})}
			engine := h.engineWith(t, func(e *Engine) { e.deps.Lifecycle, e.deps.Clock.Poll = life, time.Hour })

			runInBackground(engine, testItem)
			waitOn(t, condition(func() bool { return marked(engine, testRun) }))

			if row.asks {
				shows(t, h.client(t, testVersion), func(info RunInfo) bool { return info.Item == "22" && info.Question != "" })
			}

			close(life.gate)
			statusIs(t, engine, runID("21", 1), dbos.WorkflowStatusError)

			staysActive(t, engine)
		})
	}
}

// A mark that stays would count the resumed run as waiting before its gather reads the runs.
func TestActive_AGatherThatIsCanceledLeavesNoMark(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, askingWorker)
	engine := h.engine(t)

	runInBackground(engine, testItem)
	waitOn(t, condition(func() bool { return marked(engine, testRun) }))
	require.NoError(t, h.client(t, testVersion).Cancel(testItem))

	waitOn(t, condition(func() bool { return !marked(engine, testRun) }))
}

func TestActive_AStartThatWaitsForItsDebounceWindowIsActive(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	startFile(engine, testItem, testProject, writeFlow(t, hourNap), RunDebounce(time.Hour))
	shows(t, client, func(info RunInfo) bool { return info.Item == testItem && info.State == runQueued })

	activeIs(t, engine, true)
	require.NoError(t, client.Cancel(testItem))
}

func TestActive_ARunThatWaitsForTheOwnerToMergeIsNotActive(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.h.sleep = time.Hour
	rig.script("1", rig.view("1", "OPEN", true), rig.view("1", "OPEN", false))
	rig.h.flowIs(t, bodyFlow(rig.body("1", "")))
	engine := rig.engine(t)

	runInBackground(engine, testItem)
	shows(t, rig.h.client(t, testVersion), func(info RunInfo) bool { return info.Merge == mergeOwner })

	activeIs(t, engine, false)
}

func TestActive_ARunOfAnotherBuildIsNotActive(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, hourNap)
	interruptedAfterTheDeadlineIsRecorded(t, h, file)

	h.opts.Version = "another-build"
	active, err := h.engine(t).Active()

	require.NoError(t, err)
	assert.False(t, active, "this engine never runs it")
}

func TestActive_AStoreThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	_, err := engine.Active()

	require.ErrorContains(t, err, "list the open runs")
}

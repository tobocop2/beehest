package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const askingWorker = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    gather(runs, name = \"fan\")\n"

const workingParent = "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    sleep(\"1h\", name = \"own\")\n    gather(runs, name = \"fan\")\n"

const sleepingWorker = "def worker(item):\n    sleep(\"1h\", name = \"nap\")\n\n" +
	"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    gather(runs, name = \"fan\")\n"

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
	}{
		"a_sleep":                    {hourNap, asleep(testItem), true},
		"a_question":                 {"def main(item):\n    wait(name = \"ask\", question = \"Go?\")\n", asking(testItem), false},
		"a_round_whose_child_asks":   {askingWorker, asking("21"), false},
		"a_round_whose_child_sleeps": {sleepingWorker, asleep("21"), true},
		// The parent goes on after spawn, so its own work counts while its child asks.
		"a_round_whose_parent_works_and_whose_child_asks": {workingParent, asleep(testItem), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, row.flow)
			engine := h.engine(t)

			runInBackground(engine, testItem)
			shows(t, h.client(t, testVersion), row.shown)

			if row.flow == workingParent {
				shows(t, h.client(t, testVersion), asking("21"))
			}

			activeIs(t, engine, row.active)
		})
	}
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

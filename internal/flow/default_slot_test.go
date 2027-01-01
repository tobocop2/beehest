package flow

import (
	"errors"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

// errSlotsOff is the refusal of a host whose count for the class is 0.
var errSlotsOff = errors.New("the host refuses this slot class")

func TestDefaultSlot_AHostJobWithNoClassAsksForTheDefaultClass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var asked []string

	h.slots = func(project, cluster, class string) (SlotGrant, error) {
		asked = append(asked, project+"/"+cluster+"/"+class)

		return SlotGrant{Host: "box", Count: 1}, nil
	}

	_, err := walkBody(t, h, "command(name = \"job\", run = [\"x\"], host = \"build\")\n")

	require.NoError(t, err)
	assert.Equal(t, []string{testProject + "//" + model.DefaultClass}, asked)
	require.Len(t, h.commands.requests, 1)
	assert.Equal(t, model.DefaultClass, h.commands.requests[0].SlotClass)
	assert.Equal(t, 1, h.commands.requests[0].SlotCount)
}

func TestDefaultSlot_AHostJobWithNoClassWaitsAtTheCountOfTheDefaultClass(t *testing.T) {
	t.Parallel()

	jobs := newSlotJobs("n1", "n2")
	h := newHarness(t)
	h.commands.before = jobs.hold
	h.slots = func(_, _, _ string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	engine := h.engine(t)

	first := runSlotItem(t, engine, "11", slotFlow("n1", ""))
	require.Equal(t, "n1", receive(t, jobs.started))

	second := runSlotItem(t, engine, "12", slotFlow("n2", ""))
	waitOn(t, condition(func() bool { return enqueuedJobs(t, engine) == 1 }))

	assert.Equal(t, []string{"start n1"}, jobs.order(), "the second job waits for the only slot of the default class")

	jobs.let("n1")
	require.NoError(t, receive(t, first))
	require.Equal(t, "n2", receive(t, jobs.started))
	jobs.let("n2")
	require.NoError(t, receive(t, second))
}

func TestDefaultSlot_ABuildWithNoSlotClassesLeavesAHostJobWithNoClassUnlimited(t *testing.T) {
	t.Parallel()

	for name, call := range map[string]string{
		"one try":             "command(name = \"job\", run = [\"x\"], host = \"build\")\n",
		"a call with retries": "command(name = \"job\", run = [\"x\"], host = \"build\", retries = 1)\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)

			_, err := walkBody(t, h, call)

			require.NoError(t, err)
			require.Len(t, h.commands.requests, 1)
			assert.Empty(t, h.commands.requests[0].SlotClass)
		})
	}
}

func TestDefaultSlot_AHostJobWithRetriesTakesNoClass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(_, _, _ string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	_, err := walkBody(t, h, "command(name = \"job\", run = [\"x\"], host = \"build\", retries = 1)\n")

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 1)
	assert.Empty(t, h.commands.requests[0].SlotClass, "a call with retries runs its tries as steps and takes no slot")
}

func TestDefaultSlot_AHostThatRefusesTheDefaultClassEndsACallWithRetriesBeforeItsProgram(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct {
		failure  string
		wantErr  bool
		wantRuns [][]string
	}{
		"raise":  {failure: "raise", wantErr: true},
		"return": {failure: "return", wantRuns: [][]string{{"log", "-1", "1", errSlotsOff.Error()}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)

			var asked []string

			h.slots = func(_, _, class string) (SlotGrant, error) {
				asked = append(asked, class)

				return SlotGrant{}, errSlotsOff
			}

			_, err := walkBody(t, h, "c = command(name = \"job\", run = [\"x\"], host = \"build\", retries = 2, backoff = \"1ms\", failure = \""+row.failure+"\")\ncommand(run = [\"log\", str(c.rc), str(c.attempts), c.error], name = \"log\")\n")

			if row.wantErr {
				require.ErrorContains(t, err, errSlotsOff.Error())
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, []string{model.DefaultClass}, asked, "a refusal is not tried again")

			var runs [][]string
			for _, request := range h.commands.requests {
				runs = append(runs, request.Run)
			}

			assert.Equal(t, row.wantRuns, runs, "the program of the call never runs on the host")
		})
	}
}

func TestDefaultSlot_ACallWithNoHostTakesNoSlot(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(_, _, _ string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	_, err := walkBody(t, h, "command(name = \"job\", run = [\"x\"])\n")

	require.NoError(t, err)
	assert.Empty(t, h.commands.requests[0].SlotClass)
}

// queuedGate queues a gate of the given severity on the exclusive queue of an engine that never launches, so it stays queued with the place it was given.
func queuedGate(t *testing.T, engine *Engine, in ExclusiveInput, place uint) string {
	t.Helper()

	handle, err := dbos.RunWorkflow(engine.ctx, engine.exclusive, in, dbos.WithQueue(engine.exclusiveQueue), dbos.WithQueuePartitionKey(in.Project), dbos.WithPriority(place))
	require.NoError(t, err)

	return handle.GetWorkflowID()
}

func placeOfRun(t *testing.T, engine *Engine, id string) int {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterWorkflowIDs(id))
	require.NoError(t, err)
	require.Len(t, rows, 1)

	return rows[0].Priority
}

func TestRestartPlace_AQueuedGateTakesItsPlaceFromTheCurrentRulesWhenTheEngineStarts(t *testing.T) {
	t.Parallel()

	jobs := newSlotJobs("blocker")
	h := newHarness(t)
	h.commands.before = jobs.hold
	deps := h.deps()

	first := engineOn(t, h, deps)

	// A program gate holds the only place of the project on the exclusive queue, so the runs behind it stay queued with the place they were given.
	queuedGate(t, first, ExclusiveInput{Kind: kindGate, Project: testProject, Item: "11", Request: CommandRequest{Project: testProject, Item: "11", Run: []string{"blocker"}}}, priorityNormal)
	require.Equal(t, "blocker", receive(t, jobs.started))

	gate := queuedGate(t, first, ExclusiveInput{Kind: kindGate, Project: testProject, Item: "12", Severity: string(model.SeverityP1)}, priorityNormal)
	merge := queuedGate(t, first, ExclusiveInput{Kind: kindMerge, Project: testProject, Item: "13"}, priorityNormal)
	command := queuedGate(t, first, ExclusiveInput{Kind: kindCommand, Project: testProject, Item: "14"}, 0)

	require.NoError(t, first.Shutdown(t.Context()))

	h.forge.state = review.Standing{UnresolvedThreads: 1}

	second := engineOn(t, h, deps)

	assert.Equal(t, int(priorityPersonWaits), placeOfRun(t, second, gate), "a gate whose pull request has a waiting person takes the first place after the restart")
	assert.Equal(t, int(priorityNormal), placeOfRun(t, second, merge), "a merge keeps the normal place")
	assert.Zero(t, placeOfRun(t, second, command), "the host job of a command call has no place to recompute")

	jobs.let("blocker")
}

func TestRestartPlace_AStoreThatCannotBeReadStopsTheStartOfTheEngineBeforeTheQueuesStart(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	closed, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, closed.Shutdown(t.Context()))

	require.ErrorContains(t, closed.launchAndSchedule(), "list the runs that wait in a queue")
}

func TestRestartPlace_AStoreThatCannotBeReadOrWrittenStopsTheLaunchWithAnError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	closed, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, closed.Shutdown(t.Context()))

	require.ErrorContains(t, closed.refreshPlaces(), "list the runs that wait in a queue")

	_, err = writePlaces(config.Database{}, t.TempDir()+"/missing", false, map[string]placeWrite{"run": {place: priorityP0}})
	require.ErrorContains(t, err, "write the place of a queued run")

	idle := idleEngine(t, h)
	idle.dir = t.TempDir() + "/missing"

	require.NoError(t, idle.refreshPlaces(), "no queued run to move needs no write")
}

// retriedAsks runs a call with two retries on the host build whose first two tries fail. It returns the hosts and the classes that the tries asked for.
func retriedAsks(t *testing.T, before string) (hosts, classes []string) {
	t.Helper()

	h := newHarness(t)
	h.slots = func(_, cluster, class string) (SlotGrant, error) {
		hosts, classes = append(hosts, cluster), append(classes, class)

		return SlotGrant{Host: "box", Count: 1}, nil
	}

	runs := 0
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] != "x" {
			return CommandOutput{}, nil
		}

		runs++
		if runs <= 2 {
			return CommandOutput{RC: 1}, nil
		}

		return CommandOutput{}, nil
	}

	_, err := walkBody(t, h, before+"command(name = \"job\", run = [\"x\"], host = \"build\", retries = 2, backoff = \"1ms\")\n")
	require.NoError(t, err)
	require.Equal(t, 3, runs, "the first two tries failed")

	return hosts, classes
}

func TestDefaultSlot_EachTryOfACallWithRetriesAsksForTheDefaultClass(t *testing.T) {
	t.Parallel()

	_, classes := retriedAsks(t, "")
	assert.Equal(t, []string{model.DefaultClass, model.DefaultClass, model.DefaultClass}, classes)
}

func TestDefaultSlot_EachTryOfACallWithRetriesAsksForTheHostOfTheRun(t *testing.T) {
	t.Parallel()

	hosts, _ := retriedAsks(t, "host_up(host = \"box-b\")\n")
	assert.Equal(t, []string{"box-b", "box-b", "box-b"}, hosts)
}

package flow

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

// failsFirstGate gives a fail for the first gates of the test item and holds each later gate as stopGate does.
type failsFirstGate struct {
	stopGate

	fails *atomic.Int32
}

func (g failsFirstGate) Run(ctx context.Context, project, item, host string, job GateJob) (GateResult, error) {
	if item == testItem && g.fails.Add(-1) >= 0 {
		return GateResult{Head: gatedHead, Steps: commandStep(false)}, nil
	}

	return g.stopGate.Run(ctx, project, item, host, job)
}

// openGateRig runs the gates of the test item on the host box, which has one slot. The first fails gates of the item fail at once.
func openGateRig(t *testing.T, fails int32) (*harness, *Engine, stopGate) {
	t.Helper()

	held := newStopGate(testItem, "other")
	count := &atomic.Int32{}
	count.Store(fails)

	h := newHarness(t)
	h.forge.state = review.Standing{Number: testPull, Head: "A"}
	h.facts = func(string) model.Project { return model.Project{BuildHost: "box"} }

	return h, launchHostEngine(t, h, failsFirstGate{stopGate: held, fails: count}), held
}

// assertOpenGate reads the open gate of the test run in each view of the status: the run line, the step list and the JSON of both.
func assertOpenGate(t *testing.T, client *Client, state string) {
	t.Helper()

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	line := view.Steps[len(view.Steps)-1]
	assert.Equal(t, kindGate, builtinOf(line.Name))
	assert.Equal(t, state, line.State)
	assert.Nil(t, line.Passed, "a gate with no result has no verdict")
	assert.False(t, line.OutputUnreadable)
	assert.Equal(t, &GateSeen{State: state}, view.Gate)
	assert.Equal(t, line.Name, view.Now)

	text, err := json.Marshal(line)
	require.NoError(t, err)
	assert.NotContains(t, string(text), `"passed"`)

	infos, err := client.Status()
	require.NoError(t, err)

	for _, info := range infos {
		if info.ID != testRun {
			continue
		}

		assert.Contains(t, info.Notes(), "gate "+state)
		assert.NotContains(t, strings.Join(info.Notes(), "\t"), "gate fail", "the result of an earlier gate is not the current one")

		text, err = json.Marshal(info.Gate)
		require.NoError(t, err)
		assert.JSONEq(t, `{"state":"`+state+`"}`, string(text))

		return
	}

	t.Fatalf("the status does not list the run %s", testRun)
}

func TestStatus_AGateThatRunsShowsAsRunningAndNotAsAResult(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body  string
		fails int32
	}{
		"the first gate":             {"gate(name = \"g\")\n", 0},
		"a gate after a failed gate": {"gate(name = \"g\")\ngate(name = \"h\")\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, engine, held := openGateRig(t, tc.fails)
			done := runInBackground2(engine, writeFlow(t, bodyFlow(tc.body)))
			require.Equal(t, "start "+testItem, receive(t, held.events))

			client := h.client(t, testVersion)
			assertOpenGate(t, client, "running")

			close(held.release[testItem])
			require.NoError(t, receive(t, done).err)

			info, err := client.Steps(testRun)
			require.NoError(t, err)
			assert.Equal(t, &GateSeen{Passed: new(true), Head: gatedHead, Steps: []StepSeen{{Name: "command", Status: "pass"}}}, info.Gate, "the result shows once the gate gave it")
		})
	}
}

func TestStatus_AGateThatWaitsForItsTurnShowsAsQueued(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		project string
		waits   func(engine *Engine, want int) func() bool
	}{
		"behind a gate of another project on the host": {"project-other", waitsOnHost},
		"behind a gate of its project":                 {testProject, waitsInTheQueue},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, engine, held := openGateRig(t, 0)
			other := queueHostGate(engine, tc.project, "other", "A", "box")
			require.Equal(t, "start other", receive(t, held.events))

			done := runInBackground2(engine, writeFlow(t, bodyFlow("gate(name = \"g\")\n")))
			waitOn(t, condition(tc.waits(engine, 1)))

			client := h.client(t, testVersion)
			assertOpenGate(t, client, "queued")

			close(held.release["other"])
			require.NoError(t, receive(t, other).err)
			require.Equal(t, "end other", receive(t, held.events))
			require.Equal(t, "start "+testItem, receive(t, held.events))
			assertOpenGate(t, client, "running")

			close(held.release[testItem])
			require.NoError(t, receive(t, done).err)
		})
	}
}

func TestProgressOf_AQueuedGateAfterAFailedGateIsTheGateOfTheRunOnlyWhileTheRunIsOpen(t *testing.T) {
	t.Parallel()

	failed := StepLine{Name: "gate:g#1", State: stepDone, Passed: new(false), Head: "abc"}
	waiting := StepLine{Name: kindGate, State: string(runQueued)}

	open := progressOf([]StepLine{failed, waiting}, 0, true)
	assert.Equal(t, &GateSeen{State: "queued"}, open.Gate)
	assert.Equal(t, kindGate, open.Now)

	ended := progressOf([]StepLine{failed, {Name: kindGate, State: string(runCancelled)}}, 0, false)
	assert.Equal(t, &GateSeen{Passed: new(false), Head: "abc"}, ended.Gate, "a run that ended in a gate keeps its last result")
}

func TestStepLine_ARecordThatTheEngineWritesInsideAGateHoldsNoResult(t *testing.T) {
	t.Parallel()

	for name, output := range map[string]string{gateTipName: `{"tip":"abc","priority":6}`, "gate:stop": `["run-1"]`} {
		line := callLine([]dbos.StepInfo{{StepName: name, Output: output}}, kindGate)

		assert.Nil(t, line.Passed, name)
		assert.False(t, line.OutputUnreadable, name)
	}
}

func TestClient_AGateWhoseQueueCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.engine(t)

	client, err := OpenClient(t.Context(), h.opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	lines := []StepLine{{Name: kindGate, State: stepRunning, gateRun: "child"}}

	require.ErrorContains(t, client.markQueuedGate(lines), "read the queue of the gate child")
	assert.Equal(t, stepRunning, lines[0].State)
}

package flow

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests of this file prove sentences of the help texts that docPins lists. Each name says the behaviour that its pin relies on.

func TestItemStop_TheRunGoesOnAfterTheCall(t *testing.T) {
	t.Parallel()

	h, _ := readsHarness(t, &readsFake{})
	engine := h.engine(t)

	result, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("item_stop(name = \"a\", step = \"claim_stop:a\", code = 10, reason = \"claimed\")\ncommand(name = \"after\", run = [\"after\"])\n")), modeOff())

	require.NoError(t, err)
	require.NotNil(t, result.Stopped, "the stop is in the result of the run")
	assert.Equal(t, []string{"after"}, h.commands.ran(), "the step after the stop ran")
}

func TestCommand_ACallWithNoHostRunsOnThisMachineAndACallWithAnyHostTextRunsOnABuildHost(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	_, err := walkBody(t, h, "command(name = \"here\", run = [\"x\"])\ncommand(name = \"there\", run = [\"y\"], host = \"any-text\")\n")

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 2)
	assert.Empty(t, h.commands.requests[0].Host, "a call with no host names no build host")
	assert.Equal(t, "any-text", h.commands.requests[1].Host, "a call with a host text asks for a build host")
}

func TestGate_AProgramGateRunsItsProgramWithTheTimeoutOfTheCall(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	_, err := walkBody(t, h, "gate(run = [\"check-all\"], timeout = \"5s\", name = \"g\")\n")

	require.NoError(t, err)

	var limits []time.Duration

	for _, request := range h.commands.requests {
		if slices.Equal(request.Run, []string{"check-all"}) {
			limits = append(limits, request.Timeout)
		}
	}

	assert.Equal(t, []time.Duration{5 * time.Second}, limits)
}

func TestGate_AGateWithNoProgramIgnoresTheTimeoutOfTheCall(t *testing.T) {
	t.Parallel()

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = &fakeGateStatuses{}

	_, err := walkBody(t, h, "g = gate(timeout = \"5s\", name = \"g\")\ncommand(name = \"show\", run = [\"show\", str(g.passed)])\n")

	require.NoError(t, err)
	assert.Equal(t, 1, h.gate.calls, "the gate of the project ran")
	assert.Equal(t, []string{"show True"}, h.commands.ran(), "no program ran for the gate, so no timeout limited one")
}

func TestMerge_AGateValueThatNoGateCallOfTheRunRecordedFailsTheCall(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	rig.foldOf("1")

	_, err := rig.walk(t, `out = merge(members = `+rig.members("1")+`, base = "main", repo = "o/r", gate = struct(step = "made-up"), name = "m")
`)

	require.ErrorContains(t, err, "no gate call of this run recorded it")
	assert.Empty(t, rig.merger.landed())
}

package flow

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests of this file prove sentences of the help texts that docPins lists. Each name says the behavior that its pin relies on.

func TestItemStop_TheRunGoesOnAfterTheCall(t *testing.T) {
	t.Parallel()

	h, _ := readsHarness(t, &readsFake{})
	engine := h.engine(t)

	result, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("item_stop(name = \"a\", step = \"claim_stop:a\", code = 10, reason = \"claimed\")\ncommand(name = \"after\", run = [\"after\"])\n")), modeOff())

	require.NoError(t, err)
	require.NotNil(t, result.Stopped, "the stop is in the result of the run")
	assert.Equal(t, []string{"after"}, h.commands.ran(), "the step after the stop ran")
}

func TestCommand_ACallWithNoHostRunsOnThisMachineAndACallWithHostBuildRunsOnTheBuildHost(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	_, err := walkBody(t, h, "command(name = \"here\", run = [\"x\"])\ncommand(name = \"there\", run = [\"y\"], host = \"build\")\n")

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 2)
	assert.Empty(t, h.commands.requests[0].Host, "a call with no host names no build host")
	assert.Equal(t, "build", h.commands.requests[1].Host, "a call with host = \"build\" asks for a build host")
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

func TestGate_AGateWithNoProgramRefusesATimeout(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	_, err := walkBody(t, h, "gate(timeout = \"5s\", name = \"g\")\n")

	require.ErrorContains(t, err, "gate: timeout limits the program in run, and the call gives no run")
	assert.Zero(t, h.gate.calls, "no gate ran")
}

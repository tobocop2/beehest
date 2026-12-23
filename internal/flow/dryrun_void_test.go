package flow

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dryLocalFile is the workflow of the local example as it is.
var dryLocalFile = filepath.Join("..", "..", "examples", "local", "workflow.star")

// dryLocalNoStartGate is a copy of the local example with no start gate, so the first void gate is the gate of the loop.
func dryLocalNoStartGate(t *testing.T) string {
	t.Helper()

	file := localExampleFile(t, false)
	folder, err := os.OpenRoot(filepath.Dir(file))
	require.NoError(t, err)

	defer func() { require.NoError(t, folder.Close()) }()

	text, err := folder.ReadFile(filepath.Base(file))
	require.NoError(t, err)

	cut := strings.Replace(string(text), "        start_gate(item)\n", "        pass\n", 1)
	require.NotEqual(t, string(text), cut)
	require.NoError(t, folder.WriteFile(filepath.Base(file), []byte(cut), 0o600))

	return file
}

func TestDryRun_ALocalExampleGateWithNoVerdictRunsAgainAndStartsNoFixAgent(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryLocalNoStartGate(t), "12", nil, &out, WithVoidGates(1)), out.String())

	text := out.String()
	assert.Equal(t, 2, strings.Count(text, " gate:check#"), "the void gate ran again: %s", text)
	assert.NotContains(t, text, "agent:fix", "a gate with no verdict starts no fix agent")
	assert.Contains(t, text, "agent:review", "the gate that ran again passed and went to the review")
}

func TestDryRun_ALocalExampleItemStopsWithAReasonAfterTheThirdGateWithNoVerdict(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryLocalNoStartGate(t), "12", nil, &out, WithVoidGates(3))

	require.ErrorContains(t, err, "the gate gave no verdict 3 times in a row")
	assert.Equal(t, 3, strings.Count(out.String(), " gate:check#"), "the gate ran three times and no more: %s", out.String())
	assert.NotContains(t, out.String(), "agent:fix")
	assert.NotContains(t, out.String(), "agent:review", "the code was never judged, so nothing reviews it")
}

func TestDryRun_ALocalExampleApprovedHeadIsPushedByTheEngineAndNoCommandStepPushes(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	fixture := `{"gate:start": {"passed": true}, "gate:check": {"passed": true},"agent:plan": {}, "agent:implement": {}, "agent:review": {"outputs": {"verdict": "approve"}}}`
	require.NoError(t, DryRun(t.Context(), flowModules(), dryLocalFile, "12", nil, &out, WithFixture(fixtureOf(t, fixture))), out.String())

	text := out.String()
	assert.Equal(t, 1, strings.Count(text, " push:push#"), "the engine pushes the approved head once: %s", text)
	assert.Equal(t, 1, strings.Count(text, " command:"), "one command step runs: %s", text)
	assert.Contains(t, text, " command:changed#", "it counts the commits of the item, and no command step of the example pushes")
}

func TestDryRun_ALocalExampleRedGateWithEveryStepKnownStillGoesToTheFixAgent(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryLocalFile, "12", nil, &out, WithFixture(fixtureOf(t, `{"gate:start": {"passed": true}, "gate:check": [{"passed": false}, {"passed": true}], "agent:plan": {}, "agent:implement": {}, "agent:fix": {}, "wait:unmoved-0-0-answer": {"answer": "check the commit again"}, "agent:review": {}}`))), out.String())

	assert.Contains(t, out.String(), "agent:fix", "a red gate is judged, so the fix agent runs")
	assert.Equal(t, 2, strings.Count(out.String(), " gate:check#"), "the gate ran once more after the fix: %s", out.String())
}

func TestDryRun_ALocalExampleGateWithAFailedStepAndAnUnknownStepStillGoesToTheFixAgent(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	rig.h.gate.results = []GateResult{
		{Passed: true},
		{Passed: false, Steps: []GateStep{{Name: "command", Status: "fail"}, {Name: "tests", Status: "unknown"}}},
		{Passed: true},
	}

	_, err := rig.h.engine(t).RunFile(testItem, testProject, localExampleFile(t, false), modeOff())
	require.Error(t, err, "the fake review agent writes no verdict, so the run ends after the fix")

	names, err := rig.h.client(t, testVersion).stepNames(testRun)
	require.NoError(t, err)

	assert.Equal(t, 1, stepCount(names, "agent:fix#3/start"), "a gate with a failed step is red, so the fix agent ran once: %v", names)
	assert.Equal(t, 1, stepCount(names, "gate:check#2"), "the red gate did not run again before the fix: %v", names)
}

func TestDryRun_AVoidGateOptionMakesOnlyTheFirstGatesVoid(t *testing.T) {
	t.Parallel()

	const text = "def main(item):\n    a = gate(name = \"check\")\n    b = gate(name = \"check\")\n    fail(\"%s %s\" % (a.steps[0][\"status\"], b.steps[0][\"status\"]))\n"

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryFile(t, text), "12", nil, &out, WithVoidGates(1))

	require.ErrorContains(t, err, "unknown pass")
}

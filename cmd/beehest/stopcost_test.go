package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
)

// stoppedCost runs a stand-in claude of the version, with the lines of before after its init line, until the total limit stops it. It writes 0.2232 dollars on SIGINT.
func stoppedCost(t *testing.T, version, before string) agent.Result {
	t.Helper()
	exectest.TakeInterrupt()

	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		`trap 'echo '\''{"type":"result","subtype":"error_during_execution","is_error":true,"total_cost_usd":0.2232}'\''; exit 0' INT` + "\n" +
		`echo '{"type":"system","subtype":"init","claude_code_version":"` + version + `","session_id":"s"}'` + "\n" +
		before +
		"while :; do sleep 0.1; done\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), script))

	a := agents{run: agent.Runner{}.Run}
	adapter := claude.New(nil)
	tap := a.tapOf(adapter, flow.AgentRequest{}, "", "")

	return a.runCosted(t.Context(), tap, agent.Spec{
		Adapter: adapter, Prompt: "p", Dir: t.TempDir(), ConfigFolder: t.TempDir(), Log: tap, Timeout: 2 * time.Second,
		Env: map[string]string{"PATH": bin + ":/usr/bin:/bin"},
	}, "m")
}

func TestAgents_ATimedOutStepCostsWhatTheCLIReportsAsAnEstimate(t *testing.T) {
	t.Parallel()

	result := stoppedCost(t, "2.1.358", "")

	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome, result.Note)
	assert.InDelta(t, 0.2232, result.Cost, 1e-12)
	assert.True(t, result.Estimated)
	assert.False(t, result.Partial)
	assert.InDelta(t, 0.2232, result.ReportedAfterStop, 1e-12, "the dollars are a report of the CLI, although the caps count them as an estimate")
}

func TestAgents_ALowerCostAfterTheStopDoesNotReplaceAHigherOne(t *testing.T) {
	t.Parallel()

	result := stoppedCost(t, "2.1.358", `echo '{"type":"result","subtype":"success","total_cost_usd":1}'`+"\n")

	assert.InDelta(t, 1.0, result.Cost, 1e-12)
}

func TestAgents_ACostFromBeforeTheStopOfAnOlderCLIIsPartial(t *testing.T) {
	t.Parallel()

	result := stoppedCost(t, "2.1.285", `echo '{"type":"result","subtype":"success","total_cost_usd":0.1131}'`+"\n")

	assert.InDelta(t, 0.1131, result.Cost, 1e-12)
	assert.False(t, result.Estimated)
	assert.True(t, result.Partial)
}

func TestAgents_AStoppedRunWithNoCostAndNoTranscriptIsPartial(t *testing.T) {
	t.Parallel()

	result := stoppedCost(t, "2.1.285", "")

	assert.Zero(t, result.Cost)
	assert.True(t, result.Partial)
}

func TestStopMarks(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		closing  agent.Closing
		reported bool
		spend    agent.Spend
		want     agent.Spend
	}{
		"a_run_that_was_not_stopped_keeps_its_cost":   {closing: agent.NotStopped, reported: true, spend: agent.Spend{Cost: 1}, want: agent.Spend{Cost: 1}},
		"a_cost_after_the_stop_is_an_estimate":        {closing: agent.ClosedWithCost, reported: true, spend: agent.Spend{Cost: 1}, want: agent.Spend{Cost: 1, Estimated: true}},
		"no_new_dollars_after_the_stop_are_no_report": {closing: agent.ClosedWithCost, reported: true},
		"an_estimate_from_tokens_is_not_partial":      {closing: agent.ClosedWithoutCost, spend: agent.Spend{Cost: 1, Estimated: true}, want: agent.Spend{Cost: 1, Estimated: true}},
		"a_cost_of_the_cli_from_before_is_partial":    {closing: agent.ClosedWithoutCost, reported: true, spend: agent.Spend{Cost: 1}, want: agent.Spend{Cost: 1, Partial: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, stopMarks(c.spend, c.closing, c.reported))
		})
	}
}

package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
)

// costing is a finished run that cost the given dollars.
func costing(dollars float64) agent.Result {
	done := exited
	done.Cost = dollars

	return done
}

var costFlow = bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")
command(run = ["show", str(a.cost_usd)])
`)

func TestAgentStep_TheCostOfTheRunIsTheOutputCostUSD(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1.25))

	_, err := rig.run(t, costFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show 1.25"}, rig.h.commands.ran())
}

var tokensFlow = bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")
command(run = ["show", str(a.input_tokens), str(a.cached_input_tokens), str(a.output_tokens), str(a.reasoning_tokens)])
`)

func TestAgentStep_TheTokenCountsOfTheRunAreOutputsNextToTheCost(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	done := costing(1.25)
	done.Tokens, done.Counted = agent.Tokens{Input: 1000, CachedInput: 400, Output: 200, Reasoning: 50}, true
	rig.reply("", done)

	_, err := rig.run(t, tokensFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show 1000 400 200 50"}, rig.h.commands.ran())
}

func TestAgentStep_ARunWhoseCLIReportedNoTokensHasNoCountsNotZeroCounts(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)

	_, err := rig.run(t, tokensFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show None None None None"}, rig.h.commands.ran())
}

func TestAgentStep_ARunWhoseCLIReportedZeroTokensHasCountsOfZero(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	done := exited
	done.Counted = true
	rig.reply("", done)

	_, err := rig.run(t, tokensFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show 0 0 0 0"}, rig.h.commands.ran())
}

func TestAgentStep_ARecordedStepReadsBackItsTokenCountsAsANumberOrAsZero(t *testing.T) {
	t.Parallel()

	read, counted := tokensOf(map[string]any{
		inputCountField: float64(7), cachedCountField: json.Number("3"), outputCountField: "many", reasoningCountField: int64(2),
	})

	assert.Equal(t, agent.Tokens{Input: 7, CachedInput: 3, Reasoning: 2}, read, "a count that is text reads as 0")
	assert.True(t, counted)
}

func TestAgentStep_ARecordWithNoCountsOrNullCountsReadsAsNotCounted(t *testing.T) {
	t.Parallel()

	for name, outputs := range map[string]map[string]any{
		"a record made before the counts": {costField: 1.5},
		"null counts":                     {inputCountField: nil, cachedCountField: nil, outputCountField: nil, reasoningCountField: nil},
		"counts of a run with none":       spendOutputs(agent.Spend{Cost: 1}),
	} {
		read, counted := tokensOf(outputs)

		assert.False(t, counted, name)
		assert.Equal(t, agent.Tokens{}, read, name)
	}
}

func TestAgentStep_ACountOfARecordIsClampedLikeACost(t *testing.T) {
	t.Parallel()

	read, counted := tokensOf(map[string]any{
		inputCountField: float64(-5), cachedCountField: int64(-2), outputCountField: json.Number("1e30"), reasoningCountField: float64(4),
	})

	assert.Equal(t, agent.Tokens{Output: maxRecordedCount, Reasoning: 4}, read, "a negative count reads as 0 and a count above the limit reads as the limit")
	assert.True(t, counted)
}

func TestAgentStep_ARecordedSpendKeepsItsTokenCountsAndWhetherItHasAny(t *testing.T) {
	t.Parallel()

	counted := agent.Spend{Cost: 2, Counted: true, Tokens: agent.Tokens{Input: 10, CachedInput: 4, Output: 5, Reasoning: 1}}
	zero := agent.Spend{Counted: true}
	none := agent.Spend{Cost: 2}

	assert.Equal(t, counted, spendOf(spendOutputs(counted)))
	assert.Equal(t, zero, spendOf(spendOutputs(zero)), "a reported zero stays counted")
	assert.Equal(t, none, spendOf(spendOutputs(none)), "no report stays not counted")
}

func TestAgentStep_ARunWithNoReportedCostHasTheCostZero(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)

	_, err := rig.run(t, costFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show 0"}, rig.h.commands.ran())
}

func TestAgentStep_TheCapOfTheStepGoesToTheAgentRequest(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		extra string
		want  float64
	}{
		{`max_budget_usd = 2.5, `, 2.5},
		{`max_budget_usd = 3, `, 3},
		{``, 0},
	} {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow(tc.extra), "x")

		require.NoError(t, err, tc.extra)
		require.Len(t, rig.h.agents.seen(), 1)
		assert.InDelta(t, tc.want, rig.h.agents.seen()[0].MaxBudget, 0, tc.extra)
	}
}

func TestAgentStep_TheRunAndTheCallOfTheStepGoToTheAgentRequest(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)

	_, err := rig.run(t, agentFlow(""), "x")

	require.NoError(t, err)
	require.Len(t, rig.h.agents.seen(), 1)
	assert.Equal(t, "item-"+testItem+"-r1", rig.h.agents.seen()[0].Run)
	assert.Equal(t, "agent:a#1", rig.h.agents.seen()[0].Call)
}

func TestAgentStep_ABadStepCapFailsTheStepAndNamesTheKeyword(t *testing.T) {
	t.Parallel()

	for _, extra := range []string{`max_budget_usd = -1, `, `max_budget_usd = "5", `, `max_budget_usd = float("nan"), `, `max_budget_usd = float("inf"), `} {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow(extra), "x")

		require.Error(t, err, extra)
		assert.Contains(t, err.Error(), "max_budget_usd", extra)
		assert.Empty(t, rig.h.agents.seen(), extra)
	}
}

var threeFlow = bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")
b = agent(model = "m", prompt = "prompts/a.md", name = "b")
c = agent(model = "m", prompt = "prompts/a.md", name = "c")
command(run = ["done"])
`)

func TestAgentStep_AStepThatWouldStartPastTheRunCapWaitsBeforeItStartsAndNamesTheCapAndTheSpentSum(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxRunBudget = 5
	rig.reply("", costing(3))

	stop := holdOnCap(t, rig, capFile(t, threeFlow))

	assert.Contains(t, stop.Note, "the agent step agent:c#3 waits", "the phase names the call that it holds")
	assert.Contains(t, stop.Note, "the cap for one item run is $5")
	assert.Contains(t, stop.Note, "the agent steps of the item run spent $6")
	assert.Contains(t, stop.Note, "the last step can pass it by its own cost")
	assert.Len(t, rig.h.agents.seen(), 2, "the third agent never started")
	assert.Empty(t, rig.h.commands.ran())
}

func TestAgentStep_AStepStartsWhileTheSumIsUnderTheCapAndWaitsWhenTheSumEqualsTheCap(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxRunBudget = 5
	rig.reply("", costing(2.5))

	stop := holdOnCap(t, rig, capFile(t, threeFlow))

	assert.InDelta(t, 5.0, stop.Spent, 0)
	assert.Len(t, rig.h.agents.seen(), 2, "the second step started at $2.5 of $5, the third waited at $5 of $5")
	assert.Empty(t, rig.h.commands.ran())
}

func TestAgentStep_TheCostOfAFailedRunIsRecordedForTheRunCap(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxRunBudget = 5
	failed := costing(6)
	failed.ExitCode = 3
	failed.Note = "bad exit"
	rig.reply("", failed)

	file := writeFlow(t, threeFlow)
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(file), "prompts"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "a.md"), []byte("x\n"), 0o600))

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, file, modeOff())

	require.ErrorContains(t, err, "ended as exited (exit 3)", "a failed run still fails the step with its own error")

	kept, _, err := dbos.ReadStream[failedRun](engine.ctx, runID(testItem, 1), failedRunsStream, dbos.WithReadStreamSnapshot())
	require.NoError(t, err)
	assert.Equal(t, []failedRun{{Call: "agent:a#1", Spend: agent.Spend{Cost: 6}, Executions: []string{spendRows(t, engine)[0].Call}}}, kept, "the run cap counts the 6 dollars that the failed run spent")
}

func TestAgentStep_ARunWithNoRunCapStartsEveryStep(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(100))

	_, err := rig.run(t, threeFlow, "x")

	require.NoError(t, err)
	assert.Len(t, rig.h.agents.seen(), 3)
}

func TestAgentStep_AReplayCountsTheRecordedCostsNotTheCostOfANewRun(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxRunBudget = 5
	rig.reply("", costing(3))

	file := writeFlow(t, bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")
ask = wait("go?", name = "ask")
b = agent(model = "m", prompt = "prompts/a.md", name = "b")
c = agent(model = "m", prompt = "prompts/a.md", name = "c")
command(run = ["done"])
`))
	prompt := filepath.Join(filepath.Dir(file), "prompts", "a.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(prompt), 0o750))
	require.NoError(t, os.WriteFile(prompt, []byte("x\n"), 0o600))

	interrupted(t, rig.h, file)
	require.Len(t, rig.h.agents.seen(), 1)

	// A new run of step a would cost 10 and refuse step b. The replay reads the 3 that the first run recorded, so b starts.
	rig.reply("", costing(10))

	next := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	done := runInBackground2(next, file)

	waitOn(t, waiting[struct{}]{what: "the open run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "yes"}) == nil, nil
	}})
	waitOn(t, waiting[struct{}]{what: "the run to stop", run: runOfClient(t, client), read: func() (struct{}, bool, error) { return struct{}{}, stoppedRun(t, client, testRun) != nil, nil }})

	assert.Contains(t, stoppedRun(t, client, testRun).Note, "the agent steps of the item run spent $13", "3 from the record of a, then 10 from b")
	assert.Len(t, rig.h.agents.seen(), 2, "a ran once, b ran once, c never started")

	require.NoError(t, next.Shutdown(t.Context()))
	receive(t, done)
}

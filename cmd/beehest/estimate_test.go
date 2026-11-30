package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// usageAdapter reads a line "tokens=<in>,<out>" as the usage of a turn, and "cost=<dollars>" as the cost of the run.
type usageAdapter struct{ agent.Adapter }

func (usageAdapter) Line(string) (string, string) { return "", "" }

func (usageAdapter) Calls(line string) agent.Seen {
	if rest, ok := strings.CutPrefix(line, "tokens="); ok {
		in, out, _ := strings.Cut(rest, ",")

		return agent.Seen{Usage: agent.Tokens{Input: tokenCount(in), Output: tokenCount(out)}}
	}

	if rest, ok := strings.CutPrefix(line, "total="); ok {
		in, out, _ := strings.Cut(rest, ",")

		return agent.Seen{Total: agent.Tokens{Input: tokenCount(in), CachedInput: 3, CacheWrite: 2, Output: tokenCount(out)}}
	}

	if rest, ok := strings.CutPrefix(line, "cost="); ok {
		return agent.Seen{Cost: float64(tokenCount(rest))}
	}

	if rest, ok := strings.CutPrefix(line, "spent="); ok {
		return agent.Seen{Spent: float64(tokenCount(rest))}
	}

	return agent.Seen{}
}

func tokenCount(text string) int64 {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}

	return n
}

func tapWithPrices(t *testing.T) *sessionTap {
	t.Helper()

	prices, err := agent.ParsePrices([]byte(`{"models":{"m":{"input":1,"output":10}}}`))
	require.NoError(t, err)

	return newSessionTap(usageAdapter{}, prices, nil)
}

func TestSessionTap_EstimatesTheCostFromTheSumOfTheTokensWhenTheCLIReportsNoCost(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("tokens=1000000,0\ntokens=0,100000\n"))
	require.NoError(t, err)

	spend := tap.spent("m", 0)

	assert.InDelta(t, 2.0, spend.Cost, 1e-9)
	assert.Equal(t, agent.Spend{Cost: spend.Cost, Estimated: true, InputTokens: 1000000, OutputTokens: 100000}, spend)
}

func TestSessionTap_ACostThatTheCLIReportsIsNeverAnEstimate(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("tokens=1000000,0\ncost=3\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Spend{Cost: 3, InputTokens: 1000000}, tap.spent("m", 0))
}

func TestSessionTap_TakesTheDollarsOfTheLinesFromTheRunnerAndNeverEstimatesThem(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("tokens=1000000,0\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Spend{Cost: 5, InputTokens: 1000000}, tap.spent("m", 5))
}

func TestSessionTap_DoesNotReadTheDollarsOfALineItself(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("spent=2\nspent=3\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Spend{}, tap.spent("m", 0), "the runner owns Seen.Spent, so the tap sums nothing")
}

func TestSessionTap_ACostOnTheResultLineWinsOverTheDollarsOfTheLines(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("cost=7\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Spend{Cost: 7}, tap.spent("m", 2))
}

func TestSessionTap_AModelWithNoPriceHasAnUnknownCostNotAZeroCost(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("tokens=1000000,0\n"))
	require.NoError(t, err)

	for _, name := range []string{"unknown", ""} {
		assert.Equal(t, agent.Spend{Unknown: true, InputTokens: 1000000}, tap.spent(name, 0), name)
	}
}

func TestSessionTap_ARunWithNoTokensAndNoReportedCostCostsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Spend{}, tapWithPrices(t).spent("m", 0))
}

// flaglessAdapter is an adapter whose CLI has no option to cap the dollars of a run.
type flaglessAdapter struct{ lineAdapter }

func (flaglessAdapter) Profile() agent.Profile { return agent.Profile{} }

func TestAgents_ACostCapOnACLIThatDoesNotCapDollarsIsRefusedWhenTheModelHasNoPrice(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(*agentFixture, *flow.AgentRequest){
		"the_cap_of_the_run":    func(f *agentFixture, _ *flow.AgentRequest) { f.agents.maxRunBudget = 20 },
		"the_cap_of_the_tree":   func(f *agentFixture, _ *flow.AgentRequest) { f.agents.maxTreeBudget = 20 },
		"the_cap_of_the_week":   func(f *agentFixture, _ *flow.AgentRequest) { f.agents.maxWeekBudget = 20 },
		"the_global_step_cap":   func(f *agentFixture, _ *flow.AgentRequest) { f.agents.maxBudget = 5 },
		"the_cap_of_the_step":   func(_ *agentFixture, r *flow.AgentRequest) { r.MaxBudget = 2 },
		"the_cap_and_the_model": func(f *agentFixture, r *flow.AgentRequest) { f.agents.maxRunBudget, r.Model = 20, "" },
	} {
		f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
		f.agents.adapter = func(model.Agent) agent.Adapter { return flaglessAdapter{} }
		req := request()
		set(f, &req)

		got, err := f.agents.Run(t.Context(), req)

		require.NoError(t, err, name)
		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, name)
		assert.Contains(t, got.Note, "has no price", name)
		assert.Contains(t, got.Note, "agents.max_run_budget_usd", name)
		assert.Empty(t, f.spec.Dir, "%s: the run did not start", name)
	}
}

// streamingAdapter is an adapter whose CLI has no cost flag and reports the dollars of each step as it runs.
type streamingAdapter struct{ lineAdapter }

func (streamingAdapter) Profile() agent.Profile { return agent.Profile{StreamsCost: true} }

func TestAgents_ACostCapOnACLIThatStreamsItsCostStartsWhateverTheModel(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
	f.agents.adapter = func(model.Agent) agent.Adapter { return streamingAdapter{} }
	f.agents.maxRunBudget = 20

	_, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, "/work/tree", f.spec.Dir, "the run started")
}

func TestAgents_TheCostOfARunIsTheDollarsThatTheRunnerSummed(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited, Streamed: 4})
	f.agents.adapter = func(model.Agent) agent.Adapter { return streamingAdapter{} }

	got, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.Spend{Cost: 4}, got.Spend)
}

func TestAgents_ACostCapOnACLIThatDoesNotCapDollarsStartsWhenTheModelHasAPrice(t *testing.T) {
	t.Parallel()

	prices, err := agent.ParsePrices([]byte(`{"models":{"opus":{"input":1,"output":10}}}`))
	require.NoError(t, err)

	f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
	f.agents.adapter = func(model.Agent) agent.Adapter { return flaglessAdapter{} }
	f.agents.maxRunBudget, f.agents.prices = 20, prices

	_, err = f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, "/work/tree", f.spec.Dir, "the run started")
}

func TestAgents_ARunWithNoCostCapStartsWhateverTheModel(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
	f.agents.adapter = func(model.Agent) agent.Adapter { return flaglessAdapter{} }

	_, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, "/work/tree", f.spec.Dir)
}

func TestSessionTap_TheTokensOfTheRunTotalAreRecordedAndNeverMakeTheCostAnEstimateOrUnknown(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, lines string
		want        agent.Spend
	}{
		{"a reported cost of 0", "total=100,7\ncost=0\n", agent.Spend{}},
		{"no cost field", "total=100,7\n", agent.Spend{}},
		{"a reported cost", "total=100,7\ncost=3\n", agent.Spend{Cost: 3}},
	} {
		tap := tapWithPrices(t)

		_, err := tap.Write([]byte(tc.lines))
		require.NoError(t, err)

		tc.want.InputTokens, tc.want.OutputTokens, tc.want.CacheReadTokens, tc.want.CacheWriteTokens = 95, 7, 3, 2

		assert.Equal(t, tc.want, tap.spent("m", 0), tc.name)
		assert.Equal(t, tc.want, tap.spent("unpriced", 0), tc.name+", model with no price")
	}
}

func TestSessionTap_TheLastRunTotalWinsAndTheTokensOfTheStepsStillAddUp(t *testing.T) {
	t.Parallel()

	tap := tapWithPrices(t)

	_, err := tap.Write([]byte("total=10,1\ntotal=100,7\n"))
	require.NoError(t, err)

	assert.Equal(t, int64(95), tap.spent("m", 0).InputTokens, "a later total replaces the earlier one, as a result line does")

	steps := tapWithPrices(t)

	_, err = steps.Write([]byte("tokens=10,1\ntokens=20,2\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Spend{Cost: steps.spent("m", 0).Cost, Estimated: true, InputTokens: 30, OutputTokens: 3}, steps.spent("m", 0))
}

func TestSessionTap_AClaudeResultWithTokensAndNoCostStaysACostOfZeroWithNoMark(t *testing.T) {
	t.Parallel()

	prices, err := agent.ParsePrices([]byte(`{"models":{"m":{"input":1,"output":10}}}`))
	require.NoError(t, err)

	for name, line := range map[string]string{
		"no cost field": `{"type":"result","subtype":"success","usage":{"input_tokens":1000000,"output_tokens":100000}}`,
		"a cost of 0":   `{"type":"result","subtype":"success","total_cost_usd":0,"usage":{"input_tokens":1000000,"output_tokens":100000}}`,
	} {
		for _, modelName := range []string{"m", "unpriced"} {
			tap := newSessionTap(claude.New(nil), prices, nil)

			_, err := tap.Write([]byte(line + "\n"))
			require.NoError(t, err)

			assert.Equal(t, agent.Spend{InputTokens: 1000000, OutputTokens: 100000}, tap.spent(modelName, 0), name+", model "+modelName+": the tokens never make the cost an estimate or unknown")
		}
	}
}

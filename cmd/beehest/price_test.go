package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

func TestNewAgents_ADeclaredPriceGivesTheEstimateAndLetsACappedRunStart(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Prices: map[string]model.Price{
		"vendor/free": {},
		"vendor/paid": {Input: 3, Output: 15},
	}}
	a := newAgents(cfg, flow.Options{}, outerSystem, treeAt(t.TempDir()), newAdapters(nil, nil, nil), nil)
	a.maxWeekBudget = 20
	used := agent.Tokens{Input: 1_000_000, Output: 1_000_000}

	for name, want := range map[string]float64{"vendor/free": 0, "vendor/paid": 18} {
		dollars, estimated := a.prices.Estimate(name, used)

		assert.True(t, estimated, name)
		assert.InDelta(t, want, dollars, 1e-9, name)
		assert.Empty(t, a.unpricedCapNote(flaglessAdapter{}, flow.AgentRequest{Model: name}), name)
	}

	note := a.unpricedCapNote(flaglessAdapter{}, flow.AgentRequest{Model: "vendor/other"})

	assert.Contains(t, note, "Declare the price of the model with price() in runners.star")

	note = a.unpricedCapNote(flaglessAdapter{}, flow.AgentRequest{Model: "vendor/other", MaxBudget: 1})

	assert.Contains(t, note, "The step did not start. Set agents.max_budget_usd to 0. If the agent() call sets max_budget_usd, also remove it, run beehest cancel <item> and start a new beehest run. The finished steps of this run are lost, because resume keeps the cap that the step started with.")
	assert.NotContains(t, note, "price()", "a price does not help a CLI that cannot cap the cost of one run")

	for name, capping := range map[string]agent.Adapter{"a CLI that streams its cost": streamingAdapter{}, "a CLI with a cost flag": cappingAdapter{}} {
		assert.Empty(t, a.unpricedCapNote(capping, flow.AgentRequest{Model: "vendor/other", MaxBudget: 1}), name)
	}
}

package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// partialRun is a run that ended well with a partial cost of dollars.
func partialRun(dollars float64) agent.Result {
	done := exited
	done.Cost, done.Partial = dollars, true

	return done
}

var shownCostFlow = bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")
command(run = ["show", "%s %s %s" % (str(float(a.cost_usd)), a.cost_estimated, a.cost_unknown)])
`)

func TestPartialCost_WithNoStepCapAPartialCountOfNothingIsUnknownAndHoldsEachCap(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(*Options){
		"run":  func(o *Options) { o.MaxRunBudget = 100 },
		"tree": func(o *Options) { o.MaxTreeBudget = 100 },
		"week": func(o *Options) { o.MaxWeekBudget = 100 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			set(&rig.h.opts)
			rig.reply("", partialRun(0))

			_, err := rig.run(t, modelsFlow("m", "m"), "x")

			require.ErrorContains(t, err, "the cost is unknown")
			require.ErrorContains(t, err, "its model has no price, or the step ended before it reported its whole cost")
			assert.Len(t, rig.h.agents.seen(), 1)
		})
	}
}

func TestPartialCost_WithAStepCapAPartialCountCountsTheCap(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxBudget, rig.h.opts.MaxRunBudget = 3, 100
	rig.reply("", partialRun(0))

	_, err := rig.run(t, shownCostFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show 3.0 True False"}, rig.h.commands.ran())
}

func TestPartialCost_WithNoStepCapAPartOfTheCostIsAnEstimate(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxRunBudget = 100
	rig.reply("", partialRun(1))

	_, err := rig.run(t, shownCostFlow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"show 1.0 True False"}, rig.h.commands.ran())
}

func TestPartialCost_GatherMarksAChildWithAnUnknownCost(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, costLine+`
def worker(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")

def main(item):
    r = gather(spawn(items = ["22"], entry = "worker", name = "fan"), name = "fan", failure = "return").results[0]
    command(name = "after", run = ["after", line(r)])
`)
	inTurn(h, partialRun(0))
	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.NoError(t, err)
	assert.Equal(t, []string{"after 0.0 estimated=False unknown=True"}, h.commands.ranBy(testItem))
}

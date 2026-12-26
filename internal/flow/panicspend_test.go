package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestSpend_AnAgentStepThatPanicsCountsAtItsBoundInTheTreeAndTheWeek(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		rig := newAgentRig(t)
		rig.h.opts.Database = database
		rig.h.agents.result = func(AgentRequest) agent.Result {
			panic("the agent run panics") //nolint:forbidigo // stands for a panic of the code of the step
		}
		engine := rig.h.engine(t)
		engine.maxBudget = 5

		_, err := engine.RunFile(testItem, testProject, flowFile(t, costFlow, "x"), RunSandbox(rig.sandbox))
		require.ErrorContains(t, err, "the agent run panics")

		want := ledger.Sum{Dollars: 5, Estimated: true}

		tree, err := engine.ledger.TreeSpend(t.Context(), runID(testItem, 1))
		require.NoError(t, err)
		assert.Equal(t, want, tree)

		week, err := engine.ledger.SpendSince(t.Context(), time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, want, week)
	})
}

func TestUnknownCost_AfterAPanicOfAStepWithNoCapTheMessageDoesNotSayThatTheEngineStopped(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxWeekBudget = 50
	rig.h.agents.result = func(AgentRequest) agent.Result {
		panic("the agent run panics") //nolint:forbidigo // stands for a panic of the code of the step
	}
	engine := rig.h.engine(t)
	path := flowFile(t, costFlow, "x")

	_, err := engine.RunFile(testItem, testProject, path, RunSandbox(rig.sandbox))
	require.ErrorContains(t, err, "the agent run panics")

	_, err = engine.RunFile(testItem+1, testProject, path, RunSandbox(rig.sandbox))

	require.ErrorContains(t, err, "That step ended before it reported its cost, and the step had no cost cap")
	assert.NotContains(t, err.Error(), "beehest stopped")
}

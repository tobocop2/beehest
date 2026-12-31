package flow

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// lostTwice stops the engine twice while the agent of one step runs with the session "s1", under caps of 5 dollars for one agent run and max for the item run,
// and then runs the step to its end at 1.50 dollars. The agents price each lost start with count.
func lostTwice(t *testing.T, limit float64, count func(string, time.Time) (float64, bool)) (*harness, *Engine) {
	t.Helper()

	harness := newHarness(t)
	harness.opts.MaxBudget, harness.opts.MaxRunBudget = 5, limit
	harness.flowIs(t, `def main(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")
`)
	harness.agents.named, harness.agents.countLost = "s1", count

	loseAgent(t, harness, time.Minute)
	loseAgent(t, harness, time.Minute)

	harness.agents.mu.Lock()
	harness.agents.result = func(AgentRequest) agent.Result {
		done := costing(1.5)
		done.Session = "s1"

		return done
	}
	harness.agents.mu.Unlock()

	return harness, harness.engine(t)
}

func TestPriceLost_ALostStartCountsByItsTokensBeforeTheNextLookAtTheCap(t *testing.T) {
	t.Parallel()

	var sessions []string

	harness, engine := lostTwice(t, 8, func(session string, since time.Time) (float64, bool) {
		sessions = append(sessions, session)

		return 0.5, !since.IsZero()
	})

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	rows := spendRows(t, engine)
	require.Len(t, rows, 3, "the cap of 8 dollars held no start back")

	for _, lost := range rows[:2] {
		assert.Empty(t, lost.Session, "the row stays the row of a lost run")
		assert.Equal(t, sql.NullFloat64{Float64: 0.5, Valid: true}, lost.Cost)
	}

	view, err := harness.client(t, testVersion).Steps(testRun)
	require.NoError(t, err)
	assert.InDelta(t, 2.5, view.Spent.Cost, 1e-9)
	assert.True(t, view.Spent.Estimated)
	assert.Contains(t, sessions, "s1")
}

func TestPriceLost_ALostStartThatCannotBeCountedKeepsItsCap(t *testing.T) {
	t.Parallel()

	_, engine := lostTwice(t, 50, func(string, time.Time) (float64, bool) { return 0.5, false })

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	for _, lost := range spendRows(t, engine)[:2] {
		assert.Equal(t, sql.NullFloat64{Float64: 5, Valid: true}, lost.Cost)
	}
}

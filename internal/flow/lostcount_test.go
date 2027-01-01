package flow

import (
	"bytes"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
)

// lostTwice stops the engine twice while the agent of one step runs with the session "s1", under caps of 5 dollars for one agent run and max for the item run,
// and gives a harness whose next engine runs the step to its end at 1.50 dollars. The agents price each lost start with count.
// A launched engine takes the run up at once, so a test sets its state before the launch.
func lostTwice(t *testing.T, limit float64, count func(string, time.Time) (float64, bool)) *harness {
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

	return harness
}

func TestPriceLost_ALostStartCountsByItsTokensBeforeTheNextLookAtTheCap(t *testing.T) {
	t.Parallel()

	var sessions []string

	harness := lostTwice(t, 8, func(session string, since time.Time) (float64, bool) {
		sessions = append(sessions, session)
		assert.False(t, since.IsZero(), "a count is only for a lost start")

		return 0.5, true
	})
	engine := harness.engine(t)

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

	engine := lostTwice(t, 50, func(string, time.Time) (float64, bool) { return 0.5, false }).engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	for _, lost := range spendRows(t, engine)[:2] {
		assert.Equal(t, sql.NullFloat64{Float64: 5, Valid: true}, lost.Cost)
	}
}

func TestPriceLost_ALedgerThatRefusesThePriceKeepsTheCapAndSaysSo(t *testing.T) {
	t.Parallel()

	var launched atomic.Bool

	var logged bytes.Buffer

	harness := lostTwice(t, 50, func(string, time.Time) (float64, bool) { return 0.5, launched.Load() })
	engine := harness.engineWith(t, func(engine *Engine) {
		// Only the price of a lost start writes an empty session here.
		setRows(t, engine, `CREATE TRIGGER refuse_price BEFORE UPDATE ON spend WHEN NEW.session = '' BEGIN SELECT RAISE(ABORT, 'no price'); END`)
		engine.logger = newLogger(&logged, runRedactor(nil))
		launched.Store(true)
	})

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	assert.Equal(t, sql.NullFloat64{Float64: 5, Valid: true}, spendRows(t, engine)[1].Cost)
	assert.Contains(t, logged.String(), "cannot count the tokens of the lost agent step")
}

func TestPriceLost_ASessionWithNoLostStartInTheLedgerPricesNothing(t *testing.T) {
	t.Parallel()

	var emptied atomic.Bool

	harness := lostTwice(t, 50, func(string, time.Time) (float64, bool) {
		assert.False(t, emptied.Load(), "no lost start to price")

		return 0, false
	})
	engine := harness.engineWith(t, func(engine *Engine) {
		setRows(t, engine, `DELETE FROM spend`)
		emptied.Store(true)
	})

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	require.Len(t, spendRows(t, engine), 1)
}

func TestPriceLost_ACostThatTheCLIReportedIsNotReplacedByACount(t *testing.T) {
	t.Parallel()

	stopped := costing(3)
	stopped.Outcome, stopped.Estimated, stopped.ReportedAfterStop = agent.OutcomeTimedOut, true, 3
	partial := costing(6)
	partial.Outcome, partial.Partial = agent.OutcomeTimedOut, true

	under := costing(3)
	under.Outcome, under.Partial = agent.OutcomeTimedOut, true

	// The CLI wrote a cost after a timeout stopped it, or before the stop, and the engine stops before the step is on record.
	for name, c := range map[string]struct {
		result agent.Result
		want   float64
	}{"after_the_stop": {stopped, 3}, "before_the_stop_over_the_cap": {partial, 6}, "before_the_stop_under_the_cap": {under, 5}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			harness.opts.MaxBudget = 5
			harness.flowIs(t, `def main(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")
`)
			result := c.result
			result.Session = "s1"
			harness.agents.named, harness.agents.countLost = "s1", func(string, time.Time) (float64, bool) { return 0.5, true }
			harness.agents.result = func(AgentRequest) agent.Result { return result }

			loseAgent(t, harness, time.Minute)

			harness.agents.mu.Lock()
			harness.agents.result = func(AgentRequest) agent.Result { return costing(1.5) }
			harness.agents.mu.Unlock()

			engine := harness.engine(t)

			_, err := engine.Run(testItem, testProject)
			require.NoError(t, err)

			assert.Equal(t, sql.NullFloat64{Float64: c.want, Valid: true}, spendRows(t, engine)[0].Cost)
		})
	}
}

func TestPriceLost_NoStartBeforeAReportedOneIsPriced(t *testing.T) {
	t.Parallel()

	var reported atomic.Bool

	harness := lostTwice(t, 50, func(string, time.Time) (float64, bool) { return 0.5, reported.Load() })
	engine := harness.engineWith(t, func(engine *Engine) {
		rows := spendRows(t, engine)
		require.Len(t, rows, 2)

		// A run that reported its cost, and that a crash ended before the record of its step.
		call := ledger.Call{ID: "reported", Tree: rows[1].Tree, Run: rows[1].Run, Item: rows[1].Item, Name: rows[1].Name, At: time.Now()}
		require.NoError(t, engine.ledger.StartCall(t.Context(), call))
		require.NoError(t, engine.ledger.EndCall(t.Context(), call.ID, "s1", sql.NullFloat64{Float64: 1, Valid: true}))
		reported.Store(true)
	})

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	got := spendRows(t, engine)
	assert.Equal(t, sql.NullFloat64{Float64: 5, Valid: true}, got[1].Cost)
	assert.Equal(t, "s1", got[2].Session)
	assert.Equal(t, sql.NullFloat64{Float64: 1, Valid: true}, got[2].Cost)
}

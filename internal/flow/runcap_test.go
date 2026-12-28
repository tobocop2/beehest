package flow

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// twoStepFlow runs two agent steps.
const twoStepFlow = `def main(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")
    agent(name = "b", prompt = "prompts/work.md", model = "m")
`

// assertCapsRead checks that the run cap and the tree cap read the same sum for the test run, which has no children.
func assertCapsRead(t *testing.T, engine *Engine, want float64) {
	t.Helper()

	run, _, err := engine.ownSpend(testRun)
	require.NoError(t, err)

	tree, _, err := engine.treeSpend(testRun)
	require.NoError(t, err)

	assert.InDelta(t, want, tree.Cost, 1e-9, "the tree cap")
	assert.InDelta(t, want, run.Cost, 1e-9, "the run cap")
	assert.Equal(t, tree.Estimated, run.Estimated)
	assert.Equal(t, tree.Unknown, run.Unknown)
}

// resumeCanceled resumes the test run after its cancel, when the engine has given the claim of the run back.
func resumeCanceled(t *testing.T, h *harness, engine *Engine, client *Client) {
	t.Helper()

	for range 3 {
		h.tick(t)
	}

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)
}

func TestRunCap_AStopThenACancelAndAResumeKeepTheStoppedStep(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxBudget = 5
	h.flowIs(t, twoStepFlow)
	loseAgent(t, h, time.Minute)

	h.agents.mu.Lock()
	inTurn(h, costing(1.5))
	h.agents.mu.Unlock()

	client := h.client(t, testVersion)
	require.NoError(t, client.Cancel(testItem))

	engine := h.engine(t)
	resumeCanceled(t, h, engine, client)

	assertCapsRead(t, engine, 8)

	engine.maxRunBudget = 6

	got, err := engine.checkCaps("q", testRun, "")
	require.NoError(t, err)
	require.NotNil(t, got.Stop, "the stopped step counts at its cap of $5, so the sum is past the run cap")
	assert.Equal(t, scopeRun, got.Stop.Scope)
}

func TestRunCap_ACancelDuringTheAgentAndAResumeKeepTheReportedCost(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxBudget = 5
	h.flowIs(t, twoStepFlow)

	h.agents.hangAt = 1
	inTurn(h, agent.Result{Outcome: agent.OutcomeCancelled, Session: "sess-cut", Spend: agent.Spend{Cost: 2}}, costing(1.5))

	engine := h.engine(t)
	client := h.client(t, testVersion)

	run := runInBackground(engine, testItem)
	waitOn(t, condition(func() bool { return h.agents.running() == 1 }))
	require.NoError(t, client.Cancel(testItem))
	h.tick(t)
	require.Error(t, receive(t, run).err)

	resumeCanceled(t, h, engine, client)

	assertCapsRead(t, engine, 5)
}

func TestRunCap_AStopThenAFailedRunAndAResumeCountEachRunOnce(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxBudget = 5
	h.flowIs(t, fixFlow)
	loseAgent(t, h, time.Minute)

	h.agents.mu.Lock()
	inTurn(h, limited(time.Time{}, 0.7), costing(0.3))
	h.agents.mu.Unlock()

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "neither the agent nor the usage read gives a reset time")
	assertCapsRead(t, engine, 5.7)

	_, err = resumeAndJoin(t, engine, h.client(t, testVersion))
	require.NoError(t, err)
	assertCapsRead(t, engine, 6)
}

// pastCapSums returns the sum that each look of the test run found past a cap, in order.
func pastCapSums(client *Client) []float64 {
	records, err := client.records(testRun)
	if err != nil {
		return nil
	}

	var sums []float64

	for _, record := range records {
		if strings.Contains(record.StepName, "/budget") {
			decodeThen(record.Output, func(check capCheck) { sums = append(sums, check.Stop.Spent) })
		}
	}

	return sums
}

func TestRunCap_EachLookOfAStepThatACapHoldsCountsTheStoppedStep(t *testing.T) {
	t.Parallel()

	for name, limitOf := range map[string]func(*harness) *float64{
		"the_run_cap":  func(h *harness) *float64 { return &h.opts.MaxRunBudget },
		"the_tree_cap": func(h *harness) *float64 { return &h.opts.MaxTreeBudget },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			limit := limitOf(h)
			h.opts.MaxBudget, *limit = 5, 4
			h.flowIs(t, twoStepFlow)
			loseAgent(t, h, time.Minute)

			h.agents.mu.Lock()
			inTurn(h, costing(1.5))
			h.agents.mu.Unlock()

			client := h.client(t, testVersion)
			require.NoError(t, client.Cancel(testItem))

			engine := h.engine(t)

			for range 3 {
				h.tick(t)
			}

			_ = resumeRun(t, engine, client)

			waitOn(t, condition(func() bool { return len(pastCapSums(client)) >= 3 || len(h.agents.seen()) > 1 }))
			assertCapsRead(t, engine, 5)
			require.NoError(t, engine.Shutdown(t.Context()))

			assert.Len(t, h.agents.seen(), 1, "no agent starts past the cap")

			for _, sum := range pastCapSums(client) {
				assert.InDelta(t, 5, sum, 1e-9, "each look counts the stopped step")
			}

			*limit = 50
			raised := h.engine(t)

			_, err := raised.Run(testItem, testProject)
			require.NoError(t, err)
			assertCapsRead(t, raised, 8)
		})
	}
}

func TestUnknownCost_ACapThatIsReachedDoesNotHideTheUnknownCostUnderAnEarlierCap(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	later := time.Now().Add(weekWindow + time.Hour)
	seedSpend(t, engine, "unknown", testRun, testItem, time.Now(), nil)
	seedSpend(t, engine, "other", runID("other", 1), "other", later, 6.0)

	look := &Engine{
		ctx: engine.ctx, dir: engine.dir, registry: engine.registry, places: engine.places, ledger: engine.ledger,
		deps: Deps{Clock: clock{Wall: func() time.Time { return later }}}, maxWeekBudget: 5,
	}

	got, err := look.checkCaps("q", testRun, "")
	require.NoError(t, err)
	require.NotNil(t, got.Stop, "the control: the cap of the week is reached")

	look.maxRunBudget = 50

	got, err = look.checkCaps("q", testRun, "")
	require.ErrorContains(t, err, "the cost is unknown")
	require.ErrorContains(t, err, "agents.max_run_budget_usd")
	assert.NotContains(t, err.Error(), "agents.max_week_budget_usd", "the sum of the week is known")
	assert.Nil(t, got.Stop)
}

func TestWithLost_ARecordHoldsTheLostRunsOfItsOwnCallOnly(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	seedSpend(t, engine, "lost", testRun, testItem, time.Now(), 7.0)

	own := engine.withLost(PhaseInput{Run: testRun, Item: testItem, Call: "agent:fix#1"}, PhaseOutput{})
	assert.Equal(t, []paidLost{{ID: "lost", Cost: 7}}, own.Lost)
	assert.InDelta(t, 7, own.Cost, 1e-9)

	other := engine.withLost(PhaseInput{Run: testRun, Item: testItem, Call: "agent:other#1"}, PhaseOutput{})
	assert.Empty(t, other.Lost)
	assert.Zero(t, other.Cost)
}

func TestSessionCost_ALostRunOfAnotherSessionIsNotTakenAway(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	seedSpend(t, engine, "lost", testRun, testItem, time.Now(), 7.0)

	paid := engine.paid(t.Context(), PhaseInput{Run: testRun, Item: testItem})
	assert.InDelta(t, 7, paid("s"), 1e-9, "the session of the lost run")
	assert.Zero(t, paid("another"), "a cost that is taken away from another session lets a cap stop late")
}

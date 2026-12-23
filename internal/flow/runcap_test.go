package flow

import (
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

	got, err := engine.checkCaps("q", testRun)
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

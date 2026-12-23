package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// twoAgents is a flow of two agent calls. The second one resumes the session of the first one.
const twoAgents = `first = agent(model = "m", prompt = "prompts/work.md", name = "a")
agent(model = "m", prompt = "prompts/work.md", resume = first.session, name = "b")
`

func TestLostCost_TheRunCapCountsTheCostOfALostRunThatOnlyTheLedgerHolds(t *testing.T) {
	t.Parallel()

	const (
		lostCost     = 6.0
		sessionTotal = 7.0
	)

	h := newHarness(t)
	h.opts.MaxRunBudget = 5
	h.flowIs(t, bodyFlow(twoAgents))
	nameSession(h, exited.Session)

	// The engine stops while the first run works. The run still ends with its cost, so the ledger holds the cost and no step record does.
	// The run that resumes the session reports the total of the session, and costs that total less what is on record, as the runner counts it.
	h.agents.result = func(request AgentRequest) agent.Result {
		if request.Lost == nil {
			return costing(lostCost)
		}

		return costing(max(sessionTotal-lostCost, sessionTotal-request.Paid(request.Lost.Session)))
	}

	loseAgent(t, h, time.Minute)

	engine := h.engine(t)
	client := h.client(t, testVersion)

	rows := spendRows(t, engine)
	require.NotEmpty(t, rows)
	require.Equal(t, exited.Session, rows[0].Session)
	require.InDelta(t, lostCost, rows[0].Cost.Float64, 0, "the ledger holds the cost of the lost run")

	_ = runInBackground(engine, testItem)

	waitOn(t, condition(func() bool { return stoppedRun(t, client, testRun) != nil || len(h.agents.seen()) > 2 }))

	stop := stoppedRun(t, client, testRun)
	require.NotNil(t, stop, "the second step waits at the run cap")
	assert.Equal(t, scopeRun, stop.Scope)
	assert.InDelta(t, sessionTotal, stop.Spent, 0, "the sum holds the lost run and the run that resumed it, each once")
	assert.Len(t, h.agents.seen(), 2, "the second step does not start past the cap")
	assertCapsRead(t, engine, sessionTotal)
}

package flow

import (
	"bytes"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestSessionCost_TheRerunAfterALimitReadsTheCostOfTheLimitedRunFromItsRecord(t *testing.T) {
	t.Parallel()

	h := limitedHarness(t, limitReset.Add(-30*time.Millisecond))

	var (
		calls       atomic.Int32
		paid, other atomic.Value
	)

	h.agents.result = func(request AgentRequest) agent.Result {
		if calls.Add(1) == 1 {
			return limited(limitReset, 6)
		}

		paid.Store(request.Paid(request.Lost.Session))
		other.Store(request.Paid("another-session"))

		return exited
	}

	_, err := h.engine(t).Run(testItem, testProject)

	require.NoError(t, err)
	assert.Equal(t, int32(2), calls.Load())
	assert.Equal(t, 6.0, paid.Load(), "the limited run ended with a cost on record") //nolint:testifylint // the record returns the stored value unchanged
	assert.Equal(t, 0.0, other.Load())                                               //nolint:testifylint // no record, so exactly 0
}

func TestSessionCost_AStepThatResumesAnEarlierStepReadsTheCostOfThatStep(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, bodyFlow(twoAgents))

	var paid atomic.Value

	h.agents.result = func(request AgentRequest) agent.Result {
		if request.Resume == "" {
			return costing(2.5)
		}

		paid.Store(request.Paid(request.Resume))

		return costing(1)
	}

	_, err := h.engine(t).Run(testItem, testProject)

	require.NoError(t, err)
	assert.Equal(t, 2.5, paid.Load()) //nolint:testifylint // the record returns the stored value unchanged
}

func TestSessionCost_ARunWhoseRecordsCannotBeReadGivesZeroAndSaysSo(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	engine := &Engine{ctx: &failingRead{Context: newHarness(t).engine(t).ctx, at: 1}, logger: slog.New(slog.NewTextHandler(&out, nil))}

	assert.Zero(t, engine.paid(t.Context(), PhaseInput{Run: testRun, Item: testItem, Call: "fix"})("s"))
	assert.Contains(t, out.String(), "cannot read the cost of the earlier runs of the session")
}

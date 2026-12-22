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
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
)

func TestSessionCost_TheRerunAfterALimitReadsTheCostOfTheLimitedRunFromTheLedger(t *testing.T) {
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
	assert.Equal(t, 6.0, paid.Load(), "the limited run ended with a cost on record") //nolint:testifylint // the ledger returns the stored value unchanged
	assert.Equal(t, 0.0, other.Load())                                               //nolint:testifylint // no row, so exactly 0
}

func TestSessionCost_ALedgerThatCannotBeReadGivesZeroAndSaysSo(t *testing.T) {
	t.Parallel()

	closed, err := ledger.Open(t.Context(), config.Database{}, t.TempDir())
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	var out bytes.Buffer

	engine := &Engine{ledger: closed, logger: slog.New(slog.NewTextHandler(&out, nil))}

	assert.Zero(t, engine.paid(t.Context(), PhaseInput{Item: testItem, Call: "fix"})("s"))
	assert.Contains(t, out.String(), "cannot read the cost of the earlier runs of the session")
}

package ledger

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestCostWrites_OneThatWaitsForItsTurnEndsAtTheLimitOrACancel(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	held := openLedgerOn(t, database, t.TempDir())

	require.NoError(t, held.StartCall(t.Context(), cappedCall("ends")))

	held.writeLimit = time.Second

	for range writeTurns {
		turn, err := held.writes.Conn(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { _ = turn.Close() })
	}

	ctx, cancel := context.WithCancel(t.Context())
	waits := make(chan error, 1)

	go func() { waits <- held.StartCall(ctx, cappedCall("canceled")) }()

	require.Eventually(t, func() bool { return held.writes.Stats().WaitCount > 0 }, 10*time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-waits, context.Canceled)

	require.ErrorIs(t, held.StartCall(t.Context(), cappedCall("late")), context.DeadlineExceeded)

	err := held.EndCall(context.WithoutCancel(t.Context()), "ends", "s", sql.NullFloat64{Float64: 2, Valid: true})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "set the cost of the agent call ends in the ledger")
	assertTreeSum(t, held, Sum{Dollars: 5, Estimated: true})
	assert.Zero(t, marks(held))
}

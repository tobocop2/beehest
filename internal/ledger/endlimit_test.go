package ledger

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestOpen_TheWriteAtTheEndOfAStepTakesAtMostTheBusyTimeoutOfTheFile(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 30*time.Second, openLedgerOn(t, config.Database{}, t.TempDir()).endLimit)
}

func TestEndCall_AWriteThatReachesTheLimitFailsAndTheRowKeepsItsBound(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		held := openLedgerOn(t, database, t.TempDir())
		held.endLimit = time.Second

		slow := aCall("slow", "t", "12", "agent:fix#1", epoch)
		slow.Bound = sql.NullFloat64{Float64: 5, Valid: true}
		require.NoError(t, held.StartCall(t.Context(), slow))

		release := blockRow(t, held, "slow")
		ended := make(chan error, 1)

		go func() {
			ended <- held.EndCall(context.Background(), "slow", "s", sql.NullFloat64{Float64: 2, Valid: true})
		}()

		select {
		case err := <-ended:
			require.ErrorContains(t, err, "set the cost of the agent call slow in the ledger")
		case <-time.After(15 * time.Second):
			t.Fatal("the write did not end at its limit")
		}

		bound, cost := Sum{Dollars: 5, Estimated: true}, Sum{Dollars: 2}
		assertTreeSum(t, held, bound)

		release()

		// A server that gets the cancel too late still runs the write, and the row then holds what the step ended with. It never holds a mix of the two.
		got, err := held.TreeSpend(t.Context(), "t")
		require.NoError(t, err)
		assert.Contains(t, []Sum{bound, cost}, got)
	})
}

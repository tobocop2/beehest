package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// rollbackAtEnd rolls the transaction back when the test ends, when the test did not do it first.
func rollbackAtEnd(t *testing.T, tx *sql.Tx) {
	t.Helper()

	t.Cleanup(func() {
		if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
			assert.NoError(t, err)
		}
	})
}

// writeTurns is the number of cost writes that hold a connection at one time.
const writeTurns = config.PoolSize / 2

// lockSpend takes the lock of the spend table that lets each read pass and holds up each write, until the test calls the returned function.
func lockSpend(t *testing.T, held *Ledger) func() {
	t.Helper()

	tx, err := held.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	rollbackAtEnd(t, tx)

	_, err = tx.ExecContext(t.Context(), `LOCK TABLE spend IN EXCLUSIVE MODE`)
	require.NoError(t, err)

	return func() { require.NoError(t, tx.Rollback()) }
}

// blockedWrites counts the statements of the database that wait for a lock, over a connection outside the pool.
func blockedWrites(t *testing.T, database config.Database) func() int {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), database.URL())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(t.Context())) })

	return func() int {
		var count int

		require.NoError(t, conn.QueryRow(t.Context(),
			`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&count))

		return count
	}
}

func cappedCall(id string) Call {
	call := aCall(id, "t", "12", "agent:fix#1", epoch)
	call.Bound = sql.NullFloat64{Float64: 5, Valid: true}

	return call
}

func marks(held *Ledger) int {
	held.mu.RLock()
	defer held.mu.RUnlock()

	return len(held.running)
}

func TestCostWrites_ManyThatAreBlockedLeaveConnectionsForTheSumsAndTheOtherQueries(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	held := openLedgerOn(t, database, t.TempDir())
	blocked := blockedWrites(t, database)

	const each = config.PoolSize

	for i := range each {
		require.NoError(t, held.StartCall(t.Context(), cappedCall(fmt.Sprintf("end%d", i))))
	}

	release := lockSpend(t, held)
	done := make(chan error, 2*each)

	for i := range each {
		go func() {
			done <- held.EndCall(context.WithoutCancel(t.Context()), fmt.Sprintf("end%d", i), "s", sql.NullFloat64{Float64: 2, Valid: true})
		}()
		go func() {
			done <- held.StartCall(context.WithoutCancel(t.Context()), cappedCall(fmt.Sprintf("start%d", i)))
		}()
	}

	require.Eventually(t, func() bool { return marks(held) == 2*each && blocked() >= writeTurns }, 10*time.Second, 10*time.Millisecond)
	assert.Never(t, func() bool { return blocked() > writeTurns }, time.Second, 20*time.Millisecond, "the other writes wait for their turn with no connection")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	pool, err := database.Pool(ctx)
	require.NoError(t, err)

	var one int

	require.NoError(t, pool.QueryRow(ctx, `SELECT 1`).Scan(&one), "a query of the workflow library gets a connection")

	sum, err := held.TreeSpend(ctx, "t")
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 2 * float64(each)}, sum, "each end counts its real cost and each start counts nothing while it waits")

	release()

	for range 2 * each {
		require.NoError(t, <-done)
	}
}

func TestOpen_AClosedPostgresDatabaseIsRefused(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	database.Close()

	_, err := Open(t.Context(), database, t.TempDir())

	require.ErrorContains(t, err, "the ledger: cannot open the pool of the database")
}

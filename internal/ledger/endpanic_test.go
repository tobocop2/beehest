package ledger

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// panicking is a database that panics at every statement.
type panicking struct{}

func (panicking) Connect(context.Context) (driver.Conn, error) { panic("the database panics") } //nolint:forbidigo // the panic is what the test is about

func (panicking) Driver() driver.Driver { return nil }

// panicsOnDatabase runs call while the database of the ledger panics, and expects the panic to reach the caller.
func panicsOnDatabase(t *testing.T, held *Ledger, call func()) {
	t.Helper()

	working, writes := held.db, held.writes
	broken := sql.OpenDB(panicking{})

	t.Cleanup(func() { _ = broken.Close() })

	held.db, held.writes = broken, broken

	defer func() { held.db, held.writes = working, writes }()

	assert.PanicsWithValue(t, "the database panics", call)
}

func TestSpendRows_APanicOfTheDatabaseLeavesNoMarkAndNoLock(t *testing.T) {
	t.Parallel()

	capped := aCall("c1", "t", "12", "agent:fix#1", epoch)
	capped.Bound = sql.NullFloat64{Float64: 5, Valid: true}
	bound := Sum{Dollars: 5, Estimated: true}

	t.Run("in_the_write_of_a_start", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		held := openLedgerOn(t, config.Database{}, dir)

		panicsOnDatabase(t, held, func() { assert.NoError(t, held.StartCall(t.Context(), capped)) })

		// The row of a server that wrote it all the same counts at its bound: no mark hides it.
		require.NoError(t, openLedgerOn(t, config.Database{}, dir).StartCall(t.Context(), capped))
		assertTreeSum(t, held, bound)
	})

	t.Run("in_the_write_of_an_end", func(t *testing.T) {
		t.Parallel()

		held := openLedgerOn(t, config.Database{}, t.TempDir())
		require.NoError(t, held.StartCall(t.Context(), capped))

		panicsOnDatabase(t, held, func() { assert.NoError(t, held.EndCall(t.Context(), "c1", "s", sql.NullFloat64{Valid: true})) })

		assertTreeSum(t, held, bound)
	})

	t.Run("in_the_read_of_a_sum", func(t *testing.T) {
		t.Parallel()

		held := openLedgerOn(t, config.Database{}, t.TempDir())

		panicsOnDatabase(t, held, func() {
			_, err := held.TreeSpend(t.Context(), "t")
			assert.NoError(t, err)
		})

		done := make(chan error, 1)

		go func() { done <- held.StartCall(context.Background(), capped) }()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("the panic left the lock of the sum held")
		}
	})
}

func TestStartCall_ARefusedSecondStartOfOneExecutionKeepsItsMark(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	capped := aCall("c1", "t", "12", "agent:fix#1", epoch)
	capped.Bound = sql.NullFloat64{Float64: 5, Valid: true}

	require.NoError(t, held.StartCall(t.Context(), capped))
	require.Error(t, held.StartCall(t.Context(), capped))

	assertTreeSum(t, held, Sum{})
}

func TestRelease_TheSumsCountTheRowOfTheExecutionAsItIs(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	capped := aCall("c1", "t", "12", "agent:fix#1", epoch)
	capped.Bound = sql.NullFloat64{Float64: 5, Valid: true}
	require.NoError(t, held.StartCall(t.Context(), capped))
	assertTreeSum(t, held, Sum{})

	held.Release("c1")
	held.Release("c1")

	assertTreeSum(t, held, Sum{Dollars: 5, Estimated: true})
}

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

// blockRow holds the row of the execution id in a transaction of its own, so a write of the row waits until the returned function ends the transaction.
// On SQLite the transaction holds the write lock of the whole file.
func blockRow(t *testing.T, held *Ledger, id string) (release func()) {
	t.Helper()

	tx, err := held.DB().BeginTx(context.Background(), nil)
	require.NoError(t, err)
	// A test that fails before the release ends the transaction here.
	t.Cleanup(func() { assert.Contains(t, []error{nil, sql.ErrTxDone}, tx.Rollback()) })

	_, err = tx.ExecContext(t.Context(), `UPDATE spend SET cost = cost WHERE call = $1`, id)
	require.NoError(t, err)

	return func() { require.NoError(t, tx.Rollback()) }
}

func TestEndCall_AWriteThatIsBlockedHoldsUpNoSumAndNoOtherStep(t *testing.T) {
	t.Parallel()

	dollars := func(cost float64) sql.NullFloat64 { return sql.NullFloat64{Float64: cost, Valid: true} }

	for name, c := range map[string]struct {
		session string
		cost    sql.NullFloat64
		want    Sum
	}{
		"a step with a cost":   {session: "s", cost: dollars(2), want: Sum{Dollars: 2}},
		"a step that was lost": {cost: dollars(5), want: Sum{Dollars: 5, Estimated: true}},
		"a step with no cost":  {session: "s", want: Sum{Unpriced: []Unpriced{{Run: "run-slow", Name: "agent:fix#1", At: epoch}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				held := openLedgerOn(t, database, t.TempDir())
				slow := aCall("slow", "run-slow", "12", "agent:fix#1", epoch)
				slow.Tree, slow.Bound = "t", dollars(5)
				require.NoError(t, held.StartCall(t.Context(), slow))

				release := blockRow(t, held, "slow")
				ended := make(chan error, 1)

				go func() { ended <- held.EndCall(context.Background(), "slow", c.session, c.cost) }()

				assertTreeSum(t, held, c.want)

				canceled, cancel := context.WithCancel(t.Context())
				cancel()

				_, err := held.TreeSpend(canceled, "t")
				require.ErrorIs(t, err, context.Canceled)

				short, stop := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer stop()

				began := time.Now()
				err = held.StartCall(short, aCall("next", "t", "13", "agent:fix#1", epoch))
				assert.Less(t, time.Since(began), 5*time.Second, "the start of another step waits no longer than its context")

				// SQLite has one write lock for the file, so the start can write its row only on Postgres.
				if database.Postgres() {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "record the agent call next in the ledger")
				}

				assertTreeSum(t, held, c.want)

				select {
				case err := <-ended:
					t.Fatalf("the write was not blocked: %v", err)
				default:
				}

				release()
				require.NoError(t, <-ended)
				assertTreeSum(t, held, c.want)
			})
		})
	}
}

// assertTreeSum reads the sum of the tree t, each time with a deadline, until it is want.
func assertTreeSum(t *testing.T, held *Ledger, want Sum) {
	t.Helper()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		got, err := held.TreeSpend(ctx, "t")

		assert.NoError(c, err)
		assert.Equal(c, want, got)
	}, 10*time.Second, 10*time.Millisecond)
}

func TestStartCall_AWriteThatIsBlockedHoldsUpNoSumAndEndsWithItsContext(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		held := openLedgerOn(t, database, t.TempDir())
		done := aCall("done", "t", "12", "agent:fix#1", epoch)
		done.Bound = sql.NullFloat64{Float64: 2, Valid: true}
		require.NoError(t, held.StartCall(t.Context(), done))
		require.NoError(t, held.EndCall(t.Context(), "done", "", done.Bound))

		tx, err := held.DB().BeginTx(context.Background(), nil)
		require.NoError(t, err)
		t.Cleanup(func() { assert.Contains(t, []error{nil, sql.ErrTxDone}, tx.Rollback()) })

		// A table lock of this mode on Postgres stops each write and no read. The transaction of SQLite holds the write lock from its start.
		if database.Postgres() {
			_, err = tx.ExecContext(t.Context(), `LOCK TABLE spend IN EXCLUSIVE MODE`)
			require.NoError(t, err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		started := make(chan error, 1)

		go func() { started <- held.StartCall(ctx, aCall("next", "t", "13", "agent:fix#1", epoch)) }()

		// The mark of the start is the sign that the call reached its write.
		require.Eventually(t, func() bool {
			held.mu.RLock()
			defer held.mu.RUnlock()

			return len(held.running) == 1
		}, 10*time.Second, time.Millisecond)

		assertTreeSum(t, held, Sum{Dollars: 2, Estimated: true})
		assert.Empty(t, started, "the write of the start was not blocked")

		cancel()

		select {
		case err := <-started:
			require.ErrorContains(t, err, "record the agent call next in the ledger")
		case <-time.After(10 * time.Second):
			t.Fatal("the start did not end with its context")
		}
	})
}

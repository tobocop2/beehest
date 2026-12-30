package ledger

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const runIndex = "spend_by_run"

// indexCount is the number of indexes of the ledger with the name.
func indexCount(t *testing.T, database config.Database, db *sql.DB, name string) int {
	t.Helper()

	query := `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = $1`
	if database.Postgres() {
		query = `SELECT count(*) FROM pg_indexes WHERE schemaname = 'beehest' AND indexname = $1`
	}

	var count int

	require.NoError(t, db.QueryRowContext(t.Context(), query, name).Scan(&count))

	return count
}

// planOf is the plan of the query. On Postgres a small table is read in full whatever its indexes, so the plan is made with that way turned off.
func planOf(t *testing.T, database config.Database, db *sql.DB, query string, args ...any) string {
	t.Helper()

	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	defer func() { require.NoError(t, tx.Rollback()) }()

	lead := "EXPLAIN QUERY PLAN "
	if database.Postgres() {
		lead = "EXPLAIN "

		_, err = tx.ExecContext(t.Context(), `SET LOCAL enable_seqscan = off`)
		require.NoError(t, err)
	}

	rows, err := tx.QueryContext(t.Context(), lead+query, args...)
	require.NoError(t, err)

	defer func() { require.NoError(t, rows.Close()) }()

	columns, err := rows.Columns()
	require.NoError(t, err)

	var plan []string

	for rows.Next() {
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(sql.NullString)
		}

		require.NoError(t, rows.Scan(values...))

		line, ok := values[len(values)-1].(*sql.NullString)
		require.True(t, ok)

		plan = append(plan, line.String)
	}

	require.NoError(t, rows.Err())

	return strings.Join(plan, "\n")
}

func TestOpen_TheReadsOfTheSpendOfOneRunUseTheIndexOnTheRun(t *testing.T) {
	t.Parallel()

	queries := map[string]string{
		"the executions of a run":          spendRows + `run_id = $1 ORDER BY at, call`,
		"the unpriced executions of a run": spendRows + `run_id = $1`,
	}

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		held := openLedgerOn(t, database, t.TempDir())

		for name, query := range queries {
			assert.Contains(t, planOf(t, database, held.DB(), query, "item-1-r1"), runIndex, name)
		}
	})
}

// ledgerWithoutRunIndex writes a ledger that holds two spend rows and no index on the run.
func ledgerWithoutRunIndex(t *testing.T, database config.Database, dir string) {
	t.Helper()

	held := openLedgerOn(t, database, dir)

	for _, id := range []string{"c1", "c2"} {
		_, err := held.DB().ExecContext(t.Context(), insertSpend, id, 0.25)
		require.NoError(t, err)
	}

	_, err := held.DB().ExecContext(t.Context(), `DROP INDEX IF EXISTS `+runIndex)
	require.NoError(t, err)
	require.Zero(t, indexCount(t, database, held.DB(), runIndex))
	require.NoError(t, held.Close())
}

func TestOpen_ALedgerThatHoldsRowsWithNoIndexOnTheRunGainsItAndKeepsThem(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		dir := t.TempDir()
		ledgerWithoutRunIndex(t, database, dir)

		held := openLedgerOn(t, database, dir)

		assert.Equal(t, 1, indexCount(t, database, held.DB(), runIndex))

		executions, running, err := held.RunExecutions(t.Context(), "item-1-r1")
		require.NoError(t, err)
		assert.False(t, running)
		assert.Len(t, executions, 2, "the rows of the ledger stay")
	})
}

func TestOpen_ManyOpenersOfALedgerWithNoIndexOnTheRunAllSucceed(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		dir := t.TempDir()
		ledgerWithoutRunIndex(t, database, dir)

		const openers = 8

		var (
			done sync.WaitGroup
			held [openers]*Ledger
			errs [openers]error
		)

		for i := range openers {
			done.Go(func() { held[i], errs[i] = Open(t.Context(), database, dir) })
		}

		done.Wait()

		for i := range openers {
			require.NoError(t, errs[i])
			t.Cleanup(func() { _ = held[i].Close() })
		}

		assert.Equal(t, 1, indexCount(t, database, held[0].DB(), runIndex))
	})
}

func TestOpen_APostgresWriteOfASpendRowThatIsHalfDoneLetsTheIndexBeMadeWithNoDeadlock(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	dir := t.TempDir()
	ledgerWithoutRunIndex(t, database, dir)

	// The writer holds the lock of the table spend, and writes spend_login next, as the start of a call does.
	writer, err := database.Pool(t.Context())
	require.NoError(t, err)

	tx, err := writer.Begin(t.Context())
	require.NoError(t, err)

	t.Cleanup(func() {
		assert.Contains(t, []error{nil, pgx.ErrTxClosed}, tx.Rollback(context.WithoutCancel(t.Context())))
	})

	_, err = tx.Exec(t.Context(), `INSERT INTO beehest.spend (call, tree, run_id, step, session, item, pull_request, call_name, cost, at) VALUES ('c3', 't', 'r', 1, '', '1', 0, 'n', 0, 1)`)
	require.NoError(t, err)

	var (
		done   sync.WaitGroup
		held   *Ledger
		opened error
	)

	done.Go(func() { held, opened = Open(t.Context(), database, dir) })

	require.Eventually(t, func() bool {
		var waiting int

		err := writer.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE NOT granted AND relation = 'beehest.spend'::regclass`).Scan(&waiting)

		return err == nil && waiting > 0
	}, 10*time.Second, 10*time.Millisecond, "the opener waits for the writer")

	_, err = tx.Exec(t.Context(), `INSERT INTO beehest.spend_login (call, login) VALUES ('c3', 'l')`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(t.Context()))

	done.Wait()
	require.NoError(t, opened)
	t.Cleanup(func() { _ = held.Close() })
	assert.Equal(t, 1, indexCount(t, database, held.DB(), runIndex))
}

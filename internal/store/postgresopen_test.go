package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// The statements of the first opener in the test below. They are the text of the schema statements of the store, written out here
// because the test is outside the package. The lock key is the one that the store takes, 4131304.
const (
	holdLock    = `SELECT pg_advisory_xact_lock(4131304)`
	makeSchema  = `CREATE SCHEMA IF NOT EXISTS beehest`
	makeVersion = `CREATE TABLE IF NOT EXISTS beehest_schema (store TEXT NOT NULL PRIMARY KEY, version BIGINT NOT NULL)`
	writeStore  = `INSERT INTO beehest_schema (store, version) VALUES ('test', 1)`
)

func TestOpen_AnOpenerThatWaitedForTheLockFindsTheSchemaOfTheOtherOpenerAndRunsNoStatementOfIt(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	// The first opener holds the lock, so the second one waits for it.
	first, err := pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		// A transaction that the test committed is closed already, which is the normal case.
		if rollbackErr := first.Rollback(context.WithoutCancel(t.Context())); !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			assert.NoError(t, rollbackErr)
		}
	})

	_, err = first.Exec(t.Context(), holdLock)
	require.NoError(t, err)

	file := testSpec()
	file.Schema = `CREATE TABLE IF NOT EXISTS ran_after_the_wait (x BIGINT);`

	opened := make(chan error, 1)

	go func() {
		db, openErr := store.Open(t.Context(), database, t.TempDir(), file)
		if openErr == nil {
			openErr = db.Close()
		}

		opened <- openErr
	}()

	require.Eventually(t, func() bool {
		var waiting int

		scanErr := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting)

		return scanErr == nil && waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "the second opener waits for the lock")

	// The first opener makes the schema and its table and records the version, without the statements of the file.
	for _, query := range []string{makeSchema, makeVersion, writeStore, `CREATE TABLE beehest.t (x BIGINT)`} {
		_, err = first.Exec(t.Context(), query)
		require.NoError(t, err)
	}

	require.NoError(t, first.Commit(t.Context()))
	require.NoError(t, <-opened)

	var missing bool

	require.NoError(t, pool.QueryRow(t.Context(), `SELECT to_regclass('beehest.ran_after_the_wait') IS NULL`).Scan(&missing))
	assert.True(t, missing, "the second opener read the version after the wait and ran no statement of the schema")
}

// A release can add a table without a new schema version, so an older store of the same version lacks it.
func TestOpen_APostgresStoreOfTheCurrentVersionThatLacksATableGainsIt(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	require.NoError(t, openOn(t, database, t.TempDir()).Close())

	spec := testSpec()
	spec.Schema += `CREATE TABLE IF NOT EXISTS added (x BIGINT);`
	spec.Owned = append(spec.Owned, "added")

	db := openWith(t, database, spec, t.TempDir())

	_, err := db.ExecContext(t.Context(), `INSERT INTO added (x) VALUES (1)`)
	require.NoError(t, err)
}

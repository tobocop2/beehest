package store_test

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// indexedSpec is testSpec with an index that a store of testSpec lacks.
func indexedSpec() store.SQLiteFile {
	spec := testSpec()
	spec.Schema += `CREATE INDEX IF NOT EXISTS t_by_x ON t (x);`
	spec.Indexes = []string{"t_by_x"}

	return spec
}

func indexesOf(t *testing.T, database config.Database, db *sql.DB) int {
	t.Helper()

	query := `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 't_by_x'`
	if database.Postgres() {
		query = `SELECT count(*) FROM pg_indexes WHERE schemaname = 'beehest' AND indexname = 't_by_x'`
	}

	var count int

	require.NoError(t, db.QueryRowContext(t.Context(), query).Scan(&count))

	return count
}

func TestOpen_AStoreThatLacksAnIndexOfItsSchemaGainsItAndKeepsItsRows(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		dir := t.TempDir()
		first := openOn(t, database, dir)
		_, err := first.ExecContext(t.Context(), `INSERT INTO t (x) VALUES (7)`)
		require.NoError(t, err)
		require.NoError(t, first.Close())

		second := openWith(t, database, indexedSpec(), dir)

		assert.Equal(t, 1, indexesOf(t, database, second))

		var kept int

		require.NoError(t, second.QueryRowContext(t.Context(), `SELECT x FROM t`).Scan(&kept))
		assert.Equal(t, 7, kept)
	})
}

// A file that holds its indexes is only read, so it opens while another connection holds the write lock.
func TestOpenSQLite_AFileThatHoldsItsIndexesOpensWhileAnotherConnectionWrites(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, openWith(t, config.Database{}, indexedSpec(), dir).Close())

	writer, err := sql.Open("sqlite", store.SQLiteDSN(filepath.Join(dir, testFile), 1000, nil))
	require.NoError(t, err)

	t.Cleanup(func() { _ = writer.Close() })

	conn, err := writer.Conn(t.Context())
	require.NoError(t, err)

	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`)
	require.NoError(t, err)

	spec := indexedSpec()
	spec.BusyMs = 1

	db, err := store.OpenSQLite(t.Context(), dir, spec)
	require.NoError(t, err)
	require.NoError(t, db.Close())
}

func TestOpen_APostgresStoreThatHoldsItsIndexesRunsNoStatementOfTheSchemaAgain(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	require.NoError(t, openWith(t, database, indexedSpec(), t.TempDir()).Close())

	spec := indexedSpec()
	spec.Schema = `CREATE TABLE IF NOT EXISTS ran_again (x BIGINT);`

	require.NoError(t, openWith(t, database, spec, t.TempDir()).Close())

	var made int

	require.NoError(t, openOn(t, database, t.TempDir()).QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'beehest' AND table_name = 'ran_again'`).Scan(&made))
	assert.Zero(t, made)
}

func TestOpen_APostgresStoreWhoseVersionCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	db := openOn(t, database, t.TempDir())
	_, err := db.ExecContext(t.Context(), `ALTER TABLE beehest.beehest_schema ALTER COLUMN version DROP NOT NULL`)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `UPDATE beehest.beehest_schema SET version = NULL`)
	require.NoError(t, err)

	_, err = store.Open(t.Context(), database, t.TempDir(), testSpec())

	require.ErrorContains(t, err, "converting NULL to int64")
}

func TestOpen_ARoleThatCannotAddAnIndexIsToldWhoOpensTheStoreAndThenOpensIt(t *testing.T) {
	t.Parallel()

	owner := storetest.NewPostgres(t)
	require.NoError(t, openOn(t, owner, t.TempDir()).Close())

	role := "beehest_rows_" + strings.ToLower(rand.Text())

	storetest.Exec(t, owner, `CREATE ROLE `+role+` LOGIN PASSWORD 'hunter2'`)
	t.Cleanup(func() {
		storetest.Exec(t, owner, `DROP OWNED BY `+role)
		storetest.Exec(t, owner, `DROP ROLE `+role)
	})
	storetest.Exec(t, owner, `GRANT USAGE ON SCHEMA beehest TO `+role)
	storetest.Exec(t, owner, `GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA beehest TO `+role)

	address, err := url.Parse(owner.URL())
	require.NoError(t, err)

	address.User = url.UserPassword(role, "hunter2")
	asRole := postgresAddress(t, address.String())
	t.Cleanup(asRole.Close)

	_, err = store.Open(t.Context(), asRole, t.TempDir(), indexedSpec())

	require.ErrorContains(t, err, "permission denied")
	require.ErrorContains(t, err, "Open the store once with a role that owns its tables and can create in the database")
	assert.NotContains(t, err.Error(), "hunter2")

	require.NoError(t, openWith(t, owner, indexedSpec(), t.TempDir()).Close())

	assert.Equal(t, 1, indexesOf(t, asRole, openWith(t, asRole, indexedSpec(), t.TempDir())))
}

func TestRightsAdvice_SaysNothingForAnErrorThatIsNoMissingRight(t *testing.T) {
	t.Parallel()

	assert.Empty(t, store.RightsAdvice(errors.New("another failure")))
}

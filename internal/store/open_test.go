package store_test

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// openOn opens the test store on the database and closes it when the test ends.
func openOn(t *testing.T, database config.Database, dir string) *sql.DB {
	t.Helper()

	return openWith(t, database, testSpec(), dir)
}

// openWith opens the store that spec describes on the database and closes it when the test ends.
func openWith(t *testing.T, database config.Database, spec store.SQLiteFile, dir string) *sql.DB {
	t.Helper()

	db, err := store.Open(t.Context(), database, dir, spec)
	require.NoError(t, err)

	t.Cleanup(func() { _ = db.Close() })

	return db
}

// postgresAddress parses an address that a test names.
func postgresAddress(t *testing.T, address string) config.Database {
	t.Helper()

	database, err := config.ParseDatabase(address)
	require.NoError(t, err)

	return database
}

// hunterAt returns the database at host whose role has the password hunter2, so that a test can check that no message holds it.
func hunterAt(t *testing.T, host, path, query string) config.Database {
	t.Helper()

	address := url.URL{Scheme: "postgres", User: url.UserPassword("user", "hunter2"), Host: host, Path: path, RawQuery: query}

	return postgresAddress(t, address.String())
}

func TestOpen_TheZeroDatabaseOpensTheSQLiteFileInTheFolderWithModeZeroSixHundred(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	openOn(t, config.Database{}, dir)

	assert.Equal(t, os.FileMode(0o600), modeOf(t, filepath.Join(dir, testFile)))
}

func TestOpen_APostgresAddressMakesNoFileInTheFolderAndHoldsTheTablesInTheSchemaBeehest(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	dir := t.TempDir()
	db := openOn(t, database, dir)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "Postgres makes no file in the state folder")

	var tables, version int

	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'beehest' AND table_name IN ('t', 'beehest_schema')`).Scan(&tables))
	assert.Equal(t, 2, tables)

	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT version FROM beehest_schema WHERE store = $1`, "test").Scan(&version))
	assert.Equal(t, 1, version)
}

func TestOpen_AStoreTakesOneQueryTextWithNumberedPlaceholdersOnBothBackends(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOpen_AStoreTakesOneQueryTextWithNumberedPlaceholders)
}

func runOpen_AStoreTakesOneQueryTextWithNumberedPlaceholders(t *testing.T, database config.Database) {
	t.Helper()

	db := openOn(t, database, t.TempDir())

	_, err := db.ExecContext(t.Context(), `INSERT INTO t (x) VALUES ($1), ($2)`, 1, 5)
	require.NoError(t, err)

	var atLeastOne, reused int

	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM t WHERE x >= $1`, 1).Scan(&atLeastOne))
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM t WHERE x = $1 OR x = $1 + 4`, 1).Scan(&reused))

	assert.Equal(t, 2, atLeastOne)
	assert.Equal(t, 2, reused, "one argument serves every use of its number")
}

func TestOpen_AReopenKeepsTheRowsOnBothBackends(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOpen_AReopenKeepsTheRows)
}

func runOpen_AReopenKeepsTheRows(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()

	first, err := store.Open(t.Context(), database, dir, testSpec())
	require.NoError(t, err)

	_, err = first.ExecContext(t.Context(), `INSERT INTO t (x) VALUES ($1)`, 7)
	require.NoError(t, err)
	require.NoError(t, first.Close())

	var got int

	require.NoError(t, openOn(t, database, dir).QueryRowContext(t.Context(), `SELECT x FROM t`).Scan(&got))
	assert.Equal(t, 7, got)
}

func TestOpen_APostgresStoreOfAnotherSchemaVersionIsRefusedAndNamesBothVersions(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	require.NoError(t, openOn(t, database, t.TempDir()).Close())
	storetest.Exec(t, database, `UPDATE beehest.beehest_schema SET version = 9 WHERE store = 'test'`)

	_, err := store.Open(t.Context(), database, t.TempDir(), testSpec())

	require.ErrorContains(t, err, "the test store has schema version 9, and this build knows version 1. Use a build that knows version 9")
	assert.ErrorContains(t, err, "cannot open the test store in the database at")
}

func TestOpen_APostgresDatabaseWhoseVersionTableCannotBeReadNamesTheFailure(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	storetest.Exec(t, database, `CREATE SCHEMA beehest`)
	storetest.Exec(t, database, `CREATE TABLE beehest.beehest_schema (other TEXT)`)

	_, err := store.Open(t.Context(), database, t.TempDir(), testSpec())

	require.ErrorContains(t, err, "cannot open the test store in the database at")
}

func TestOpen_APostgresDatabaseThatRefusesTheVersionRowNamesTheFailure(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	storetest.Exec(t, database, `CREATE SCHEMA beehest`)
	storetest.Exec(t, database, `CREATE TABLE beehest.beehest_schema (store TEXT NOT NULL PRIMARY KEY, version BIGINT NOT NULL CHECK (version < 0))`)

	_, err := store.Open(t.Context(), database, t.TempDir(), testSpec())

	require.ErrorContains(t, err, "cannot open the test store in the database at")
	assert.ErrorContains(t, err, "check constraint")
}

func TestOpen_ThePostgresStatementsOfAStoreRunOnPostgresAndNeverOnSQLite(t *testing.T) {
	t.Parallel()

	spec := testSpec()
	spec.Postgres = `CREATE TABLE IF NOT EXISTS only_postgres (x BIGINT)`

	onPostgres, err := store.Open(t.Context(), storetest.NewPostgres(t), t.TempDir(), spec)
	require.NoError(t, err)
	t.Cleanup(func() { _ = onPostgres.Close() })

	_, err = onPostgres.ExecContext(t.Context(), `SELECT count(*) FROM only_postgres`)
	require.NoError(t, err)

	onSQLite, err := store.Open(t.Context(), config.Database{}, t.TempDir(), spec)
	require.NoError(t, err)
	t.Cleanup(func() { _ = onSQLite.Close() })

	_, err = onSQLite.ExecContext(t.Context(), `SELECT count(*) FROM only_postgres`)
	require.ErrorContains(t, err, "no such table")
}

func TestOpen_APostgresSchemaThatDoesNotRunNamesTheFailureAndLeavesNoSchema(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	spec := testSpec()
	spec.Schema = `CREATE TABLE IF NOT EXISTS broken (x NOT_A_TYPE);`

	_, err := store.Open(t.Context(), database, t.TempDir(), spec)
	require.ErrorContains(t, err, "cannot open the test store in the database at")

	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	assert.Zero(t, pool.Stat().AcquiredConns(), "the failed open gave its connection back, so its transaction ended")

	var held int

	require.NoError(t, pool.QueryRow(t.Context(),
		`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&held))
	assert.Zero(t, held, "no advisory lock outlives the failed open")

	// The first open ran in one transaction, so a second open with a good schema starts from nothing and works.
	require.NoError(t, openOn(t, database, t.TempDir()).Close())
}

func TestOpen_APostgresDatabaseWhoseSchemaIsCurrentRunsNoStatementOfTheSchemaAgain(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	require.NoError(t, openOn(t, database, t.TempDir()).Close())

	spec := testSpec()
	spec.Schema = `CREATE TABLE IF NOT EXISTS ran_again (x BIGINT);`
	spec.Postgres = `CREATE TABLE IF NOT EXISTS ran_again_too (x BIGINT);`

	require.NoError(t, openWith(t, database, spec, t.TempDir()).Close())

	var made int

	require.NoError(t, openOn(t, database, t.TempDir()).QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'beehest' AND table_name IN ('ran_again', 'ran_again_too')`).Scan(&made))
	assert.Zero(t, made, "the stored version is current, so the statements of the schema do not run")
}

func TestOpen_ManyCallsOnTwoStoresOfOneDatabaseNeverHoldMoreConnectionsThanThePoolSize(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	first, second := openOn(t, database, t.TempDir()), openOn(t, database, t.TempDir())

	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	var (
		wg      sync.WaitGroup
		peak    atomic.Int32
		sampler = make(chan struct{})
	)

	go func() {
		for {
			select {
			case <-sampler:
				return
			default:
				peak.Store(max(peak.Load(), pool.Stat().AcquiredConns()))
				time.Sleep(time.Millisecond)
			}
		}
	}()

	for _, db := range []*sql.DB{first, second} {
		for range 20 {
			wg.Go(func() {
				_, execErr := db.ExecContext(t.Context(), `SELECT pg_sleep(0.05)`)
				assert.NoError(t, execErr)
			})
		}
	}

	wg.Wait()
	close(sampler)

	assert.LessOrEqual(t, peak.Load(), int32(config.PoolSize), "40 calls on two stores share the pool")
	assert.Greater(t, peak.Load(), int32(1), "the calls ran at the same time, so the bound was tested")
}

func TestOpen_APostgresRoleThatMayNotMakeTheSchemaIsRefusedWithoutItsPassword(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	role := fmt.Sprintf("beehest_role_%d", os.Getpid())

	storetest.Exec(t, database, `CREATE ROLE `+role+` LOGIN PASSWORD 'hunter2'`)
	t.Cleanup(func() { storetest.Exec(t, database, `DROP ROLE `+role) })

	address, err := url.Parse(database.URL())
	require.NoError(t, err)

	address.User = url.UserPassword(role, "hunter2")

	_, err = store.Open(t.Context(), postgresAddress(t, address.String()), t.TempDir(), testSpec())

	require.ErrorContains(t, err, "cannot open the test store in the database at")
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestOpen_APostgresServerThatDoesNotAnswerIsRefusedWithItsHostAndNeverItsPasswordAndMakesNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	_, err := store.Open(t.Context(), hunterAt(t, "127.0.0.1:1", "/beehest", ""), dir, testSpec())

	require.ErrorContains(t, err, "cannot reach the database at 127.0.0.1")
	assert.NotContains(t, err.Error(), "hunter2")

	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestOpen_AnAddressThatTheDriverRefusesIsRefusedWithoutThePassword(t *testing.T) {
	t.Parallel()

	_, err := store.Open(t.Context(), hunterAt(t, "127.0.0.1", "/beehest", "sslmode=bogus"), t.TempDir(), testSpec())

	require.ErrorContains(t, err, "cannot open the pool of the database")
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestOpen_ADatabaseThatWasClosedIsRefusedAsClosedAndNeverAsAServerThatIsDown(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	require.NoError(t, openOn(t, database, t.TempDir()).Close())

	database.Close()

	_, err := store.Open(t.Context(), database, t.TempDir(), testSpec())

	require.ErrorContains(t, err, "closed")
	assert.NotContains(t, err.Error(), "Check that the server runs")
}

func TestOpen_APostgresRoleThatMayCreateNothingOpensAStoreWhoseSchemaIsCurrent(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	require.NoError(t, openOn(t, database, t.TempDir()).Close())

	role := "beehest_least_" + strings.ToLower(rand.Text())

	storetest.Exec(t, database, `CREATE ROLE `+role+` LOGIN PASSWORD 'hunter2'`)
	t.Cleanup(func() {
		storetest.Exec(t, database, `DROP OWNED BY `+role)
		storetest.Exec(t, database, `DROP ROLE `+role)
	})
	storetest.Exec(t, database, `GRANT USAGE ON SCHEMA beehest TO `+role)
	storetest.Exec(t, database, `GRANT ALL ON ALL TABLES IN SCHEMA beehest TO `+role)

	address, err := url.Parse(database.URL())
	require.NoError(t, err)

	address.User = url.UserPassword(role, "hunter2")
	asRole := postgresAddress(t, address.String())
	t.Cleanup(asRole.Close)

	db := openOn(t, asRole, t.TempDir())

	_, err = db.ExecContext(t.Context(), `CREATE SCHEMA beehest_other`)
	require.ErrorContains(t, err, "permission denied", "the role may create nothing, so the open ran no statement that creates")

	var rows int

	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM t`).Scan(&rows))
}

func TestOpen_ManyOpenersOfANewPostgresDatabaseAllSucceed(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)

	var group sync.WaitGroup

	errs := make(chan error, 8)

	for range cap(errs) {
		group.Add(1)

		go func() {
			defer group.Done()

			db, err := store.Open(t.Context(), database, t.TempDir(), testSpec())
			if err == nil {
				err = db.Close()
			}

			errs <- err
		}()
	}

	group.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
}

func TestIsUniqueViolation_AKeyOrAUniqueIndexThatTwoRowsShareIsOneAndNothingElseIsOnBothBackends(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runIsUniqueViolation_AKeyOrAUniqueIndexThatTwoRowsShare)
}

func runIsUniqueViolation_AKeyOrAUniqueIndexThatTwoRowsShare(t *testing.T, database config.Database) {
	t.Helper()

	db := openOn(t, database, t.TempDir())

	for _, statement := range []string{
		`CREATE TABLE keyed (k BIGINT PRIMARY KEY)`,
		`CREATE TABLE indexed (k BIGINT NOT NULL, UNIQUE (k))`,
	} {
		_, err := db.ExecContext(t.Context(), statement)
		require.NoError(t, err)
	}

	for _, insert := range []string{`INSERT INTO keyed (k) VALUES ($1)`, `INSERT INTO indexed (k) VALUES ($1)`} {
		_, err := db.ExecContext(t.Context(), insert, 1)
		require.NoError(t, err)

		_, err = db.ExecContext(t.Context(), insert, 1)
		require.Error(t, err)
		assert.True(t, store.IsUniqueViolation(err), insert)
		assert.True(t, store.IsUniqueViolation(fmt.Errorf("wrapped: %w", err)), insert)
	}

	_, notNull := db.ExecContext(t.Context(), `INSERT INTO indexed (k) VALUES (NULL)`)
	require.Error(t, notNull)
	assert.False(t, store.IsUniqueViolation(notNull), "a missing value is not a shared key")

	_, syntax := db.ExecContext(t.Context(), `INSERT INTO nowhere (k) VALUES (1)`)
	require.Error(t, syntax)
	assert.False(t, store.IsUniqueViolation(syntax))
	assert.False(t, store.IsUniqueViolation(nil))
}

func TestIsConflict_ATransactionThatAnotherOneUndidIsOneAndNothingElseIs(t *testing.T) {
	t.Parallel()

	for code, want := range map[string]bool{"40001": true, "40P01": false, "23505": false} {
		err := &pgconn.PgError{Code: code}

		assert.Equal(t, want, store.IsConflict(err), code)
		assert.Equal(t, want, store.IsConflict(fmt.Errorf("wrapped: %w", err)), code)
	}

	assert.False(t, store.IsConflict(sql.ErrNoRows))
	assert.False(t, store.IsConflict(nil))
}

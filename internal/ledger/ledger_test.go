package ledger

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const insertSpend = `INSERT INTO spend (call, tree, run_id, step, session, item, pull_request, call_name, cost, at) VALUES ($1, 't', 'item-1-r1', 3, 's', '1', 7, 'fix', $2, 1000)`

func tableNames(t *testing.T, db *sql.DB) []string {
	t.Helper()

	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	require.NoError(t, err)

	defer func() { require.NoError(t, rows.Close()) }()

	var names []string

	for rows.Next() {
		var name string

		require.NoError(t, rows.Scan(&name))

		names = append(names, name)
	}

	require.NoError(t, rows.Err())

	return names
}

// openLedgerOn opens the ledger on the database and closes it when the test ends.
func openLedgerOn(t *testing.T, database config.Database, dir string) *Ledger {
	t.Helper()

	got, err := Open(t.Context(), database, dir)
	require.NoError(t, err)

	t.Cleanup(func() { _ = got.Close() })

	return got
}

func TestOpen_MakesLedgerDbWithModeZeroSixHundredAndItsTablesAndTheVersionTable(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	got := openLedgerOn(t, config.Database{}, dir)

	info, err := os.Stat(filepath.Join(dir, "ledger.db"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Equal(t, []string{"beehest_schema", "notices", "passes", "round_items", "rounds", "spend", "spend_login"}, tableNames(t, got.DB()))
}

func TestOpen_SetsModeZeroSixHundredOnALedgerThatExistsWithAWiderMode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first := openLedgerOn(t, config.Database{}, dir)

	_, err := first.DB().ExecContext(t.Context(), insertSpend, "c1", 0.25)
	require.NoError(t, err)

	for _, name := range []string{"ledger.db", "ledger.db-wal", "ledger.db-shm"} {
		require.NoError(t, os.Chmod(filepath.Join(dir, name), 0o644), name) //nolint:gosec // G302: the test makes a file wider than the product allows
	}

	openLedgerOn(t, config.Database{}, dir)

	for _, name := range []string{"ledger.db", "ledger.db-wal", "ledger.db-shm"} {
		info, statErr := os.Stat(filepath.Join(dir, name))
		require.NoError(t, statErr, name)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), name)
	}
}

func TestOpen_RefusesASymbolicLinkAtTheLedgerPath(t *testing.T) {
	t.Parallel()

	dir, elsewhere := t.TempDir(), t.TempDir()
	target := filepath.Join(elsewhere, "target.db")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(dir, "ledger.db")))

	_, err := Open(t.Context(), config.Database{}, dir)
	require.ErrorContains(t, err, "ledger.db is a symbolic link")

	info, statErr := os.Stat(target)
	require.NoError(t, statErr)
	assert.Zero(t, info.Size())
}

func TestOpen_AReopenReadsTheRowsThatTheFirstOpenWrote(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOpen_AReopenReadsTheRowsThatTheFirstOpenWrote)
}

func runOpen_AReopenReadsTheRowsThatTheFirstOpenWrote(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()

	first, err := Open(t.Context(), database, dir)
	require.NoError(t, err)

	_, err = first.DB().ExecContext(t.Context(), insertSpend, "c1", 0.25)
	require.NoError(t, err)

	_, err = first.DB().ExecContext(t.Context(), insertSpend, "c2", nil)
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second := openLedgerOn(t, database, dir)

	var (
		count int
		known sql.NullFloat64
	)

	require.NoError(t, second.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM spend`).Scan(&count))
	assert.Equal(t, 2, count)
	require.NoError(t, second.DB().QueryRowContext(t.Context(), `SELECT cost FROM spend WHERE call = 'c2'`).Scan(&known))
	assert.False(t, known.Valid, "a NULL cost stays unknown")
}

func TestOpen_ASecondRowOfOneRunAndStepIsKeptAndASecondRowOfOneExecutionIsRefused(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOpen_ASecondRowOfOneRunAndStepIsKeptAndASecondRowOfOneExecutionIsRefused)
}

func runOpen_ASecondRowOfOneRunAndStepIsKeptAndASecondRowOfOneExecutionIsRefused(t *testing.T, database config.Database) {
	t.Helper()

	got := openLedgerOn(t, database, t.TempDir())

	_, err := got.DB().ExecContext(t.Context(), insertSpend, "c1", 1)
	require.NoError(t, err)

	_, err = got.DB().ExecContext(t.Context(), insertSpend, "c2", 1)
	require.NoError(t, err, "a run id and a step number repeat, and each call is still a row")

	_, err = got.DB().ExecContext(t.Context(), insertSpend, "c1", 1)
	require.Error(t, err)
	assert.True(t, store.IsUniqueViolation(err), "a second row of one execution breaks the key")
}

func TestOpen_RefusesALedgerOfASchemaVersionItDoesNotKnow(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	other, err := sql.Open("sqlite", filepath.Join(dir, "ledger.db"))
	require.NoError(t, err)

	_, err = other.ExecContext(t.Context(), `PRAGMA user_version = 99`)
	require.NoError(t, err)
	require.NoError(t, other.Close())

	_, err = Open(t.Context(), config.Database{}, dir)
	require.EqualError(t, err, "the ledger: cannot open ledger.db: the file has no schema version for the store ledger, and its SQLite header holds version 99. "+
		"It is a file of another store, or a damaged file. Move ledger.db away, and beehest makes a new file")
}

// A ledger.db of version 1, as v0.1.0-alpha.4 writes it, has the tables and no index rounds_one_open.
// The build refuses it by its version and names the file to move away, so no old file opens without the index.
func TestOpen_RefusesALedgerOfVersion1WithoutTheIndexOfOneOpenRound(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	version1 := strings.Replace(strings.Replace(version2Schema,
		"CREATE UNIQUE INDEX IF NOT EXISTS rounds_one_open ON rounds (base) WHERE status = 'open';\n", "", 1),
		"PRAGMA user_version = 2;", "PRAGMA user_version = 1;", 1)
	require.NotContains(t, version1, "rounds_one_open ON")
	require.Contains(t, version1, "PRAGMA user_version = 1;")

	writeOldLedger(t, dir, version1)

	_, err := Open(t.Context(), config.Database{}, dir)
	require.ErrorContains(t, err, "the file has schema version 1, and this build knows version 3. Use a build that knows version 1, or move ledger.db away")
}

// version2Schema is the schema of a ledger.db of version 2, as v0.1.0-alpha.6 writes it: the version is in the SQLite header.
const version2Schema = `
CREATE TABLE IF NOT EXISTS rounds (
	base           TEXT NOT NULL,
	round          INTEGER NOT NULL,
	status         TEXT NOT NULL,
	last_pass      INTEGER NOT NULL,
	integration_pr INTEGER NOT NULL,
	build_version  TEXT NOT NULL,
	step_versions  TEXT NOT NULL,
	PRIMARY KEY (base, round)
);
CREATE UNIQUE INDEX IF NOT EXISTS rounds_one_open ON rounds (base) WHERE status = 'open';
CREATE TABLE IF NOT EXISTS round_items (
	base         TEXT NOT NULL,
	round        INTEGER NOT NULL,
	item         TEXT NOT NULL,
	attempt      INTEGER NOT NULL,
	run_id       TEXT NOT NULL,
	branch       TEXT NOT NULL,
	pull_request INTEGER NOT NULL,
	head         TEXT NOT NULL,
	state        TEXT NOT NULL,
	PRIMARY KEY (base, round, item)
);
CREATE TABLE IF NOT EXISTS spend (
	call         TEXT NOT NULL PRIMARY KEY,
	tree         TEXT NOT NULL,
	run_id       TEXT NOT NULL,
	step         INTEGER NOT NULL,
	session      TEXT NOT NULL,
	item         TEXT NOT NULL,
	pull_request INTEGER NOT NULL,
	call_name    TEXT NOT NULL,
	cost         REAL,
	at           INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS passes (
	base    TEXT NOT NULL,
	round   INTEGER NOT NULL,
	pass    INTEGER NOT NULL,
	run_id  TEXT NOT NULL,
	state   TEXT NOT NULL,
	carried TEXT NOT NULL,
	PRIMARY KEY (base, round, pass)
);
PRAGMA user_version = 2;
`

// writeOldLedger writes ledger.db in dir with the statements of an earlier build.
func writeOldLedger(t *testing.T, dir, statements string) {
	t.Helper()

	old, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	require.NoError(t, err)

	_, err = old.ExecContext(t.Context(), statements)
	require.NoError(t, err)
	require.NoError(t, old.Close())
}

func TestOpen_UpgradesALedgerOfVersion2InPlaceAndKeepsItsRows(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version2Schema+`
INSERT INTO rounds VALUES ('integration/r2', 4, 'open', 2, 0, 'v1', 'core1');
INSERT INTO spend VALUES ('c1', 't', 'item-1-r1', 3, 's', '1', 7, 'agent:fix#1', 1.5, 1000);
INSERT INTO round_items VALUES ('integration/r2', 4, '12', 1, 'item-12-r1', '', 0, '', 'running');`)

	held := openLedgerOn(t, config.Database{}, dir)
	ctx := t.Context()

	number, err := held.BeginRound(ctx, "integration/r2", "v2", "core2")
	require.NoError(t, err)
	assert.Equal(t, 4, number, "the open round of the old file stays open")

	spent, err := held.TreeSpend(ctx, "t")
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 1.5}, spent)

	items, err := held.RunningItems(ctx, "integration/r2", 4)
	require.NoError(t, err)
	assert.Len(t, items, 1)

	var versions string

	require.NoError(t, held.DB().QueryRowContext(ctx,
		`SELECT (SELECT version FROM beehest_schema WHERE store = 'ledger') || ' ' || (SELECT user_version FROM pragma_user_version)`).Scan(&versions))
	assert.Equal(t, "3 3", versions, "the version row of the ledger, and the same version in the SQLite header, which v0.1.0-alpha.6 refuses as a newer version")
}

func TestOpen_RefusesAFileOfAnotherStoreWhoseHeaderHoldsVersion2(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, `CREATE TABLE items (x INTEGER); PRAGMA user_version = 2`)

	_, err := Open(t.Context(), config.Database{}, dir)
	require.ErrorContains(t, err, `the file holds "items", which beehest does not own. Move ledger.db away, and beehest makes a new file`,
		"a local.db of version 2 named ledger.db takes the upgrade of the ledger, and the check after it finds the table of the other store")

	var tables int

	reopened, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	require.NoError(t, err)

	t.Cleanup(func() { _ = reopened.Close() })
	require.NoError(t, reopened.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables))
	assert.Equal(t, 1, tables, "the refused upgrade leaves the file with its one table")
}

func TestOpen_RefusesANewFileThatHoldsATableOfAnotherOwner(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	other, err := sql.Open("sqlite", filepath.Join(dir, "ledger.db"))
	require.NoError(t, err)

	_, err = other.ExecContext(t.Context(), `CREATE TABLE notes (x INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, other.Close())

	_, err = Open(t.Context(), config.Database{}, dir)
	require.ErrorContains(t, err, `holds "notes"`)
	require.ErrorContains(t, err, "ledger.db")
}

func TestOpen_RefusesAStateFolderThatDoesNotExist(t *testing.T) {
	t.Parallel()

	_, err := Open(t.Context(), config.Database{}, filepath.Join(t.TempDir(), "missing"))
	require.ErrorContains(t, err, "cannot create ledger.db")
}

func TestOpen_ALedgerOfAnEarlierBuildWithNoPassesTableGainsItAndKeepsItsRows(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	first := openLedgerOn(t, config.Database{}, dir)
	_, err := first.DB().ExecContext(t.Context(), insertSpend, "c1", 0.25)
	require.NoError(t, err)
	_, err = first.DB().ExecContext(t.Context(), `DROP TABLE passes`)
	require.NoError(t, err, "the file of a build that knew no passes")
	require.NoError(t, first.Close())

	second := openLedgerOn(t, config.Database{}, dir)
	assert.Equal(t, []string{"beehest_schema", "notices", "passes", "round_items", "rounds", "spend", "spend_login"}, tableNames(t, second.DB()))

	var count int

	require.NoError(t, second.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM spend`).Scan(&count))
	assert.Equal(t, 1, count, "the spend of the earlier build stays")
}

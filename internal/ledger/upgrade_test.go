package ledger

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// version1Schema is the schema of a ledger.db of version 1, as v0.1.0-alpha.4 writes it: three tables, no index rounds_one_open, no table passes.
const version1Schema = `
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
PRAGMA user_version = 1;
`

const canceled = string(ItemCancelled)

const (
	roundRows = `SELECT group_concat(base || '/' || round || ':' || status, ' ') FROM (SELECT * FROM rounds ORDER BY base, round)`
	itemRows  = `SELECT COALESCE(group_concat(base || '/' || round || '/' || item || ':' || state, ' '), '') FROM (SELECT * FROM round_items ORDER BY base, round, item)`
	spendRows = `SELECT COALESCE(group_concat(call || ':' || COALESCE(cost, 'unknown'), ' '), '') FROM (SELECT * FROM spend ORDER BY call)`
)

// text returns the one text that a query over one column gives.
func text(ctx context.Context, t *testing.T, db *sql.DB, query string) string {
	t.Helper()

	var read sql.NullString

	require.NoError(t, db.QueryRowContext(ctx, query).Scan(&read))

	return read.String
}

// rawDB opens ledger.db in dir with no ledger, to read the file as it is.
func rawDB(t *testing.T, dir string) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	require.NoError(t, err)

	t.Cleanup(func() { _ = db.Close() })

	return db
}

func TestOpen_UpgradesAVersion1LedgerInPlaceAndKeepsSpendAndRounds(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version1Schema+`
INSERT INTO rounds VALUES ('A', 1, 'closed', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 2, 'open', 1, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 1, 'i1', 1, 'r1', '', 0, '', 'done');
INSERT INTO round_items VALUES ('A', 2, 'i2', 1, 'r2', '', 0, '', 'running');
INSERT INTO spend VALUES ('c1', 't', 'item-1-r1', 3, 's', '1', 7, 'fix', 0.5, 1000);
INSERT INTO spend VALUES ('c2', 't', 'item-1-r1', 4, 's', '1', 7, 'fix', NULL, 1001);`)

	ctx := t.Context()
	held := openLedger(t, dir)

	assert.Equal(t, "A/1:closed A/2:open", text(ctx, t, held.DB(), roundRows), "no round changes: one base holds one open round")
	assert.Equal(t, "A/1/i1:done A/2/i2:running", text(ctx, t, held.DB(), itemRows))
	assert.Equal(t, "c1:0.5 c2:unknown", text(ctx, t, held.DB(), spendRows), "the spend rows stay, with the unknown cost")
	assert.Equal(t, "3 3", text(ctx, t, held.DB(),
		`SELECT (SELECT version FROM beehest_schema WHERE store = 'ledger') || ' ' || (SELECT user_version FROM pragma_user_version)`))
	assert.Equal(t, "passes rounds_one_open", text(ctx, t, held.DB(),
		`SELECT group_concat(name, ' ') FROM (SELECT name FROM sqlite_master WHERE name IN ('passes', 'rounds_one_open') ORDER BY name)`))
}

func TestOpen_ClosesAllButTheHighestOpenRoundOfABaseOfAVersion1Ledger(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version1Schema+`
INSERT INTO rounds VALUES ('A', 2, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 5, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 9, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('B', 1, 'open', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 2, 'run', 1, 'r', '', 0, '', 'running');
INSERT INTO round_items VALUES ('A', 2, 'fin', 1, 'r', '', 0, '', 'done');
INSERT INTO round_items VALUES ('A', 5, 'run', 1, 'r', '', 0, '', 'running');
INSERT INTO round_items VALUES ('A', 9, 'run', 1, 'r', '', 0, '', 'running');
INSERT INTO round_items VALUES ('B', 1, 'run', 1, 'r', '', 0, '', 'running');`)

	ctx := t.Context()
	held := openLedger(t, dir)

	assert.Equal(t, "A/2:closed A/5:closed A/9:open B/1:open", text(ctx, t, held.DB(), roundRows), "the highest open round of each base stays, and no row is deleted")
	assert.Equal(t, "A/2/fin:done A/2/run:"+canceled+" A/5/run:"+canceled+" A/9/run:running B/1/run:running", text(ctx, t, held.DB(), itemRows),
		"a running item of a closed round takes the state ItemCancelled, and a done item and the items of an open round are as before")

	_, err := held.DB().ExecContext(ctx, `INSERT INTO rounds VALUES ('A', 10, 'open', 0, 0, 'v1', 'core1')`)
	require.ErrorContains(t, err, "UNIQUE", "the index of one open round exists after the upgrade")
}

func TestOpen_LeavesAVersion1LedgerAsItWasWhenTheUpgradeFailsPartWay(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version1Schema+`
INSERT INTO rounds VALUES ('A', 2, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 5, 'open', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 2, 'run', 1, 'r', '', 0, '', 'running');
CREATE TABLE notes (x INTEGER);`)

	_, err := Open(t.Context(), dir)
	require.ErrorContains(t, err, `the file holds "notes", which beehest does not own`)

	raw := rawDB(t, dir)

	assert.Equal(t, "A/2:open A/5:open", text(t.Context(), t, raw, roundRows), "both rounds stay open")
	assert.Equal(t, "A/2/run:running", text(t.Context(), t, raw, itemRows), "the item stays running")
	assert.Equal(t, "1", text(t.Context(), t, raw, `SELECT user_version FROM pragma_user_version`))
	assert.Equal(t, "notes round_items rounds spend", text(t.Context(), t, raw,
		`SELECT group_concat(name, ' ') FROM (SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name)`), "no beehest_schema and no passes: the upgrade is rolled back")
}

func TestOpen_AVersion1FileWithNoTablesUpgradesToAnEmptyLedger(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, `PRAGMA user_version = 1`)

	held := openLedger(t, dir)

	assert.Equal(t, []string{"beehest_schema", "passes", "round_items", "rounds", "spend"}, tableNames(t, held.DB()), "the upgrade makes the round tables, so no statement meets a missing table")
	assert.Equal(t, "3", text(t.Context(), t, held.DB(), `SELECT user_version FROM pragma_user_version`))
}

func TestOpen_AnUpgradedVersion1LedgerOpensAgainWithTheSameFileState(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version1Schema+`
INSERT INTO rounds VALUES ('A', 2, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 5, 'open', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 2, 'run', 1, 'r', '', 0, '', 'running');`)

	first := openLedger(t, dir)
	ctx := t.Context()
	after := fileState(ctx, t, first.DB())
	require.Equal(t, "A/2:closed A/5:open A/2/run:"+canceled+" 3", after)
	require.NoError(t, first.Close())

	second := openLedger(t, dir)
	assert.Equal(t, after, fileState(ctx, t, second.DB()), "a second open succeeds, which needs the version row, and the rows and the header stay")
}

func TestOpen_KeepsAnOpenRoundBelowAClosedRoundOpenWithItsRunningItems(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version1Schema+`
INSERT INTO rounds VALUES ('A', 3, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 7, 'closed', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 9, 'closed', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 3, 'run', 1, 'r', '', 0, '', 'running');
INSERT INTO round_items VALUES ('A', 7, 'run', 1, 'r', '', 0, '', 'done');`)

	held := openLedger(t, dir)

	assert.Equal(t, "A/3:open A/7:closed A/9:closed", text(t.Context(), t, held.DB(), roundRows), "the only open round of the base stays open although closed rounds are higher")
	assert.Equal(t, "A/3/run:running A/7/run:done", text(t.Context(), t, held.DB(), itemRows), "its running item does not take the state ItemCancelled")
}

// failedUpgradeFile is a version 1 ledger with two open rounds and a running item in the lower one.
const failedUpgradeFile = version1Schema + `
INSERT INTO rounds VALUES ('A', 2, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 5, 'open', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 2, 'run', 1, 'r', '', 0, '', 'running');`

func TestOpen_AnErrorBetweenTheTwoUpgradeStatementsLeavesAVersion1LedgerAsItWas(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	// The control is the same file with no trigger: it upgrades, and the item statement changes a row. So the failing open stopped part way.
	control := t.TempDir()
	writeOldLedger(t, control, failedUpgradeFile)
	upgraded := openLedger(t, control)
	require.Equal(t, "A/2/run:"+canceled, text(ctx, t, upgraded.DB(), itemRows))
	require.Equal(t, "3", text(ctx, t, upgraded.DB(), `SELECT user_version FROM pragma_user_version`))

	dir := t.TempDir()
	writeOldLedger(t, dir, failedUpgradeFile+`
CREATE TRIGGER stop_close BEFORE UPDATE ON rounds BEGIN SELECT RAISE(ABORT, 'stopped between the statements'); END;`)

	_, err := Open(ctx, dir)
	require.ErrorContains(t, err, "stopped between the statements")

	raw := rawDB(t, dir)

	assert.Equal(t, "A/2:open A/5:open", text(ctx, t, raw, roundRows))
	assert.Equal(t, "A/2/run:running", text(ctx, t, raw, itemRows), "the item statement ran, and the rollback undid it")
	assert.Equal(t, "1", text(ctx, t, raw, `SELECT user_version FROM pragma_user_version`))
}

func TestOpen_AnErrorAfterTheHeaderWriteLeavesAVersion1LedgerAsItWas(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	dir := t.TempDir()
	writeOldLedger(t, dir, failedUpgradeFile+`
CREATE TABLE beehest_schema (store TEXT NOT NULL PRIMARY KEY, version BIGINT NOT NULL CHECK (version < 3));`)

	_, err := Open(ctx, dir)
	require.ErrorContains(t, err, "CHECK constraint failed", "the version row is the last write, after the upgrade and the header")

	raw := rawDB(t, dir)

	assert.Equal(t, "A/2:open A/5:open", text(ctx, t, raw, roundRows))
	assert.Equal(t, "A/2/run:running", text(ctx, t, raw, itemRows))
	assert.Equal(t, "1", text(ctx, t, raw, `SELECT user_version FROM pragma_user_version`), "the header write is rolled back")
}

// fileState returns the rounds, the items and the SQLite header version of the ledger as one text.
func fileState(ctx context.Context, t *testing.T, db *sql.DB) string {
	t.Helper()

	return text(ctx, t, db, roundRows) + " " + text(ctx, t, db, itemRows) + " " + text(ctx, t, db, `SELECT user_version FROM pragma_user_version`)
}

func TestOpen_TheVersion2LedgerKeepsItsOpenRounds(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version2Schema+`
INSERT INTO rounds VALUES ('A', 3, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('B', 1, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('B', 0, 'closed', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 3, 'run', 1, 'r', '', 0, '', 'running');
INSERT INTO round_items VALUES ('B', 1, 'run', 1, 'r', '', 0, '', 'running');`)

	held := openLedger(t, dir)

	assert.Equal(t, "A/3:open B/0:closed B/1:open", text(t.Context(), t, held.DB(), roundRows), "one open round for each base is the context that the upgrade leaves as it is")
	assert.Equal(t, "A/3/run:running B/1/run:running", text(t.Context(), t, held.DB(), itemRows))
}

func TestOpen_TwoOpenersOfAVersion1LedgerBothOpenTheUpgradedFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeOldLedger(t, dir, version1Schema+`
INSERT INTO rounds VALUES ('A', 2, 'open', 0, 0, 'v1', 'core1');
INSERT INTO rounds VALUES ('A', 5, 'open', 0, 0, 'v1', 'core1');
INSERT INTO round_items VALUES ('A', 2, 'run', 1, 'r', '', 0, '', 'running');`)

	var wg sync.WaitGroup

	opened := make([]*Ledger, 2)
	errs := make([]error, 2)

	for i := range opened {
		wg.Go(func() { opened[i], errs[i] = Open(t.Context(), dir) })
	}

	wg.Wait()

	for i := range opened {
		require.NoError(t, errs[i])
		t.Cleanup(func() { _ = opened[i].Close() })
	}

	assert.Equal(t, "A/2:closed A/5:open", text(t.Context(), t, opened[0].DB(), roundRows))
	assert.Equal(t, "A/2/run:"+canceled, text(t.Context(), t, opened[1].DB(), itemRows))
	assert.Equal(t, 1, strings.Count(text(t.Context(), t, opened[0].DB(), `SELECT group_concat(store) FROM beehest_schema`), "ledger"), "one version row")
}

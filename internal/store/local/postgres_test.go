package local_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// failKeyInserts makes the first count inserts into item_keys fail with the condition. Later inserts pass.
const failKeyInserts = `
CREATE SEQUENCE key_insert_count;
CREATE FUNCTION fail_key_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF nextval('key_insert_count') <= %d THEN
		RAISE %s USING MESSAGE = 'simulated';
	END IF;
	RETURN NEW;
END
$$;
CREATE TRIGGER fail_key_insert BEFORE INSERT ON item_keys FOR EACH ROW EXECUTE FUNCTION fail_key_insert();
`

func TestOpen_APostgresAddressMakesNoFileAndHoldsTheTablesInTheSchemaBeehest(t *testing.T) {
	t.Parallel()

	database, dir := storetest.NewPostgres(t), t.TempDir()
	s := openOn(t, database, dir, project, newClock())
	require.NoError(t, s.Add(t.Context(), "1", "A title", "A body"))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "Postgres makes no local.db")

	var items int

	require.NoError(t, rawOn(t, database, dir).QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'beehest' AND table_name IN ('items', 'claims', 'item_keys', 'beehest_schema')`).Scan(&items))
	assert.Equal(t, 4, items)
}

func TestOpen_APostgresAddressNeedsNoStateFolder(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing", "state")
	openOn(t, storetest.NewPostgres(t), missing, project, newClock())

	_, err := os.Stat(missing)
	assert.ErrorIs(t, err, os.ErrNotExist, "Postgres does not make the state folder")
}

func TestCreate_APostgresKeyInsertThatBreaksAKeyOnceIsTriedAgainAndFilesTheItem(t *testing.T) {
	t.Parallel()

	s, p := newPostgresWriter(t, 1, "unique_violation")

	id, created, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})
	require.NoError(t, err)
	assert.True(t, created)
	assert.NotEmpty(t, id)
	assert.Equal(t, 1, p.Items())
	assert.Equal(t, 2, p.count(`SELECT last_value FROM key_insert_count`), "one insert broke the key and one ran again")
}

func TestCreate_APostgresKeyInsertThatBreaksAKeyTwiceIsAnErrorAndFilesNothing(t *testing.T) {
	t.Parallel()

	s, p := newPostgresWriter(t, 2, "unique_violation")

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})

	require.Error(t, err)
	assert.Zero(t, p.Items())
	assert.Zero(t, p.count(`SELECT count(*) FROM items`))
}

func TestCreate_APostgresKeyInsertThatFailsForAnotherReasonIsNotTriedAgain(t *testing.T) {
	t.Parallel()

	s, p := newPostgresWriter(t, 2, "check_violation")

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})

	require.Error(t, err)
	assert.Equal(t, 1, p.count(`SELECT last_value FROM key_insert_count`), "a failure that is not a shared key runs once")
}

// newPostgresWriter returns a store on a new database whose key inserts fail count times with the condition.
func newPostgresWriter(t *testing.T, count int, condition string) (*local.Store, probe) {
	t.Helper()

	database, dir := storetest.NewPostgres(t), t.TempDir()
	s := openOn(t, database, dir, project, newClock())
	db := rawOn(t, database, dir)

	_, err := db.ExecContext(t.Context(), fmt.Sprintf(failKeyInserts, count, condition))
	require.NoError(t, err)

	return s, probe{t: t, db: db}
}

func TestOpen_APostgresDatabaseGivesTwoItemsAndTwoCommentsOfTwoOpenTransactionsTwoOrderNumbers(t *testing.T) {
	t.Parallel()

	database, dir := storetest.NewPostgres(t), t.TempDir()
	openOn(t, database, dir, project, newClock())
	db := rawOn(t, database, dir)

	// Both transactions compute their number before either one commits, so each of them sees the same highest number.
	first, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	second, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	for _, tx := range []*sql.Tx{first, second} {
		_, err = tx.ExecContext(t.Context(), `INSERT INTO items (project, id, title, body, state, seq) SELECT 'alpha', $1, 't', 'b', 'open', COALESCE(MAX(seq), 0) + 1 FROM items`, fmt.Sprintf("i%p", tx))
		require.NoError(t, err)

		_, err = tx.ExecContext(t.Context(), `INSERT INTO item_comments (project, item, key, text, seq) SELECT 'alpha', 'x', $1, 't', COALESCE(MAX(seq), 0) + 1 FROM item_comments`, fmt.Sprintf("k%p", tx))
		require.NoError(t, err)
	}

	require.NoError(t, first.Commit())
	require.NoError(t, second.Commit())

	for _, count := range []string{`SELECT count(*), count(DISTINCT seq) FROM items`, `SELECT count(*), count(DISTINCT seq) FROM item_comments`} {
		var rows, distinct int

		require.NoError(t, db.QueryRowContext(t.Context(), count).Scan(&rows, &distinct))
		assert.Equal(t, 2, rows, count)
		assert.Equal(t, rows, distinct, "%s: no two rows share an order number", count)
	}
}

func TestFree_APostgresRowThatAnotherHolderTakesWhileTheFreeWaitsIsRowMovedAsOnSQLite(t *testing.T) {
	t.Parallel()

	database, dir := storetest.NewPostgres(t), t.TempDir()
	s := openOn(t, database, dir, project, newClock())
	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))

	db := rawOn(t, database, dir)

	// A second holder takes the row in a transaction that has not committed, so the update of the free of holder a waits for its lock.
	mover, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	_, err = mover.ExecContext(t.Context(), `UPDATE claims SET holder = 'b' WHERE project = $1 AND item = '1'`, project)
	require.NoError(t, err)

	freed := make(chan error, 1)

	go func() { freed <- s.Free(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}) }()

	require.Eventually(t, func() bool {
		var waiting int

		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%lease_ends = 0%'`).Scan(&waiting))

		return waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "the free waits for the row of the other holder")

	require.NoError(t, mover.Commit())

	require.ErrorIs(t, <-freed, model.ErrRowMoved)

	var holder string

	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT holder FROM claims WHERE project = $1 AND item = '1'`, project).Scan(&holder))
	assert.Equal(t, "b", holder, "the row stays with the other holder")
}

// hideClaims makes the statement that updates claims take the schema out of the search path of its transaction, so a later statement of the transaction cannot find the table.
const hideClaims = `
CREATE FUNCTION hide_claims() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	SET LOCAL search_path = pg_catalog;
	RETURN NULL;
END
$$;
CREATE TRIGGER hide_claims AFTER UPDATE ON claims FOR EACH STATEMENT EXECUTE FUNCTION hide_claims();
`

func TestFree_APostgresReadOfTheOtherHoldersThatFailsIsReturnedAndNotRowMoved(t *testing.T) {
	t.Parallel()

	database, dir := storetest.NewPostgres(t), t.TempDir()
	s := openOn(t, database, dir, project, newClock())

	_, err := rawOn(t, database, dir).ExecContext(t.Context(), hideClaims)
	require.NoError(t, err)

	// No row exists, so the update changes nothing and the store reads the other holders next.
	err = s.Free(t.Context(), model.ClaimRow{Item: "1", Holder: "a"})

	require.ErrorContains(t, err, "claims")
	assert.NotErrorIs(t, err, model.ErrRowMoved)
}

func TestOpen_APostgresDatabaseOpensAgainWhileAWriterHoldsAnOpenTransactionOnItems(t *testing.T) {
	t.Parallel()

	database, dir := storetest.NewPostgres(t), t.TempDir()
	openOn(t, database, dir, project, newClock())

	// The context of the test ends before the cleanup runs, and the driver rolls back a transaction whose context ended. The transaction keeps going, so the cleanup rolls it back itself.
	writer, err := rawOn(t, database, dir).BeginTx(context.WithoutCancel(t.Context()), nil)
	require.NoError(t, err)

	t.Cleanup(func() { assert.NoError(t, writer.Rollback()) })

	_, err = writer.ExecContext(t.Context(), `LOCK TABLE items IN ROW EXCLUSIVE MODE`)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	s, err := local.Open(ctx, database, dir, project, newClock().Now)
	require.NoError(t, err, "a database whose schema is current runs no statement on the tables")
	require.NoError(t, s.Close())
}

package ledger

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/storetest"
)

// failInserts makes the next inserts into rounds fail: the trigger raises the condition on each of the first count inserts and lets the later ones pass.
const failInserts = `
CREATE SEQUENCE insert_count;
CREATE FUNCTION fail_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF nextval('insert_count') <= %d THEN
		RAISE %s USING MESSAGE = 'simulated';
	END IF;
	RETURN NEW;
END
$$;
CREATE TRIGGER fail_insert BEFORE INSERT ON rounds FOR EACH ROW EXECUTE FUNCTION fail_insert();
`

func TestOpen_APostgresAddressHoldsTheTablesInTheSchemaBeehestAndMakesNoLedgerFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	held := openLedgerOn(t, storetest.NewPostgres(t), dir)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "Postgres makes no ledger.db")

	var tables int

	require.NoError(t, held.DB().QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'beehest' AND table_name IN ('rounds', 'round_items', 'spend', 'passes', 'beehest_schema')`).Scan(&tables))
	assert.Equal(t, 5, tables)

	var version int

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT version FROM beehest_schema WHERE store = $1`, storeName).Scan(&version))
	assert.Equal(t, schemaVersion, version)
}

func TestOpen_RefusesAPostgresLedgerOfAnEarlierVersion(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	held := openLedgerOn(t, database, t.TempDir())

	_, err := held.DB().ExecContext(t.Context(), `UPDATE beehest_schema SET version = 3 WHERE store = $1`, storeName)
	require.NoError(t, err)

	_, err = Open(t.Context(), database, t.TempDir())
	require.ErrorContains(t, err, "the ledger store has schema version 3, and this build knows version 4. Use a build that knows version 3, or set BEEHEST_DATABASE_URL to the address of a new, empty database")
}

func TestBeginRound_APostgresInsertThatBreaksAKeyOnceIsTriedAgainAndReturnsTheRound(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, storetest.NewPostgres(t), t.TempDir())

	_, err := held.DB().ExecContext(t.Context(), fmt.Sprintf(failInserts, 1, "unique_violation"))
	require.NoError(t, err)

	number, err := held.BeginRound(t.Context(), testBase, "v1", "core1")
	require.NoError(t, err)
	assert.Equal(t, 1, number)

	var tries int

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT last_value FROM insert_count`).Scan(&tries))
	assert.Equal(t, 2, tries, "one insert broke the key and one ran again")
}

func TestBeginRound_APostgresInsertThatBreaksAKeyTwiceIsAnErrorThatNamesTheBase(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, storetest.NewPostgres(t), t.TempDir())

	_, err := held.DB().ExecContext(t.Context(), fmt.Sprintf(failInserts, 2, "unique_violation"))
	require.NoError(t, err)

	_, err = held.BeginRound(t.Context(), testBase, "v1", "core1")

	require.ErrorContains(t, err, "open a round of base "+testBase+" in the ledger")
}

func TestBeginRound_APostgresInsertThatFailsForAnotherReasonIsNotTriedAgain(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, storetest.NewPostgres(t), t.TempDir())

	_, err := held.DB().ExecContext(t.Context(), fmt.Sprintf(failInserts, 2, "check_violation"))
	require.NoError(t, err)

	_, err = held.BeginRound(t.Context(), testBase, "v1", "core1")
	require.ErrorContains(t, err, "open a round of base "+testBase+" in the ledger")

	var tries int

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT last_value FROM insert_count`).Scan(&tries))
	assert.Equal(t, 1, tries, "a failure that is not a shared key runs once")
}

func TestBeginRound_ManyOpenersOfOneBaseOnPostgresAllGetTheSameRoundAndLeaveOneRow(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	first := openLedgerOn(t, database, t.TempDir())

	var group sync.WaitGroup

	numbers := make(chan int, 6)
	errs := make(chan error, cap(numbers))

	for range cap(numbers) {
		group.Add(1)

		go func() {
			defer group.Done()

			opener, err := Open(t.Context(), database, "")
			if err != nil {
				errs <- err

				return
			}

			defer func() { _ = opener.Close() }()

			number, err := opener.BeginRound(t.Context(), testBase, "v1", "core1")
			numbers <- number

			errs <- err
		}()
	}

	group.Wait()
	close(numbers)
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	for number := range numbers {
		assert.Equal(t, 1, number)
	}

	var rows int

	require.NoError(t, first.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM rounds WHERE base = $1`, testBase).Scan(&rows))
	assert.Equal(t, 1, rows)
}

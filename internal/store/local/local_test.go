package local_test

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const (
	project  = "alpha"
	fileMode = os.FileMode(0o600)
	dirMode  = os.FileMode(0o700)
	database = "local.db"
)

// clock is the fake clock of a store under test.
type clock struct{ now time.Time }

func newClock() *clock { return &clock{now: time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time { return c.now }

// openOn opens the store on the database and closes it when the test ends.
func openOn(t *testing.T, database config.Database, dir, name string, clk *clock) *local.Store {
	t.Helper()

	s, err := local.Open(t.Context(), database, dir, name, clk.Now)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })

	return s
}

// emptyOn returns database on SQLite, where each store has a file of its own. On Postgres it returns a new empty database, so a store that a parallel subtest opens never meets the rows of another subtest.
func emptyOn(t *testing.T, database config.Database) config.Database {
	t.Helper()

	if database.Postgres() {
		return storetest.NewPostgres(t)
	}

	return database
}

// rawOn opens the database of a store behind the back of the store.
func rawOn(t *testing.T, database config.Database, dir string) *sql.DB {
	t.Helper()

	if !database.Postgres() {
		return raw(t, dir)
	}

	address, err := url.Parse(database.URL())
	require.NoError(t, err)

	query := address.Query()
	query.Set("search_path", "beehest")
	address.RawQuery = query.Encode()

	db, err := sql.Open("pgx", address.String())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return db
}

// raw opens the database file of dir behind the back of the store.
func raw(t *testing.T, dir string) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", filepath.Join(dir, database))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return db
}

func execRaw(t *testing.T, db *sql.DB, statement string) {
	t.Helper()

	_, err := db.ExecContext(t.Context(), statement)
	require.NoError(t, err)
}

func TestStore_ConformsToTracker(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runStore_ConformsToTracker)
}

func runStore_ConformsToTracker(t *testing.T, database config.Database) {
	t.Helper()

	storetest.TestTracker(t, func(t *testing.T, broken bool) store.Tracker {
		t.Helper()

		s := openOn(t, emptyOn(t, database), t.TempDir(), project, newClock())
		if broken {
			require.NoError(t, s.Close())

			return s
		}

		require.NoError(t, s.Add(t.Context(), storetest.ItemID, "A finding", "The body."))

		return s
	})
}

func TestStore_ConformsToClaimRows(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runStore_ConformsToClaimRows)
}

func runStore_ConformsToClaimRows(t *testing.T, database config.Database) {
	t.Helper()

	storetest.TestClaimRows(t, func(t *testing.T, broken bool) store.ClaimRows {
		t.Helper()

		s := openOn(t, database, t.TempDir(), project, newClock())
		if broken {
			require.NoError(t, s.Close())
		}

		return s
	})
}

func TestOpen_KeepsTheDatabaseAndItsSideFilesPrivate(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "state")
	s := openOn(t, config.Database{}, dir, project, newClock())
	require.NoError(t, s.Add(t.Context(), "1", "A title", "A body"))
	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))

	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, dirMode, info.Mode().Perm(), "state folder")

	for _, name := range []string{database, database + "-wal", database + "-shm"} {
		info, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err, name)
		require.Equal(t, fileMode, info.Mode().Perm(), name)
	}
}

func TestOpen_KeepsTheDataAcrossOpens(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOpen_KeepsTheDataAcrossOpens)
}

func runOpen_KeepsTheDataAcrossOpens(t *testing.T, database config.Database) {
	t.Helper()

	dir, clk := t.TempDir(), newClock()
	first, err := local.Open(t.Context(), database, dir, project, clk.Now)
	require.NoError(t, err)
	require.NoError(t, first.Add(t.Context(), "1", "A title", "A body"))
	require.NoError(t, first.Close())

	second := openOn(t, database, dir, project, clk)
	got, err := second.Item(t.Context(), "1")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"id": "1", "title": "A title", "body": "A body", "severity": "P?"}, got)
}

func TestOpen_Refuses(t *testing.T) {
	t.Parallel()

	t.Run("a_state_folder_that_is_a_file", func(t *testing.T) {
		t.Parallel()

		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, fileMode))

		_, err := local.Open(t.Context(), config.Database{}, file, project, newClock().Now)
		require.ErrorContains(t, err, "state folder")
	})

	t.Run("a_database_path_that_is_a_folder", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, database), dirMode))

		_, err := local.Open(t.Context(), config.Database{}, dir, project, newClock().Now)
		require.ErrorContains(t, err, "create")
	})

	t.Run("a_file_that_is_no_database", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, database), []byte("this is not a database, this is text"), fileMode))

		_, err := local.Open(t.Context(), config.Database{}, dir, project, newClock().Now)
		require.ErrorContains(t, err, "local store")
	})

	t.Run("a_schema_version_it_does_not_know", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		openOn(t, config.Database{}, dir, project, newClock())
		execRaw(t, raw(t, dir), "UPDATE beehest_schema SET version = 99 WHERE store = 'local'")

		_, err := local.Open(t.Context(), config.Database{}, dir, project, newClock().Now)
		require.ErrorContains(t, err, "schema version 99")
	})

	t.Run("a_file_whose_names_clash_with_the_schema", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		db := raw(t, dir)
		execRaw(t, db, "CREATE TABLE other(x)")
		execRaw(t, db, "CREATE INDEX items ON other(x)")

		_, err := local.Open(t.Context(), config.Database{}, dir, project, newClock().Now)
		require.ErrorContains(t, err, "local store")
	})
}

func TestAdd_Refuses(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runAdd_Refuses)
}

func runAdd_Refuses(t *testing.T, database config.Database) {
	t.Helper()

	tests := map[string]struct{ id, title, want string }{
		"an_empty_id":    {"", "A title", "needs an id"},
		"an_empty_title": {"1", "", "needs a title"},
		"a_duplicate_id": {"1", "Another title", "item 1 already exists in project alpha. To change its title or body: beehest item edit alpha 1"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := openOn(t, emptyOn(t, database), t.TempDir(), project, newClock())
			require.NoError(t, s.Add(t.Context(), "1", "A title", ""))

			err := s.Add(t.Context(), tt.id, tt.title, "")
			require.ErrorContains(t, err, tt.want)

			var refusal *store.Error
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, store.CodeRefused, refusal.Code)
		})
	}
}

func TestAdd_KeepsTheOriginalOnADuplicate(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runAdd_KeepsTheOriginalOnADuplicate)
}

func runAdd_KeepsTheOriginalOnADuplicate(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir(), project, newClock())
	require.NoError(t, s.Add(t.Context(), "1", "First", "first body"))
	require.Error(t, s.Add(t.Context(), "1", "Second", "second body"))

	got, err := s.Item(t.Context(), "1")
	require.NoError(t, err)
	require.Equal(t, "First", got["title"])
	require.Equal(t, "first body", got["body"])
}

func TestEdit_ChangesOnlyTheNamedTextAndKeepsTheRestOfTheItem(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runEdit_ChangesOnlyTheNamedTextAndKeepsTheRestOfTheItem)
}

func runEdit_ChangesOnlyTheNamedTextAndKeepsTheRestOfTheItem(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir(), project, newClock())
	require.NoError(t, s.Add(t.Context(), "epic", "Epic", ""))

	id, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "First", Body: "first body", Parent: "epic"})
	require.NoError(t, err)
	require.NoError(t, s.Add(t.Context(), "last", "Last", ""))
	require.NoError(t, s.Comment(t.Context(), id, "k", "a note"))
	require.NoError(t, s.SetStatus(t.Context(), id, store.StatusHold))

	title, body := "Second", "second body"

	require.NoError(t, s.Edit(t.Context(), id, &title, nil))
	assertText(t, s, id, "Second", "first body")

	require.NoError(t, s.Edit(t.Context(), id, nil, &body))
	assertText(t, s, id, "Second", "second body")

	empty := ""

	require.NoError(t, s.Edit(t.Context(), id, nil, &empty))
	assertText(t, s, id, "Second", "")

	items, err := s.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"epic", id, "last"}, []string{items[0].ID, items[1].ID, items[2].ID}, "the order stays")
	assert.True(t, items[1].Hold, "the state stays")
	assert.Equal(t, "epic", items[1].Parent)

	comments, err := s.Comments(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, "a note", comments[0].Text)

	again, created, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "First"})
	require.NoError(t, err)
	assert.False(t, created, "the key still finds the item")
	assert.Equal(t, id, again)
}

// assertText reads the item and compares its title and its body.
func assertText(t *testing.T, s *local.Store, id, title, body string) {
	t.Helper()

	got, err := s.Item(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, title, got["title"])
	assert.Equal(t, body, got["body"])
}

func TestEdit_Refuses(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runEdit_Refuses)
}

func runEdit_Refuses(t *testing.T, database config.Database) {
	t.Helper()

	tests := map[string]struct{ id, title, want string }{
		"a_missing_item": {"9", "t", "no item 9 in project alpha. beehest item list alpha shows the open items, and beehest item add adds one"},
		"a_closed_item":  {"closed", "t", "item closed of project alpha is closed. Add a new item with beehest item add"},
		"an_empty_title": {"open", "", "needs a title"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := openOn(t, emptyOn(t, database), t.TempDir(), project, newClock())
			require.NoError(t, s.Add(t.Context(), "open", "Open", "body"))
			require.NoError(t, s.Add(t.Context(), "closed", "Closed", "body"))
			require.NoError(t, s.SetStatus(t.Context(), "closed", store.StatusClosed))

			body := "new body"
			err := s.Edit(t.Context(), tt.id, &tt.title, &body)
			require.ErrorContains(t, err, tt.want)

			var refusal *store.Error
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, store.CodeRefused, refusal.Code)
			assertText(t, s, "open", "Open", "body")
			assertText(t, s, "closed", "Closed", "body")
		})
	}
}

func TestEdit_AFileThatCannotBeReadOrWrittenIsAnError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := openOn(t, config.Database{}, dir, project, newClock())
	title := "t"

	require.NoError(t, s.Add(t.Context(), "1", "First", ""))
	execRaw(t, raw(t, dir), "CREATE TRIGGER stop_edit BEFORE UPDATE ON items BEGIN SELECT RAISE(ABORT, 'simulated'); END")
	require.ErrorContains(t, s.Edit(t.Context(), "1", &title, nil), "cannot edit item 1")

	require.NoError(t, s.Close())
	require.ErrorContains(t, s.Edit(t.Context(), "1", &title, nil), "cannot edit item 1")
}

func TestItem_NamesTheMissingItem(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runItem_NamesTheMissingItem)
}

func runItem_NamesTheMissingItem(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir(), project, newClock())

	_, err := s.Item(t.Context(), "9")
	require.EqualError(t, err, "no item 9 in project alpha. Add it: beehest item add")

	var refusal *store.Error
	require.ErrorAs(t, err, &refusal)
}

func TestItemList_ListsTheOpenItemsOfTheProject(t *testing.T) {
	t.Parallel()

	dir, clk := t.TempDir(), newClock()
	alpha, beta := openOn(t, config.Database{}, dir, "alpha", clk), openOn(t, config.Database{}, dir, "beta", clk)

	got, err := alpha.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Empty(t, got)

	require.NoError(t, alpha.Add(t.Context(), "b", "Second filed first", ""))
	require.NoError(t, alpha.Add(t.Context(), "a", "First filed second", ""))
	require.NoError(t, beta.Add(t.Context(), "c", "Other project", ""))
	require.NoError(t, alpha.Add(t.Context(), "x", "Closed", ""))
	execRaw(t, raw(t, dir), "UPDATE items SET state = 'closed' WHERE id = 'x'")

	got, err = alpha.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, []model.Item{
		{ID: "b", Severity: model.SeverityUnknown, Title: "Second filed first", Association: model.AssociationOwner},
		{ID: "a", Severity: model.SeverityUnknown, Title: "First filed second", Association: model.AssociationOwner},
	}, got)

	_, err = beta.Item(t.Context(), "a")
	require.Error(t, err)
}

func TestClaims_AreOfOneProject(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runClaims_AreOfOneProject)
}

func runClaims_AreOfOneProject(t *testing.T, database config.Database) {
	t.Helper()

	dir, clk := t.TempDir(), newClock()
	alpha, beta := openOn(t, database, dir, "alpha", clk), openOn(t, database, dir, "beta", clk)

	require.NoError(t, alpha.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))
	require.NoError(t, beta.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "b"}))

	held, err := alpha.HeldRows(t.Context())
	require.NoError(t, err)
	require.Equal(t, "a", held[0].Holder)
	require.Len(t, held, 1)

	require.ErrorIs(t, beta.Beat(t.Context(), "a"), model.ErrNoClaim)
}

func TestTryHold_StampsTheLeaseAndRefusesBlankRows(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runTryHold_StampsTheLeaseAndRefusesBlankRows)
}

func runTryHold_StampsTheLeaseAndRefusesBlankRows(t *testing.T, database config.Database) {
	t.Helper()

	clk := newClock()
	s := openOn(t, database, t.TempDir(), project, clk)

	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))

	held, err := s.HeldRows(t.Context())
	require.NoError(t, err)
	require.Equal(t, []model.ClaimRow{{Item: "1", Holder: "a", LeaseEnds: clk.now.Add(model.ClaimLease)}}, held)

	var refusal *store.Error

	require.ErrorAs(t, s.TryHold(t.Context(), model.ClaimRow{Item: "", Holder: "a"}), &refusal)
	require.ErrorAs(t, s.TryHold(t.Context(), model.ClaimRow{Item: "2", Holder: ""}), &refusal)
}

func TestBeat_MovesEveryLeaseOfTheHolder(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runBeat_MovesEveryLeaseOfTheHolder)
}

func runBeat_MovesEveryLeaseOfTheHolder(t *testing.T, database config.Database) {
	t.Helper()

	clk := newClock()
	start := clk.now
	s := openOn(t, database, t.TempDir(), project, clk)

	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))
	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "2", Holder: "a"}))
	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "3", Holder: "b"}))

	clk.now = start.Add(4 * time.Minute)
	require.NoError(t, s.Beat(t.Context(), "a"))

	held, err := s.HeldRows(t.Context())
	require.NoError(t, err)
	require.Equal(t, []model.ClaimRow{
		{Item: "1", Holder: "a", LeaseEnds: clk.now.Add(model.ClaimLease)},
		{Item: "2", Holder: "a", LeaseEnds: clk.now.Add(model.ClaimLease)},
		{Item: "3", Holder: "b", LeaseEnds: start.Add(model.ClaimLease)},
	}, held)
}

func TestBeat_OfAnEmptyHolderIsNoClaim(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runBeat_OfAnEmptyHolderIsNoClaim)
}

func runBeat_OfAnEmptyHolderIsNoClaim(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir(), project, newClock())
	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))
	require.NoError(t, s.Free(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))

	require.ErrorIs(t, s.Beat(t.Context(), ""), model.ErrNoClaim)
}

func TestReclaim_FreesARowOnlyWhenItsLeaseEnded(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runReclaim_FreesARowOnlyWhenItsLeaseEnded)
}

func runReclaim_FreesARowOnlyWhenItsLeaseEnded(t *testing.T, database config.Database) {
	t.Helper()

	clk := newClock()
	start := clk.now
	s := openOn(t, database, t.TempDir(), project, clk)

	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "a"}))

	clk.now = start.Add(model.ClaimLease - time.Second)
	freed, err := s.Reclaim(t.Context(), "1")
	require.NoError(t, err)
	require.False(t, freed)

	clk.now = start.Add(model.ClaimLease)
	freed, err = s.Reclaim(t.Context(), "1")
	require.NoError(t, err)
	require.True(t, freed)

	freed, err = s.Reclaim(t.Context(), "1")
	require.NoError(t, err)
	require.False(t, freed, "a free row has no lease to reclaim")

	freed, err = s.Reclaim(t.Context(), "missing")
	require.NoError(t, err)
	require.False(t, freed)

	require.NoError(t, s.TryHold(t.Context(), model.ClaimRow{Item: "1", Holder: "b"}))

	held, err := s.HeldRows(t.Context())
	require.NoError(t, err)
	require.Equal(t, "b", held[0].Holder)
}

func TestFree_OfAMissingRowIsNotAnError(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runFree_OfAMissingRowIsNotAnError)
}

func runFree_OfAMissingRowIsNotAnError(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir(), project, newClock())
	require.NoError(t, s.Free(t.Context(), model.ClaimRow{Item: "missing", Holder: "a"}))
}

func TestTryHold_HasOneWinnerAcrossStores(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runTryHold_HasOneWinnerAcrossStores)
}

func runTryHold_HasOneWinnerAcrossStores(t *testing.T, database config.Database) {
	t.Helper()

	const contenders = 8

	dir, clk := t.TempDir(), newClock()
	stores := make([]*local.Store, contenders)

	for i := range stores {
		stores[i] = openOn(t, database, dir, project, clk)
	}

	var wg sync.WaitGroup

	errs := make([]error, contenders)

	for i, s := range stores {
		wg.Go(func() {
			errs[i] = s.TryHold(context.Background(), model.ClaimRow{Item: "1", Holder: "holder-" + strconv.Itoa(i)})
		})
	}

	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}

	held, err := stores[0].HeldRows(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 1)
}

func TestMethods_RefuseWhenTheTablesAreGone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := openOn(t, config.Database{}, dir, project, newClock())
	db := raw(t, dir)
	execRaw(t, db, "DROP TABLE claims")
	execRaw(t, db, "DROP TABLE items")

	ctx := t.Context()
	row := model.ClaimRow{Item: "1", Holder: "a"}

	require.Error(t, s.Add(ctx, "1", "A title", ""))
	require.Error(t, s.TryHold(ctx, row))
	require.Error(t, s.Beat(ctx, "a"))
	require.Error(t, s.Free(ctx, row))

	_, err := s.Reclaim(ctx, "1")
	require.Error(t, err)

	_, err = s.Item(ctx, "1")
	require.Error(t, err)

	_, err = s.ItemList(ctx, "")
	require.Error(t, err)

	_, err = s.HeldRows(ctx)
	require.Error(t, err)
}

func TestMethods_RefuseWhenAWriteFails(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := openOn(t, config.Database{}, dir, project, newClock())
	row := model.ClaimRow{Item: "1", Holder: "a"}
	require.NoError(t, s.TryHold(t.Context(), row))

	execRaw(t, raw(t, dir), "CREATE TRIGGER no_update BEFORE UPDATE ON claims BEGIN SELECT RAISE(ABORT, 'no update'); END")

	require.ErrorContains(t, s.Free(t.Context(), row), "no update")
	require.ErrorContains(t, s.TryHold(t.Context(), model.ClaimRow{Item: "2", Holder: "b"}), "no update")
}

func TestHeldRows_RefusesARowItCannotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := openOn(t, config.Database{}, dir, project, newClock())
	execRaw(t, raw(t, dir), "INSERT INTO claims(project, item, holder, lease_ends) VALUES ('alpha', '1', 'a', 'not a time')")

	_, err := s.HeldRows(t.Context())
	require.ErrorContains(t, err, "local store")
}

// version1File is a local.db of version 1, as v0.1.0-alpha.6 writes it, with two items and two comments that were added out of the order of their ids and keys.
const version1File = `
CREATE TABLE items (project TEXT NOT NULL, id TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, state TEXT NOT NULL, PRIMARY KEY (project, id));
CREATE TABLE claims (project TEXT NOT NULL, item TEXT NOT NULL, holder TEXT NOT NULL, lease_ends INTEGER NOT NULL, PRIMARY KEY (project, item));
CREATE TABLE item_keys (project TEXT NOT NULL, key TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY (project, key));
CREATE TABLE item_links (project TEXT NOT NULL, id TEXT NOT NULL, parent TEXT NOT NULL, PRIMARY KEY (project, id));
CREATE TABLE comments (project TEXT NOT NULL, item TEXT NOT NULL, key TEXT NOT NULL, text TEXT NOT NULL, PRIMARY KEY (project, item, key));
INSERT INTO items VALUES ('alpha', 'b', 'Filed first', '', 'open');
INSERT INTO items VALUES ('alpha', 'a', 'Filed second', '', 'open');
INSERT INTO comments VALUES ('alpha', 'b', 'z', 'first');
INSERT INTO comments VALUES ('alpha', 'b', 'a', 'second');
INSERT INTO claims VALUES ('alpha', 'b', 'h', 1);
INSERT INTO item_keys VALUES ('alpha', 'k1', 'b');
INSERT INTO item_links VALUES ('alpha', 'a', 'b');
PRAGMA user_version = 1;
`

// schemaOf returns the statements that made the tables of the file in dir, in the order of their names.
func schemaOf(t *testing.T, dir string) []string {
	t.Helper()

	rows, err := raw(t, dir).QueryContext(t.Context(), `SELECT sql FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	require.NoError(t, err)

	t.Cleanup(func() { _ = rows.Close() })

	var statements []string

	for rows.Next() {
		var statement string

		require.NoError(t, rows.Scan(&statement))

		statements = append(statements, statement)
	}

	require.NoError(t, rows.Err())

	return statements
}

func TestOpen_AnUpgradedFileHasTheTablesOfANewFile(t *testing.T) {
	t.Parallel()

	upgraded, fresh := t.TempDir(), t.TempDir()
	execRaw(t, raw(t, upgraded), version1File)
	openOn(t, config.Database{}, upgraded, project, newClock())
	openOn(t, config.Database{}, fresh, project, newClock())

	require.Equal(t, schemaOf(t, fresh), schemaOf(t, upgraded), "the upgrade makes every table from the statements of a new file, so no column keeps a default or an old type")
}

func TestOpen_AnOlderBuildThatHasTheFileOpenFailsOnEachInsertOfAnOrderedRowAfterTheUpgrade(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	older := raw(t, dir)
	execRaw(t, older, version1File)

	s := openOn(t, config.Database{}, dir, project, newClock())

	_, err := older.ExecContext(t.Context(), `INSERT INTO items (project, id, title, body, state) VALUES ('alpha', 'late', 'late', '', 'open') ON CONFLICT DO NOTHING RETURNING 1`)
	require.ErrorContains(t, err, "NOT NULL constraint failed: items.seq", "the insert of an item as v0.1.0-alpha.6 writes it fails, so it never lists first with seq 0")

	_, err = older.ExecContext(t.Context(), `INSERT OR IGNORE INTO comments (project, item, key, text) VALUES ('alpha', 'b', 'late', 'late')`)
	require.ErrorContains(t, err, "no such table: comments", "the insert of a comment as v0.1.0-alpha.6 writes it fails, where OR IGNORE would drop a NOT NULL failure")

	items, err := s.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 2, "no row of the older build is added")
}

func TestOpen_UpgradesAFileOfVersion1InPlaceAndKeepsTheOrderOfItsRows(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	execRaw(t, raw(t, dir), version1File)

	s := openOn(t, config.Database{}, dir, project, newClock())
	ctx := t.Context()
	require.NoError(t, s.Add(ctx, "0", "Filed third", ""))
	require.NoError(t, s.Comment(ctx, "b", "0", "third"))

	items, err := s.ItemList(ctx, "")
	require.NoError(t, err)

	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}

	require.Equal(t, []string{"b", "a", "0"}, ids, "the old items keep the order they were added in, and a new item comes after them")
	require.Equal(t, "b", items[1].Parent, "the parent link of the old file stays")

	keyed, created, err := s.Create(ctx, "k1", store.NewItem{Title: "Filed again"})
	require.NoError(t, err)
	require.Equal(t, "b false", keyed+" "+strconv.FormatBool(created), "the key of the old file still finds its item")

	comments, err := s.Comments(ctx, "b")
	require.NoError(t, err)
	require.Equal(t, []model.ItemComment{
		{Text: "first", Association: model.AssociationOwner, Engine: true},
		{Text: "second", Association: model.AssociationOwner, Engine: true},
		{Text: "third", Association: model.AssociationOwner, Engine: true},
	}, comments)

	held, err := s.HeldRows(ctx)
	require.NoError(t, err)
	require.Len(t, held, 1, "the claim row of the old file stays")

	var versions string

	require.NoError(t, raw(t, dir).QueryRowContext(ctx,
		`SELECT (SELECT version FROM beehest_schema WHERE store = 'local') || ' ' || (SELECT user_version FROM pragma_user_version)`).Scan(&versions))
	require.Equal(t, "2 2", versions, "the version row of the local store, and the same version in the SQLite header, which v0.1.0-alpha.6 refuses as a newer version")
}

// The local store keeps no assignee, so no person holds an item of it.
func TestItemList_NoPersonHoldsALocalItem(t *testing.T) {
	t.Parallel()

	s := openOn(t, config.Database{}, t.TempDir(), "alpha", newClock())
	require.NoError(t, s.Add(t.Context(), "a", "Work", ""))

	got, err := s.ItemList(t.Context(), "")

	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Empty(t, got[0].Assignee)
	require.Empty(t, got[0].HeldBy)
}

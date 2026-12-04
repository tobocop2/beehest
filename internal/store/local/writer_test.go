package local_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

var _ store.Writer = (*local.Store)(nil)

// probe reads the file behind the back of the store.
type probe struct {
	t  *testing.T
	db *sql.DB
}

func (p probe) count(query string, args ...any) int {
	p.t.Helper()

	var n int
	require.NoError(p.t, p.db.QueryRowContext(p.t.Context(), query, args...).Scan(&n))

	return n
}

func (p probe) Items() int { return p.count(`SELECT count(*) FROM item_keys`) }

func (p probe) Status(id string) store.Status {
	p.t.Helper()

	var state string
	require.NoError(p.t, p.db.QueryRowContext(p.t.Context(), `SELECT state FROM items WHERE id = $1`, id).Scan(&state))

	return store.Status(state)
}

func (p probe) Comments(id string) int {
	return p.count(`SELECT count(*) FROM item_comments WHERE item = $1`, id)
}

// newWriter opens a store on the database in a new folder, with a probe on the same database.
func newWriter(t *testing.T, database config.Database) (*local.Store, probe) {
	t.Helper()

	dir := t.TempDir()
	s := openOn(t, database, dir, project, newClock())

	return s, probe{t: t, db: rawOn(t, database, dir)}
}

func TestWriter_FollowsTheContract(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runWriter_FollowsTheContract)
}

func runWriter_FollowsTheContract(t *testing.T, database config.Database) {
	t.Helper()

	s, p := newWriter(t, database)
	storetest.CheckWriter(t, s, p)
}

func TestWriter_AFailedFileIsAnErrorEverywhere(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runWriter_AFailedFileIsAnErrorEverywhere)
}

func runWriter_AFailedFileIsAnErrorEverywhere(t *testing.T, database config.Database) {
	t.Helper()

	s, _ := newWriter(t, database)
	require.NoError(t, s.Close())
	storetest.CheckWriterFails(t, s)
}

func TestCreate_FilesAnOpenItemTheTrackerReads(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runCreate_FilesAnOpenItemTheTrackerReads)
}

func runCreate_FilesAnOpenItemTheTrackerReads(t *testing.T, database config.Database) {
	t.Helper()

	s, _ := newWriter(t, database)

	id, created, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan", Body: "the body", Parent: "epic"})
	require.NoError(t, err)
	assert.True(t, created)

	fields, err := s.Item(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": id, "title": "plan", "body": "the body", "severity": "P?"}, fields)

	items, err := s.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "epic", items[0].Parent)
	assert.False(t, items[0].Hold)
}

func TestSeverity_TheLocalStoreRefusesItPlainly(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSeverity_TheLocalStoreRefusesItPlainly)
}

func runSeverity_TheLocalStoreRefusesItPlainly(t *testing.T, database config.Database) {
	t.Helper()

	s, p := newWriter(t, database)

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan", Severity: "P1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keeps no severity")
	assert.Zero(t, p.count(`SELECT count(*) FROM items`), "a refused item is not filed")
}

func TestOperator_TheLocalStoreRefusesItPlainly(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOperator_TheLocalStoreRefusesItPlainly)
}

func runOperator_TheLocalStoreRefusesItPlainly(t *testing.T, database config.Database) {
	t.Helper()

	s, p := newWriter(t, database)

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan", Operator: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keeps no labels")
	assert.Zero(t, p.count(`SELECT count(*) FROM items`), "a refused item is not filed")
}

func TestAssignee_TheLocalStoreRefusesItPlainly(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runAssignee_TheLocalStoreRefusesItPlainly)
}

func runAssignee_TheLocalStoreRefusesItPlainly(t *testing.T, database config.Database) {
	t.Helper()

	s, p := newWriter(t, database)

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan", Assignee: "alice"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keeps no assignee")
	assert.Zero(t, p.count(`SELECT count(*) FROM items`), "a refused item is not filed")
}

func TestCreate_NumbersTheNewIdsPastTheIdsInUse(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runCreate_NumbersTheNewIdsPastTheIdsInUse)
}

func runCreate_NumbersTheNewIdsPastTheIdsInUse(t *testing.T, database config.Database) {
	t.Helper()

	s, _ := newWriter(t, database)
	require.NoError(t, s.Add(t.Context(), project+"-2", "taken", ""))

	id, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})
	require.NoError(t, err)
	assert.Equal(t, project+"-3", id, "one item makes the first try project-2, which is taken")
}

func TestCreate_RefusesAnEmptyTitleAndAnEmptyKey(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runCreate_RefusesAnEmptyTitleAndAnEmptyKey)
}

func runCreate_RefusesAnEmptyTitleAndAnEmptyKey(t *testing.T, database config.Database) {
	t.Helper()

	s, p := newWriter(t, database)

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{})
	require.Error(t, err)

	_, _, err = s.Create(t.Context(), "", store.NewItem{Title: "plan"})
	require.Error(t, err)
	assert.Zero(t, p.Items())
}

func TestCreate_TwoWritersWithOneKeyFileOneItem(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runCreate_TwoWritersWithOneKeyFileOneItem)
}

func runCreate_TwoWritersWithOneKeyFileOneItem(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()
	a, b := openOn(t, database, dir, project, newClock()), openOn(t, database, dir, project, newClock())
	ids := make(chan string, 2)

	for _, s := range []*local.Store{a, b} {
		go func() {
			id, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})
			assert.NoError(t, err)
			ids <- id
		}()
	}

	first, second := <-ids, <-ids
	assert.Equal(t, first, second)
	assert.Equal(t, 1, probe{t: t, db: rawOn(t, database, dir)}.Items())
}

func TestCreate_AFileThatCannotTakeARowIsAnErrorAndFilesNothing(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ damage, parent string }{
		"items table is gone":      {`DROP TABLE items`, ""},
		"item insert is refused":   {`CREATE TRIGGER no BEFORE INSERT ON items BEGIN SELECT RAISE(ABORT, 'no'); END`, ""},
		"key insert is refused":    {`CREATE TRIGGER no BEFORE INSERT ON item_keys BEGIN SELECT RAISE(ABORT, 'no'); END`, ""},
		"parent insert is refused": {`CREATE TRIGGER no BEFORE INSERT ON item_links BEGIN SELECT RAISE(ABORT, 'no'); END`, "epic"},
		"key table is gone":        {`DROP TABLE item_keys`, ""},
	} {
		s, p := newWriter(t, config.Database{})
		execRaw(t, p.db, tc.damage)

		_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan", Parent: tc.parent})
		require.Error(t, err, name)
	}

	s, p := newWriter(t, config.Database{})
	execRaw(t, p.db, `DROP TABLE items`)
	require.Error(t, s.Comment(t.Context(), "x", "k", "t"))
}

func TestCreate_ARefusedInsertRollsTheItemBack(t *testing.T) {
	t.Parallel()

	s, p := newWriter(t, config.Database{})
	execRaw(t, p.db, `CREATE TRIGGER no BEFORE INSERT ON item_keys BEGIN SELECT RAISE(ABORT, 'no'); END`)

	_, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})
	require.Error(t, err)
	assert.Zero(t, p.count(`SELECT count(*) FROM items`))
}

func TestSetStatus_AFileThatCannotBeWrittenIsAnError(t *testing.T) {
	t.Parallel()

	s, p := newWriter(t, config.Database{})
	execRaw(t, p.db, `DROP TABLE items`)
	require.Error(t, s.SetStatus(t.Context(), "x", store.StatusOpen))
}

func TestSetStatus_HoldShowsAsHeldInTheQueueAndClosedLeavesIt(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSetStatus_HoldShowsAsHeldInTheQueueAndClosedLeavesIt)
}

func runSetStatus_HoldShowsAsHeldInTheQueueAndClosedLeavesIt(t *testing.T, database config.Database) {
	t.Helper()

	s, _ := newWriter(t, database)
	id, _, err := s.Create(t.Context(), "run:a", store.NewItem{Title: "plan"})
	require.NoError(t, err)

	require.NoError(t, s.SetStatus(t.Context(), id, store.StatusHold))

	items, err := s.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.True(t, items[0].Hold)

	require.NoError(t, s.SetStatus(t.Context(), id, store.StatusClosed))

	items, err = s.ItemList(t.Context(), "")
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestSetStatus_AnItemTheProjectLacksIsARefusal(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSetStatus_AnItemTheProjectLacksIsARefusal)
}

func runSetStatus_AnItemTheProjectLacksIsARefusal(t *testing.T, database config.Database) {
	t.Helper()

	s, _ := newWriter(t, database)
	err := s.SetStatus(t.Context(), "nope", store.StatusClosed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no item nope")
}

func TestComment_AnItemTheProjectLacksIsARefusal(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runComment_AnItemTheProjectLacksIsARefusal)
}

func runComment_AnItemTheProjectLacksIsARefusal(t *testing.T, database config.Database) {
	t.Helper()

	s, _ := newWriter(t, database)
	err := s.Comment(t.Context(), "nope", "k", "text")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no item nope")
}

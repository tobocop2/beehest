package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const (
	testRun  = "item-1-r1"
	otherRun = "item-2-r1"
	chat     = "chat"
	news     = "news"
)

// openOn opens the store on the database and closes it when the test ends.
func openOn(t *testing.T, database config.Database, dir string) *Store {
	t.Helper()

	got, err := Open(t.Context(), database, dir)
	require.NoError(t, err)

	t.Cleanup(func() { _ = got.Close() })

	return got
}

// raw returns the open handle of the store.
func raw(t *testing.T, s *Store) *sql.DB {
	t.Helper()

	db, err := s.handle(t.Context())
	require.NoError(t, err)

	return db
}

// put stores a message whose envelope is its key as JSON.
func put(t *testing.T, s *Store, run, topic, key string) {
	t.Helper()

	require.NoError(t, s.Put(t.Context(), Message{Run: run, Topic: topic, Key: key, Envelope: json.RawMessage(`"` + key + `"`)}))
}

// keysOf returns the keys of the messages.
func keysOf(all []Message) []string {
	keys := make([]string, len(all))
	for i, one := range all {
		keys[i] = one.Key
	}

	return keys
}

func TestPut_AMessageKeepsItsFieldsAndASecondOneWithItsKeyStoresNothing(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runPut_AMessageKeepsItsFieldsAndASecondOneWithItsKeyStoresNothing)
}

func runPut_AMessageKeepsItsFieldsAndASecondOneWithItsKeyStoresNothing(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir())
	before := time.Now().Truncate(time.Millisecond)

	put(t, s, testRun, chat, "a")
	require.NoError(t, s.Put(t.Context(), Message{Run: testRun, Topic: chat, Key: "a", Envelope: json.RawMessage(`"other"`)}))
	put(t, s, otherRun, chat, "a")

	all, err := s.Topic(t.Context(), testRun, chat)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, Message{Run: testRun, Topic: chat, Key: "a", Envelope: json.RawMessage(`"a"`), Seq: all[0].Seq, Sent: all[0].Sent}, all[0])
	assert.Positive(t, all[0].Seq)
	assert.WithinRange(t, all[0].Sent, before, time.Now())

	other, err := s.Topic(t.Context(), otherRun, chat)
	require.NoError(t, err)
	assert.Len(t, other, 1, "a key belongs to one run")
}

func TestHas_FindsAMessageByItsRunAndKey(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runHas_FindsAMessageByItsRunAndKey)
}

func runHas_FindsAMessageByItsRunAndKey(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir())
	put(t, s, testRun, chat, "a")

	for _, one := range []struct {
		run, key string
		want     bool
	}{{testRun, "a", true}, {testRun, "b", false}, {otherRun, "a", false}} {
		found, err := s.Has(t.Context(), one.run, one.key)
		require.NoError(t, err)
		assert.Equal(t, one.want, found, "run %s key %s", one.run, one.key)
	}
}

func TestOldest_GivesTheMessagesOfTheTopicsInTheOrderOfTheSendAndSkipsTheTakenOnes(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOldest_GivesTheMessagesOfTheTopicsInTheOrderOfTheSendAndSkipsTheTakenOnes)
}

func runOldest_GivesTheMessagesOfTheTopicsInTheOrderOfTheSendAndSkipsTheTakenOnes(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir())
	put(t, s, testRun, "unheard", "z")
	put(t, s, testRun, news, "b")
	put(t, s, otherRun, chat, "x")
	put(t, s, testRun, chat, "a")

	taken := map[int64]bool{}

	for _, want := range []string{"b", "a"} {
		got, found, err := s.Oldest(t.Context(), testRun, []string{chat, news}, taken)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, want, got.Key)

		taken[got.Seq] = true
	}

	_, found, err := s.Oldest(t.Context(), testRun, []string{chat, news}, taken)
	require.NoError(t, err)
	assert.False(t, found, "every message of the topics is taken")
}

func TestOldest_ALowerNumberThatCommitsAfterAHigherOneIsStillFound(t *testing.T) {
	t.Parallel()

	s := openOn(t, storetest.NewPostgres(t), t.TempDir())

	slow, err := raw(t, s).BeginTx(t.Context(), nil)
	require.NoError(t, err)

	_, err = slow.ExecContext(t.Context(), insertMessage, testRun, "slow", chat, `"slow"`, 1)
	require.NoError(t, err)

	put(t, s, testRun, chat, "fast")

	fast, found, err := s.Oldest(t.Context(), testRun, []string{chat}, nil)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "fast", fast.Key)

	require.NoError(t, slow.Commit())

	late, found, err := s.Oldest(t.Context(), testRun, []string{chat}, map[int64]bool{fast.Seq: true})
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "slow", late.Key)
	assert.Less(t, late.Seq, fast.Seq, "the test needs a lower number that commits later")
}

func TestPut_ManyWritersOfTwoOpenStoresLoseNoMessageAndShareNoNumber(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runPut_ManyWritersOfTwoOpenStoresLoseNoMessageAndShareNoNumber)
}

func runPut_ManyWritersOfTwoOpenStoresLoseNoMessageAndShareNoNumber(t *testing.T, database config.Database) {
	t.Helper()

	const writers, each = 8, 25

	dir := t.TempDir()
	stores := []*Store{openOn(t, database, dir), openOn(t, database, dir)}
	errs := make(chan error, writers*each)

	var group sync.WaitGroup

	for w := range writers {
		group.Go(func() {
			for i := range each {
				errs <- stores[w%len(stores)].Put(t.Context(), Message{Run: testRun, Topic: chat, Key: fmt.Sprintf("%d-%d", w, i), Envelope: json.RawMessage(`1`)})
			}
		})
	}

	group.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	all, err := stores[0].Topic(t.Context(), testRun, chat)
	require.NoError(t, err)
	require.Len(t, all, writers*each)

	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i-1].Seq, all[i].Seq)
	}
}

func TestForget_DeletesTheMessagesOfTheRunsAndNoOther(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runForget_DeletesTheMessagesOfTheRunsAndNoOther)
}

func runForget_DeletesTheMessagesOfTheRunsAndNoOther(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir())
	put(t, s, testRun, chat, "a")
	put(t, s, otherRun, chat, "b")

	require.NoError(t, s.Forget(t.Context(), nil))
	require.NoError(t, s.Forget(t.Context(), []string{testRun, "item-9-r1"}))

	held, err := s.Runs(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, otherRun, held[0].Run)
}

func TestForgetHeld_AMessageThatCameAfterTheListStays(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runForgetHeld_AMessageThatCameAfterTheListStays)
}

func runForgetHeld_AMessageThatCameAfterTheListStays(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir())
	put(t, s, testRun, chat, "old")

	held, err := s.Runs(t.Context())
	require.NoError(t, err)

	put(t, s, testRun, chat, "new")
	require.NoError(t, s.ForgetHeld(t.Context(), held))

	left, err := s.Topic(t.Context(), testRun, chat)
	require.NoError(t, err)
	assert.Equal(t, []string{"new"}, keysOf(left))
}

func TestAt_MakesTheFileWithModeZeroSixHundredAtTheFirstUseAndOpensAgainAfterAClose(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := At(config.Database{}, dir)
	path := filepath.Join(dir, FileName)

	require.NoError(t, s.Close())
	require.NoFileExists(t, path)

	put(t, s, testRun, chat, "a")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, s.Close())

	all, err := s.Topic(t.Context(), testRun, chat)
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, keysOf(all))
	require.NoError(t, s.Close())
}

func TestOpen_APostgresAddressHoldsTheMessagesInTheSchemaBeehestAndMakesNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := openOn(t, storetest.NewPostgres(t), dir)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)

	var tables int

	require.NoError(t, raw(t, s).QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'beehest' AND table_name = 'messages'`).Scan(&tables))
	assert.Equal(t, 1, tables)
}

func TestStore_AFolderThatIsMissingFailsEachCall(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")

	_, err := Open(t.Context(), config.Database{}, missing)
	require.ErrorContains(t, err, "the inbox")

	for name, call := range callsOf(t.Context(), At(config.Database{}, missing)) {
		require.ErrorContains(t, call(), "the inbox", name)
	}
}

func TestStore_ACanceledCallFailsAndSaysWhatItDid(t *testing.T) {
	t.Parallel()

	s := openOn(t, config.Database{}, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for name, call := range callsOf(ctx, s) {
		require.ErrorIs(t, call(), context.Canceled, name)
	}
}

// Another process holds the lock of the schema, so the open of the store waits.
func TestStore_ACanceledCallEndsTheOpenThatItWaitsForAndTheNextCallOpensTheStore(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	lock, err := pool.Begin(t.Context())
	require.NoError(t, err)

	_, err = lock.Exec(t.Context(), `SELECT pg_advisory_xact_lock(4131304)`)
	require.NoError(t, err)

	s := At(database, t.TempDir())
	t.Cleanup(func() { _ = s.Close() })

	// The lock goes first: the close of the store waits for an open that waits for the lock.
	t.Cleanup(func() {
		if rollbackErr := lock.Rollback(context.WithoutCancel(t.Context())); !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			assert.NoError(t, rollbackErr)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), quiet)
	defer cancel()

	ended := make(chan error, 1)

	go func() { ended <- callsOf(ctx, s)["put"]() }()

	select {
	case err := <-ended:
		require.ErrorContains(t, err, "the inbox")
	case <-time.After(patience):
		t.Fatal("the open went on after the end of its caller")
	}

	require.NoError(t, lock.Rollback(t.Context()))
	require.NoError(t, callsOf(t.Context(), s)["put"]())
}

func TestReady_OpensTheStoreAndStoresNothing(t *testing.T) {
	t.Parallel()

	s := At(config.Database{}, t.TempDir())
	t.Cleanup(func() { _ = s.Close() })

	require.NoError(t, s.Ready(t.Context()))

	var count int

	require.NoError(t, raw(t, s).QueryRowContext(t.Context(), `SELECT count(*) FROM messages`).Scan(&count))
	assert.Zero(t, count)

	missing := At(config.Database{}, filepath.Join(t.TempDir(), "missing"))
	require.ErrorContains(t, missing.Ready(t.Context()), "the inbox")
}

func TestStore_ATableThatIsGoneFailsEachCallAndNamesTheRun(t *testing.T) {
	t.Parallel()

	s := openOn(t, config.Database{}, t.TempDir())
	_, err := raw(t, s).ExecContext(t.Context(), `DROP TABLE messages`)
	require.NoError(t, err)

	for name, call := range callsOf(t.Context(), s) {
		require.ErrorContains(t, call(), "messages", name)
	}
}

func TestTopic_ARowThatIsNoMessageFailsTheRead(t *testing.T) {
	t.Parallel()

	s := openOn(t, config.Database{}, t.TempDir())
	_, err := raw(t, s).ExecContext(t.Context(), `INSERT INTO messages (run, key, topic, envelope, seq, sent) VALUES ($1, 'a', 'chat', '1', 1, 'no time')`, testRun)
	require.NoError(t, err)

	_, err = s.Topic(t.Context(), testRun, chat)
	require.ErrorContains(t, err, "read the messages to run "+testRun)

	_, _, err = s.Oldest(t.Context(), testRun, []string{chat}, nil)
	require.ErrorContains(t, err, "read the messages to run "+testRun)
}

// callsOf returns one call of each function that reaches the database.
func callsOf(ctx context.Context, s *Store) map[string]func() error {
	return map[string]func() error{
		"put": func() error {
			return s.Put(ctx, Message{Run: testRun, Topic: chat, Key: "a", Envelope: json.RawMessage(`1`)})
		},
		"oldest": func() error { _, _, err := s.Oldest(ctx, testRun, []string{chat}, nil); return err },
		"topic":  func() error { _, err := s.Topic(ctx, testRun, chat); return err },
		"runs":   func() error { _, err := s.Runs(ctx); return err },
		"forget": func() error { return s.Forget(ctx, []string{testRun}) },
	}
}

func TestAt_AReadOfAFolderWithNoFileFindsNothingAndMakesNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := At(config.Database{}, dir)

	all, err := s.Topic(t.Context(), testRun, chat)
	require.NoError(t, err)
	assert.Empty(t, all)

	_, found, err := s.Oldest(t.Context(), testRun, []string{chat}, nil)
	require.NoError(t, err)
	assert.False(t, found)

	held, err := s.Runs(t.Context())
	require.NoError(t, err)
	assert.Empty(t, held)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

package inbox

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const (
	// patience is the most time that a test waits for something that must happen, and quiet the time in which nothing may happen.
	patience = 20 * time.Second
	quiet    = 300 * time.Millisecond
	fastBeat = 2 * time.Millisecond
)

// logText is a log that a test reads while the follower writes it.
type logText struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.text.Write(p)
}

func (l *logText) lines(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return strings.Count(l.text.String(), part)
}

// follow runs Follow until the returned stop, which waits for its end. The end of the test stops it too.
func follow(t *testing.T, s *Store, beat Beat) (*logText, func()) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	out, ended := &logText{}, make(chan struct{})

	go func() {
		defer close(ended)

		s.Follow(ctx, beat, slog.New(slog.NewTextHandler(out, nil)))
	}()

	stop := func() {
		cancel()

		select {
		case <-ended:
		case <-time.After(patience):
			require.FailNow(t, "the follower did not end")
		}
	}
	t.Cleanup(stop)

	return out, stop
}

// woken fails the test when no wake comes.
func woken(t *testing.T, wake <-chan struct{}) {
	t.Helper()

	select {
	case <-wake:
	case <-time.After(patience):
		require.FailNow(t, "the wait got no wake")
	}
}

// asleep fails the test when a wake comes.
func asleep(t *testing.T, wake <-chan struct{}) {
	t.Helper()

	select {
	case <-wake:
		require.FailNow(t, "the wait got a wake with no reason")
	case <-time.After(quiet):
	}
}

// waitFor is a wait of an hour for a message to a run on one of the topics.
func waitFor(run string, topics ...string) Wait {
	return Wait{Run: run, Topics: topics, Until: time.Now().Add(time.Hour)}
}

// subscribed registers a wait of an hour for the test run on the topic chat.
func subscribed(t *testing.T, s *Store) <-chan struct{} {
	t.Helper()

	wake, release := s.Subscribe(waitFor(testRun, chat))
	t.Cleanup(release)

	return wake
}

// listeners counts the connections that listen on the database of the store.
func listeners(t *testing.T, db *sql.DB) int {
	t.Helper()

	var count int

	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = $1`, listen).Scan(&count))

	return count
}

func TestSubscribe_AMessageBetweenTheSubscribeAndTheFirstReadLeavesAWake(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSubscribe_AMessageBetweenTheSubscribeAndTheFirstReadLeavesAWake)
}

func runSubscribe_AMessageBetweenTheSubscribeAndTheFirstReadLeavesAWake(t *testing.T, database config.Database) {
	t.Helper()

	s := openOn(t, database, t.TempDir())
	wake := subscribed(t, s)
	other, release := s.Subscribe(waitFor(testRun, news))

	defer release()

	put(t, s, testRun, chat, "a")
	put(t, s, testRun, chat, "b")

	assert.Len(t, wake, 1, "a send in the process wakes the wait before it returns, and two wakes are one")
	assert.Empty(t, other, "a wait for another topic sleeps on")

	_, found, err := s.Oldest(t.Context(), testRun, []string{chat}, nil)
	require.NoError(t, err)
	assert.True(t, found)
}

func TestSubscribe_AReleasedWaitLeavesNothing(t *testing.T) {
	t.Parallel()

	s := openOn(t, config.Database{}, t.TempDir())
	_, first := s.Subscribe(waitFor(testRun, chat, news))
	second, last := s.Subscribe(waitFor(testRun, chat))

	first()
	put(t, s, testRun, chat, "a")
	assert.Len(t, second, 1, "the other wait for the address stays")

	last()
	assert.Empty(t, s.waits.byAddress)
	assert.Empty(t, s.waits.open)
}

func TestFollow_ASendOfAnotherProcessWakesTheWaitForItAndNoOther(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runFollow_ASendOfAnotherProcessWakesTheWaitForItAndNoOther)
}

func runFollow_ASendOfAnotherProcessWakesTheWaitForItAndNoOther(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()
	engine, sender := openOn(t, database, dir), openOn(t, database, dir)
	wake := subscribed(t, engine)
	other, release := engine.Subscribe(waitFor(otherRun, chat))

	defer release()

	follow(t, engine, Beat{Every: fastBeat, Safety: time.Hour, Now: time.Now})

	if database.Postgres() {
		woken(t, wake) // the wake of every wait when the connection listens
		woken(t, other)
	}

	for _, key := range []string{"a", "b"} {
		put(t, sender, testRun, chat, key)
		woken(t, wake)
	}

	asleep(t, other)

	require.NoError(t, sender.Forget(t.Context(), []string{testRun}))
	put(t, sender, testRun, chat, "c")
	woken(t, wake)
}

func TestFollow_ALowerNumberThatCommitsLateWakesItsWait(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	s, sender := openOn(t, database, t.TempDir()), openOn(t, database, t.TempDir())
	wake := subscribed(t, s)
	follow(t, s, Beat{Every: time.Hour, Safety: time.Hour, Now: time.Now})
	woken(t, wake)

	slow, err := raw(t, sender).BeginTx(t.Context(), nil)
	require.NoError(t, err)

	_, err = slow.ExecContext(t.Context(), insertMessage, testRun, "slow", chat, `"slow"`, 1)
	require.NoError(t, err)

	put(t, sender, testRun, chat, "fast")
	woken(t, wake)
	asleep(t, wake)

	require.NoError(t, slow.Commit())
	woken(t, wake)

	all, err := s.Topic(t.Context(), testRun, chat)
	require.NoError(t, err)
	assert.Equal(t, []string{"slow", "fast"}, keysOf(all), "the test needs a lower number that commits later")
}

func TestFollow_AMessageSentWhileTheConnectionIsLostWakesItsWaitWhenItComesBack(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	s, sender := openOn(t, database, t.TempDir()), openOn(t, database, t.TempDir())
	db := raw(t, sender)
	wake := subscribed(t, s)
	out, _ := follow(t, s, Beat{Every: 3 * time.Second, Safety: time.Hour, Now: time.Now})
	woken(t, wake)

	_, err := db.ExecContext(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND query = $1`, listen)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return listeners(t, db) == 0 }, patience, time.Millisecond)

	put(t, sender, testRun, chat, "a")
	require.Zero(t, listeners(t, db), "the test needs a message that nobody heard")

	woken(t, wake)
	assert.Equal(t, 1, listeners(t, db))
	assert.Equal(t, 1, out.lines("lost the connection"))

	put(t, sender, testRun, chat, "b")
	woken(t, wake)
}

func TestFollow_AnAddressWithNoServerIsLoggedOnceAndNeverWithThePassword(t *testing.T) {
	t.Parallel()

	const password = "hunter2"

	dead := url.URL{Scheme: "postgres", User: url.UserPassword("user", password), Host: "127.0.0.1:1", Path: "/none"}
	database, err := config.ParseDatabase(dead.String())
	require.NoError(t, err)

	s := At(database, t.TempDir())
	out, stop := follow(t, s, Beat{Every: fastBeat, Safety: time.Hour, Now: time.Now})

	require.Eventually(t, func() bool { return out.lines("lost the connection") == 1 }, patience, time.Millisecond)
	time.Sleep(quiet)
	stop()

	assert.Equal(t, 1, out.lines("level="), "one line for one outage")
	assert.Zero(t, out.lines(password))
}

func TestFollow_AWaitWhoseTimeIsOverOnTheClockWakes(t *testing.T) {
	t.Parallel()

	s := openOn(t, config.Database{}, t.TempDir())
	began := time.Now()

	var asleepFor atomic.Int64

	follow(t, s, Beat{Every: fastBeat, Safety: time.Hour, Now: func() time.Time { return began.Add(time.Duration(asleepFor.Load())) }})

	wake := subscribed(t, s)
	asleep(t, wake)

	asleepFor.Store(int64(2 * time.Hour)) // the machine slept past the time of the wait
	woken(t, wake)
}

func TestFollow_NothingStaysAfterItEnds(t *testing.T) { //nolint:paralleltest // it stops the garbage collector of the process
	// The garbage collector closes a connection that nobody holds. So it does not run here, and a connection that Follow leaves open stays.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	database := storetest.NewPostgres(t)
	s := openOn(t, database, t.TempDir())
	wake := subscribed(t, s)
	out, stop := follow(t, s, Beat{Every: time.Hour, Safety: time.Hour, Now: time.Now})

	woken(t, wake)
	require.Equal(t, 1, listeners(t, raw(t, s)))

	stop() // returns only when Follow has returned, and Follow waits for its listener

	// The server drops a closed connection a moment after the client closes it, and later on a busy host.
	require.Eventually(t, func() bool { return listeners(t, raw(t, s)) == 0 }, patience, time.Millisecond, "Follow closes its connection before it returns")
	assert.Zero(t, out.lines("level="), "a stop is no outage")
}

func TestFollow_AFailedLookIsLoggedOnceAndTheNextOneFindsTheMessage(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s, sender := openOn(t, config.Database{}, dir), openOn(t, config.Database{}, dir)
	db := raw(t, sender)

	_, err := db.ExecContext(t.Context(), `ALTER TABLE messages RENAME TO away`)
	require.NoError(t, err)

	wake := subscribed(t, s)
	out, _ := follow(t, s, Beat{Every: fastBeat, Safety: time.Hour, Now: time.Now})

	require.Eventually(t, func() bool { return out.lines("cannot look for new messages") == 1 }, patience, time.Millisecond)
	asleep(t, wake)

	_, err = db.ExecContext(t.Context(), `ALTER TABLE away RENAME TO messages`)
	require.NoError(t, err)

	put(t, sender, testRun, chat, "a")
	woken(t, wake)
	assert.Equal(t, 1, out.lines("level="), "one line for one outage")
}

func TestFollow_TheReadsDoNotGrowWithTheOpenWaits(t *testing.T) {
	t.Parallel()

	const beats = 50

	// Each beat has one look for news, and one safety read when a wait is open.
	for open, reads := range map[int]int64{0: 1, 1: 2, 1000: 2} {
		s := At(config.Database{}, t.TempDir())
		looks := &atomic.Int64{}
		s.db = countingDB(t, looks)

		for i := range open {
			_, release := s.Subscribe(waitFor("item-"+strconv.Itoa(i)+"-r1", chat))
			defer release()
		}

		var beat atomic.Int64

		_, stop := follow(t, s, Beat{Every: fastBeat, Safety: time.Nanosecond, Now: func() time.Time {
			beat.Add(1)

			return time.Now()
		}})

		require.Eventually(t, func() bool { return beat.Load() >= beats }, patience, time.Millisecond)
		stop()

		assert.InDelta(t, reads*beat.Load(), looks.Load(), 2, "%d reads for each beat with %d waits; the stop can cut the last two", reads, open)
	}
}

func TestFollow_TheSafetyReadComesOnceInItsTimeAndNotAtEachBeat(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		const minutes = 10

		s := At(config.Database{}, t.TempDir())
		looks := &atomic.Int64{}
		s.db = countingDB(t, looks)

		_, release := s.Subscribe(waitFor(testRun, chat))
		defer release()

		_, stop := follow(t, s, Beat{Every: time.Second, Safety: time.Minute, Now: time.Now})

		time.Sleep(minutes*time.Minute + time.Second/2)
		stop()

		assert.Equal(t, int64(minutes*60+minutes), looks.Load(), "one look for news each second and one safety read each minute")
	})
}

// drop stores a message to the test run on the topic chat that tells no follower.
func drop(t *testing.T, s *Store) {
	t.Helper()

	db := raw(t, s)

	if s.database.Postgres() {
		_, err := db.ExecContext(t.Context(), `CREATE OR REPLACE FUNCTION take_messages_seq() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN NEW.seq := nextval(''messages_seq''); RETURN NEW; END'`)
		require.NoError(t, err)
	}

	// On SQLite the follower looks for numbers above 0.
	_, err := db.ExecContext(t.Context(), `INSERT INTO messages (run, key, topic, envelope, seq, sent) VALUES ($1, 'dropped', $2, '1', 0, 0)`, testRun, chat)
	require.NoError(t, err)
}

func TestFollow_ADroppedNoticeWakesTheWaitAtTheNextSafetyReadAndNoWaitThatTookTheMessage(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runFollow_ADroppedNoticeWakesTheWaitAtTheNextSafetyReadAndNoWaitThatTookTheMessage)
}

func runFollow_ADroppedNoticeWakesTheWaitAtTheNextSafetyReadAndNoWaitThatTookTheMessage(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()
	safe, late := openOn(t, database, dir), openOn(t, database, dir)
	wake, control := subscribed(t, safe), subscribed(t, late)

	follow(t, safe, Beat{Every: fastBeat, Safety: 50 * time.Millisecond, Now: time.Now})
	follow(t, late, Beat{Every: fastBeat, Safety: time.Hour, Now: time.Now})

	if database.Postgres() {
		woken(t, wake) // the wake of every wait when the connection listens
		woken(t, control)
	}

	asleep(t, wake)
	drop(t, safe)
	woken(t, wake)
	asleep(t, control)

	msg, found, err := safe.Oldest(t.Context(), testRun, []string{chat}, nil)
	require.NoError(t, err)
	require.True(t, found)

	taker := waitFor(testRun, chat)
	taker.Taken = map[int64]bool{msg.Seq: true}
	took, release := safe.Subscribe(taker)

	defer release()

	asleep(t, took)
}

// The connection that listens is outside the pool, with an address that can hold the settings of the pool.
func TestFollow_AnAddressWithTheSettingsOfAPoolListens(t *testing.T) {
	t.Parallel()

	plain := storetest.NewPostgres(t)
	address, err := url.Parse(plain.URL())
	require.NoError(t, err)

	query := address.Query()
	query.Set("pool_max_conns", "4")
	query.Set("pool_min_conns", "1")
	address.RawQuery = query.Encode()

	database, err := config.ParseDatabase(address.String())
	require.NoError(t, err)
	t.Cleanup(database.Close)

	s := openOn(t, database, t.TempDir())
	wake := subscribed(t, s)
	out, _ := follow(t, s, Beat{Every: time.Hour, Safety: time.Hour, Now: time.Now})

	woken(t, wake) // the wake of every wait when the connection listens
	assert.Zero(t, out.lines("level="))
}

func TestFollow_AnAddressWithABadSettingOfThePoolIsLoggedWithoutThePassword(t *testing.T) {
	t.Parallel()

	const password = "hunter2"

	bad := url.URL{Scheme: "postgres", User: url.UserPassword("user", password), Host: "127.0.0.1:1", Path: "/none", RawQuery: "pool_max_conns=many"}
	database, err := config.ParseDatabase(bad.String())
	require.NoError(t, err)

	s := At(database, t.TempDir())
	out, stop := follow(t, s, Beat{Every: fastBeat, Safety: time.Hour, Now: time.Now})

	require.Eventually(t, func() bool { return out.lines("lost the connection") == 1 }, patience, time.Millisecond)
	stop()

	assert.Regexp(t, "lost the connection[^\n]*pool_max_conns", out.text.String())
	assert.Zero(t, out.lines(password))
}

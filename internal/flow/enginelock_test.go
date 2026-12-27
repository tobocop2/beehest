package flow

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// lockHolder reads the process id of the session that holds the engine lock of the database, or 0.
const lockHolder = `SELECT coalesce(max(pid), 0) FROM pg_locks WHERE locktype = 'advisory' AND granted AND objid = 4131305 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`

// lineLog is a log that a test reads while the watch of a lock writes it.
type lineLog struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *lineLog) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.text.Write(line)
}

func (l *lineLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.text.String()
}

// lockOn takes the engine lock of the database as an engine does. giveUp 0 is the time of the product.
func lockOn(t *testing.T, database config.Database, giveUp time.Duration) (*engineLock, error) {
	t.Helper()

	return holdDatabase(t.Context(), database, giveUp, slog.New(slog.DiscardHandler), new(outage).over)
}

// heldLock takes the lock and gives it up when the test ends.
func heldLock(t *testing.T, database config.Database, giveUp time.Duration) *engineLock {
	t.Helper()

	lock, err := lockOn(t, database, giveUp)
	require.NoError(t, err)
	t.Cleanup(lock.release)

	return lock
}

// lockSession reads which session holds the engine lock now.
func lockSession(t *testing.T, database config.Database) int {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), database.URL())
	require.NoError(t, err)

	defer func() { _ = conn.Close(t.Context()) }()

	var pid int

	require.NoError(t, conn.QueryRow(t.Context(), lockHolder).Scan(&pid))

	return pid
}

// cable is a proxy in front of a Postgres server that a test cuts and joins, so that one engine loses the server and another does not.
type cable struct {
	target string

	mu     sync.Mutex
	cut    bool
	silent bool
	// delay is the time that each message takes one way, and passed counts the messages.
	delay  time.Duration
	passed int
	near   []net.Conn
	far    []net.Conn
}

// through returns the database as seen through a new cable.
func through(t *testing.T, database config.Database) (*cable, config.Database) {
	t.Helper()

	address, err := url.Parse(database.URL())
	require.NoError(t, err)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	c := &cable{target: address.Host}
	address.Host = listener.Addr().String()

	t.Cleanup(func() {
		_ = listener.Close()

		c.end()
	})

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go c.join(conn)
		}
	}()

	behind, err := config.ParseDatabase(address.String())
	require.NoError(t, err)
	t.Cleanup(behind.Close)

	return c, behind
}

// join connects one client with the server, or drops it while the cable is cut.
func (c *cable) join(near net.Conn) {
	far, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", c.target)
	if err != nil {
		_ = near.Close()

		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cut {
		_, _ = near.Close(), far.Close()

		return
	}

	c.near, c.far = append(c.near, near), append(c.far, far)

	go c.pump(far, near)
	go c.pump(near, far)
}

// pump copies one way. It drops what it reads while the cable is silent.
func (c *cable) pump(to, from net.Conn) {
	text := make([]byte, 32*1024)

	for {
		count, err := from.Read(text)
		if err != nil {
			return
		}

		c.mu.Lock()
		silent, delay := c.silent, c.delay
		c.mu.Unlock()

		if silent {
			continue
		}

		time.Sleep(delay)

		if _, err := to.Write(text[:count]); err != nil {
			return
		}

		c.mu.Lock()
		c.passed++
		c.mu.Unlock()
	}
}

// slow makes each message take the time one way.
func (c *cable) slow(delay time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.delay = delay
}

// count returns how many messages went through.
func (c *cable) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.passed
}

// drop ends every connection on the side of the engine and refuses new ones. The server keeps its side, as after a cut of the network.
func (c *cable) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.cut = true

	for _, conn := range c.near {
		_ = conn.Close()
	}
}

// hangUp ends the connections on the side of the server, which frees their locks.
func (c *cable) hangUp() {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, conn := range c.far {
		_ = conn.Close()
	}
}

// end drops both sides.
func (c *cable) end() {
	c.drop()
	c.hangUp()
}

// mend lets new connections through.
func (c *cable) mend() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.cut = false
}

// mute keeps the connections open and lets nothing through.
func (c *cable) mute() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.silent = true
}

func requireLost(t *testing.T, lock *engineLock) error {
	t.Helper()

	select {
	case <-lock.Lost():
		return lock.reason()
	case <-time.After(soonBound):
		require.Fail(t, "the engine still believes that it holds the database")

		return nil
	}
}

func TestEngineLock_AConnectionThatTheServerEndsIsReplacedAndTheLockIsHeldAgain(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	seen := &lineLog{}
	lock, err := holdDatabase(t.Context(), database, 0, slog.New(slog.NewTextHandler(seen, nil)), func() int { return 7 })
	require.NoError(t, err)
	t.Cleanup(lock.release)

	first := lockSession(t, database)
	require.NotZero(t, first)
	storetest.Exec(t, database, `SELECT pg_terminate_backend($1::int)`, first)

	soon(t, func() bool { return strings.Contains(seen.String(), "holds its lock again") }, "the engine says that the database is back")

	second := lockSession(t, database)
	assert.NotZero(t, second)
	assert.NotEqual(t, first, second)
	assert.Contains(t, seen.String(), "lines_held_back=7")
	require.NoError(t, lock.reason())

	_, err = lockOn(t, sameDatabase(t, database), 0)
	require.ErrorContains(t, err, "another engine holds this database at "+database.Host())
}

func TestEngineLock_ADatabaseThatAnotherEngineTookIsLostWithTheReason(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	first := heldLock(t, behind, 0)

	wire.end()
	soon(t, func() bool { return lockSession(t, database) == 0 }, "the server frees the lock")
	heldLock(t, sameDatabase(t, database), 0)
	wire.mend()

	err := requireLost(t, first)
	require.ErrorContains(t, err, "another engine took this database at "+behind.Host())
	assert.ErrorContains(t, err, "The open runs stay open")
}

func TestEngineLock_ADeadSessionOfTheSameEngineIsNoOtherEngine(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	lock := heldLock(t, behind, 0)
	dead := lockSession(t, database)

	wire.drop()
	require.Equal(t, dead, lockSession(t, database), "the server keeps the session after a cut of the network")
	wire.mend()

	soon(t, func() bool {
		now := lockSession(t, database)

		return now != 0 && now != dead
	}, "the engine ends its dead session and holds the lock again")
	require.NoError(t, lock.reason())
}

func TestEngineLock_AServerThatStaysAwayIsGivenUpWithTheHostAndNotThePassword(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	lock := heldLock(t, behind, 700*time.Millisecond)

	wire.end()

	err := requireLost(t, lock)
	require.ErrorContains(t, err, "lost its connection to the database at "+behind.Host()+" and could not take its lock again within 700ms of the last answer")
	assert.NotContains(t, err.Error(), behind.URL())
}

func TestEngineLock_AServerThatGoesSilentIsFoundByThePing(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	lock := heldLock(t, behind, 3*time.Second)

	wire.mute()

	err := requireLost(t, lock)
	require.ErrorContains(t, err, "could not take its lock again")
	assert.NotContains(t, err.Error(), "no answer came for 2s", "the 3 s since the last answer are over when the ping fails, so no new try begins")
}

func TestEngineLock_TheTimeToGiveUpStartsAtTheLastAnswer(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	conn, _, err := takeFirst(t.Context(), behind)
	require.NoError(t, err)
	t.Cleanup(func() { closeConn(t.Context(), conn) })

	began, before := time.Now(), wire.count()

	go func() {
		for wire.count() < before+2 && t.Context().Err() == nil {
			time.Sleep(pollEvery)
		}

		wire.mute()
	}()

	heard, err := listen(t.Context(), conn)
	require.Error(t, err)
	assert.GreaterOrEqual(t, heard.Sub(began), lockLook, "an answered ping starts the time again")
	assert.GreaterOrEqual(t, time.Since(heard), lockLook, "the ping with no answer does not")
}

func TestEngineLock_ATryEndsWhenTheServerIsSilent(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	wire.mute()

	_, err := (&engineLock{database: behind}).retake(t.Context())
	require.ErrorContains(t, err, "no answer came for 2s")
}

func TestEngineLock_ATryThatTheEndCutsIsNotTheReason(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	wire.mute()

	_, err := (&engineLock{database: behind}).again(t.Context(), time.Now().Add(100*time.Millisecond), errFake)
	require.ErrorIs(t, err, errFake)
}

func TestEngineLock_AnAddressThatDoesNotAnswerLeavesTimeForTheNextOne(t *testing.T) {
	t.Parallel()

	try, silence, cancel := untilSilent(t.Context())
	defer cancel()

	dial := hearing(func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}, silence)

	_, err := dial(try, "tcp", "127.0.0.1:1")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NoError(t, try.Err())
}

func TestEngineLock_AnEndedConnectionIsNoLockOfAnotherEngine(t *testing.T) {
	t.Parallel()

	conn, _, err := openSession(t.Context(), storetest.NewPostgres(t), nil)
	require.NoError(t, err)
	closeConn(t.Context(), conn)

	err = tryLock(t.Context(), conn)
	require.Error(t, err)
	assert.NotErrorIs(t, err, errLockTaken)
}

func TestEngineLock_EachQuestionTakesOneRoundTrip(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	conn, _, err := openSession(t.Context(), behind, nil)
	require.NoError(t, err)
	t.Cleanup(func() { closeConn(t.Context(), conn) })

	before := wire.count()

	require.NoError(t, tryLock(t.Context(), conn))
	assert.LessOrEqual(t, wire.count()-before, 4, "two questions and two answers")
}

func TestEngineLock_ASlowServerThatAnswersGivesTheLockBack(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	lock := heldLock(t, behind, 0)
	first := lockSession(t, database)

	wire.slow(300 * time.Millisecond)
	storetest.Exec(t, database, `SELECT pg_terminate_backend($1::int)`, first)

	soon(t, func() bool {
		now := lockSession(t, database)

		return now != 0 && now != first
	}, "the engine holds the lock again, although one try takes longer than lockAnswer")
	require.NoError(t, lock.reason())
	assert.True(t, answers(t.Context(), behind))
}

func TestEngineLock_TheServerFreesTheLockOfADeadMachineAfterTheEngineGaveUp(t *testing.T) {
	t.Parallel()

	const limits = `SELECT current_setting('tcp_keepalives_idle')::int + current_setting('tcp_keepalives_interval')::int * current_setting('tcp_keepalives_count')::int, ` +
		`current_setting('tcp_user_timeout')::int, version() LIKE '%linux%'`

	database := storetest.NewPostgres(t)

	for name, take := range map[string]func() (*pgx.Conn, error){
		"at the start": func() (*pgx.Conn, error) {
			conn, _, err := takeFirst(t.Context(), database)

			return conn, err
		},
		"after a loss": func() (*pgx.Conn, error) { return (&engineLock{database: database}).retake(t.Context()) },
	} {
		conn, err := take()
		require.NoError(t, err, name)

		var (
			seconds, milliseconds int
			linux                 bool
		)

		require.NoError(t, conn.QueryRow(t.Context(), limits).Scan(&seconds, &milliseconds, &linux))
		closeConn(t.Context(), conn)

		dead := time.Duration(seconds) * time.Second
		assert.Equal(t, 90*time.Second, dead, name)
		assert.Greater(t, dead, lockGiveUp+30*time.Second, "the engine has the rest of the time to end its agents")

		if linux {
			assert.Equal(t, dead, time.Duration(milliseconds)*time.Millisecond, name)
		}

		soon(t, func() bool { return lockSession(t, database) == 0 }, "the server frees the lock")
	}
}

func TestEngineLock_ASecondCutOfTheSameEngineIsNoOtherEngine(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	lock := heldLock(t, behind, 0)

	for range 2 {
		dead := lockSession(t, database)

		wire.drop()
		require.Equal(t, dead, lockSession(t, database), "the server keeps the session after a cut of the network")
		wire.mend()

		soon(t, func() bool {
			now := lockSession(t, database)

			return now != 0 && now != dead
		}, "the engine ends its dead session and holds the lock again")
		require.NoError(t, lock.reason())
	}
}

func TestEngineLock_AnAddressThatTheDriverRefusesIsNamedByItsHostAndNotThePassword(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase("postgres://beehest:" + deadWord + "@nowhere.invalid/x?sslmode=wrong")
	require.NoError(t, err)

	_, err = lockOn(t, database, 0)
	require.ErrorContains(t, err, "nowhere.invalid")
	assert.NotContains(t, err.Error(), deadWord)
}

func TestEngineLock_AReleaseEndsTheTriesToTakeTheLockAgain(t *testing.T) {
	t.Parallel()

	seen := &lineLog{}
	wire, behind := through(t, storetest.NewPostgres(t))
	lock, err := holdDatabase(t.Context(), behind, 0, slog.New(slog.NewTextHandler(seen, nil)), new(outage).over)
	require.NoError(t, err)

	wire.end()
	soon(t, func() bool { return strings.Contains(seen.String(), "takes the lock again") }, "the engine saw the end of its connection")

	began := time.Now()

	lock.release()
	assert.Less(t, time.Since(began), soonBound, "the tries go on for lockGiveUp, 45 s, without the release")
	require.NoError(t, lock.reason(), "a release is no loss")
}

// engineBehind opens and launches an engine that reaches its database through a cable, and starts a run on it whose agent works until the engine ends it.
func engineBehind(t *testing.T, giveUp time.Duration) (*harness, *Engine, *cable, *lineLog) {
	t.Helper()

	h := newHarness(t)
	h.opts.Database = storetest.NewPostgres(t)
	h.fresh(t)
	h.flowIs(t, waitFlow)
	h.agents.hangAt = 1

	said := &lineLog{}
	opts := h.opts
	opts.Progress = said

	wire, behind := through(t, h.opts.Database)
	opts.Database = behind
	h.giveUp = giveUp

	engine, err := NewEngine(t.Context(), opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() {
		t.Log("the stop at the end gave", engine.Shutdown(context.WithoutCancel(t.Context())))
	})

	runInBackground(engine, testItem)
	soon(t, func() bool { return h.agents.running() == 1 }, "the agent of the run works")

	return h, engine, wire, said
}

func TestShutdown_AServerThatRefusesAConnectionAnswersAndOneThatIsAwayDoesNot(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))

	assert.True(t, answers(t.Context(), behind))
	assert.True(t, answers(t.Context(), behind.Named("no_such_database")), "the server refuses the connection, so it answers")

	wire.end()
	assert.False(t, answers(t.Context(), behind))

	nobody, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)
	assert.False(t, answers(t.Context(), nobody))
}

func TestShutdown_TheEngineHoldsTheDatabaseUntilItsWorkHasEnded(t *testing.T) {
	t.Parallel()

	h, engine, _, _ := engineBehind(t, 0)

	engine.callers.Add(1)

	workEnds := sync.OnceFunc(engine.callers.Done)
	t.Cleanup(workEnds)

	stopped := inBackground(func() { assert.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

	<-engine.ctx.Done()
	soon(t, func() bool { return h.agents.running() == 0 }, "the agent ended")
	assert.NotZero(t, lockSession(t, h.opts.Database), "no other engine can start before the work of this one has ended")

	workEnds()
	<-stopped
	soon(t, func() bool { return lockSession(t, h.opts.Database) == 0 }, "the stop gives the lock up")
}

func TestShutdown_ADatabaseThatDoesNotAnswerIsLeftAfterAShortTimeAndTheOutputSaysThatTheRunsStayOpen(t *testing.T) {
	t.Parallel()

	h, engine, wire, said := engineBehind(t, 0)

	wire.end()

	began := time.Now()

	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Less(t, time.Since(began), soonBound, "the stop does not wait for each worker in turn")
	assert.Contains(t, said.String(), "The open runs stay open")
	assert.Zero(t, h.agents.running(), "the agent ended with the engine")
}

func TestShutdown_AnEngineWhoseDatabaseAnotherEngineTookReturnsTheReasonAndItsNextStartResumesTheRun(t *testing.T) {
	t.Parallel()

	h, first, wire, said := engineBehind(t, 0)

	wire.end()
	soon(t, func() bool { return lockSession(t, h.opts.Database) == 0 }, "the server frees the lock")

	other := h.opts
	other.StateDir = t.TempDir() + "/state"
	other.Database = sameDatabase(t, h.opts.Database)
	second, err := NewEngine(t.Context(), other, h.deps())
	require.NoError(t, err)
	wire.mend()

	select {
	case <-first.Lost():
	case <-time.After(soonBound):
		require.Fail(t, "the first engine still believes that it holds the database")
	}

	require.ErrorContains(t, first.Shutdown(t.Context()), "another engine took this database")
	assert.NotContains(t, said.String(), "the database does not answer", "the database answers, and another engine has it")
	assert.Zero(t, h.agents.running(), "the agent of the first engine ended")

	require.NoError(t, second.holder.reason())
	require.NoError(t, second.Shutdown(t.Context()))

	h.takeover = time.Second
	h.opts.Database = sameDatabase(t, h.opts.Database)
	next, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, next.Shutdown(context.WithoutCancel(t.Context()))) })

	began := time.Now()

	require.NoError(t, next.Launch())
	assert.GreaterOrEqual(t, time.Since(began), h.takeover, "the launch gives an engine that lost the database time to end its agents")
	assert.Len(t, next.openAtLaunch, 1, "the run of the first engine stayed open")
	soon(t, func() bool { return len(h.agents.seen()) == 2 }, "the next engine on the state folder starts the agent of the run again")
}

func TestLaunch_AnEngineThatLosesItsDatabaseBeforeItResumesTheRunsStartsNone(t *testing.T) {
	t.Parallel()

	engine := &Engine{holder: &engineLock{lost: make(chan struct{}), why: errFake}, openAtLaunch: map[string]bool{"run": true}, deps: Deps{Clock: clock{Takeover: time.Hour}}}
	close(engine.holder.lost)

	require.ErrorIs(t, engine.launchAndSchedule(), errLostAtLaunch)
	require.ErrorIs(t, engine.holder.reason(), errFake, "the stop gives the reason")
}

func TestLaunch_AnEngineOnPostgresWaitsBeforeItResumesOpenRunsOnly(t *testing.T) {
	t.Parallel()

	const wait = 50 * time.Millisecond

	engine := &Engine{holder: &engineLock{lost: make(chan struct{})}, deps: Deps{Clock: clock{Takeover: time.Hour}}}

	assert.Equal(t, 5*time.Second, takeoverWait, "docs/serve.md names this time")
	require.NoError(t, engine.awaitTakeover(), "with no open run there is nothing to wait for")

	engine.openAtLaunch = map[string]bool{"run": true}
	engine.deps.Clock.Takeover = wait
	began := time.Now()

	require.NoError(t, engine.awaitTakeover())
	assert.GreaterOrEqual(t, time.Since(began), wait)

	engine.holder = nil
	engine.deps.Clock.Takeover = time.Hour

	require.NoError(t, engine.awaitTakeover(), "SQLite has no wait")
}

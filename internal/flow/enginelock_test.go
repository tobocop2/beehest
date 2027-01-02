package flow

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/proc"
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
	// deaf loses only what the server sends, and lame only what the engine sends.
	deaf, lame bool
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

	go c.pump(far, near, &c.lame)
	go c.pump(near, far, &c.deaf)
}

// pump copies one way. It drops what it reads while the cable is silent.
func (c *cable) pump(to, from net.Conn, lost *bool) {
	text := make([]byte, 32*1024)

	for {
		count, err := from.Read(text)
		if err != nil {
			c.passEnd(to)

			return
		}

		c.mu.Lock()
		silent, delay := c.silent || *lost, c.delay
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

// passEnd tells the other side that a connection ended, unless the cable is cut or silent.
func (c *cable) passEnd(to net.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.cut && !c.silent {
		_ = to.Close()
	}
}

// loseAnswers lets only the messages of the engine through, the end of a connection too.
func (c *cable) loseAnswers() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.deaf = true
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

func TestEngineLock_AServerThatStaysAwayIsGivenUpWithTheHostAndNotThePassword(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	// Several looks fail in this time, and none of them starts it again.
	lock := heldLock(t, behind, 2500*time.Millisecond)

	wire.end()

	err := requireLost(t, lock)
	require.ErrorContains(t, err, "lost its connection to the database at "+behind.Host()+" and got no answer for 2.5s")
	assert.NotContains(t, err.Error(), behind.URL())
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
	soon(t, func() bool { return strings.Contains(seen.String(), "the database does not answer") }, "the engine saw that the server is away")

	began := time.Now()

	lock.release()
	assert.Less(t, time.Since(began), soonBound, "the looks go on for lockGiveUp, 75 s, without the release")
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

	require.ErrorIs(t, engine.Shutdown(t.Context()), errLeft, "a worker still waits for the database")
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

	assert.Equal(t, 8*time.Second, takeoverWait, "docs/serve.md and docs/design/durable-loop.md name this time")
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

func TestEngineLock_NoLimitOfTheEngineFreesTheLockWhileTheAnswersAreLost(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	lock := heldLock(t, behind, 4*time.Second)
	first := lockSession(t, database)

	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 2 }, "the engine has a second connection that asks")
	wire.loseAnswers()

	require.ErrorContains(t, requireLost(t, lock), "the server gave no answer")
	assert.Equal(t, first, lockSession(t, database), "the engine holds the lock until its agents have ended, although it gave up")

	lock.release()
	soon(t, func() bool { return lockSession(t, database) == 0 }, "the release frees the lock")
}

func TestEngineLock_ACutThatEndsKeepsTheSessionOfTheLock(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	lock := heldLock(t, behind, 0)
	first := lockSession(t, database)

	for range 2 {
		wire.drop()
		soon(t, lock.away.Load, "the engine sees that the server is away")
		wire.mend()
		soon(t, func() bool { return !lock.away.Load() }, "the engine sees the server again")
		require.NoError(t, lock.reason(), "the lock of its own session is not the lock of another engine")
		require.Equal(t, first, lockSession(t, database))
	}
}

func TestEngineLock_ASlowServerThatAnswersKeepsTheLock(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	wire, behind := through(t, database)
	lock := heldLock(t, behind, 0)
	first := lockSession(t, database)

	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 2 }, "the engine has a second connection that asks")
	wire.slow(1100 * time.Millisecond)

	before := wire.count()
	soon(t, func() bool { return wire.count() >= before+6 }, "three looks end")
	assert.False(t, lock.away.Load())
	assert.True(t, lock.tooFar(), "a stop would take minutes on this link")
	assert.Equal(t, first, lockSession(t, database))
}

func TestEngineLock_TheClocksHaveTheirOrder(t *testing.T) {
	t.Parallel()

	const limits = `SELECT current_setting('tcp_keepalives_idle')::int, current_setting('tcp_keepalives_interval')::int * current_setting('tcp_keepalives_count')::int, ` +
		`current_setting('tcp_user_timeout')::int, version() LIKE '%linux%'`

	lock := &engineLock{database: storetest.NewPostgres(t), name: "beehest-lock-order"}
	require.NoError(t, lock.connect(t.Context(), 0))
	t.Cleanup(func() { lock.hangUp(t.Context()) })

	var (
		idle, probes, unanswered int
		linux                    bool
	)

	require.NoError(t, lock.look.QueryRow(t.Context(), limits).Scan(&idle, &probes, &unanswered, &linux))

	// The last sign of life came up to idle before the cut, and the server counts from it.
	assert.GreaterOrEqual(t, time.Duration(probes)*time.Second, lockGiveUp+proc.KillLimit, "the agents have ended when the server frees the lock")

	if linux {
		assert.GreaterOrEqual(t, time.Duration(unanswered)*time.Millisecond-time.Duration(idle)*time.Second, lockGiveUp+proc.KillLimit)
	}

	assert.Greater(t, takeoverWait, lookPause+proc.KillLimit, "an engine that lost the lock sees it and ends its agents before the next one resumes the runs")
	assert.Greater(t, lockGiveUp, 2*lookConnect, "a look at a dead address leaves time for the next one")
}

// sessionsOf counts the sessions of one engine for its lock.
func sessionsOf(t *testing.T, database config.Database, name string) int {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), database.URL())
	require.NoError(t, err)

	defer func() { _ = conn.Close(t.Context()) }()

	var count int

	require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, name).Scan(&count))

	return count
}

func TestEngineLock_ARefusedStartLeavesNoSession(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	heldLock(t, database, 0)

	refused := &engineLock{database: sameDatabase(t, database), name: "beehest-lock-refused"}
	require.ErrorContains(t, refused.takeFirst(t.Context()), "another engine holds this database")
	soon(t, func() bool { return sessionsOf(t, database, refused.name) == 0 }, "the refused start closes its connection")
}

func TestEngineLock_ALookThatFailsLeavesNoSession(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	holder := heldLock(t, database, 0)

	other := &engineLock{database: sameDatabase(t, database), name: "beehest-lock-other"}
	require.ErrorIs(t, other.check(t.Context(), time.Now().Add(soonBound)), errLockTaken)
	assert.Nil(t, other.look)
	soon(t, func() bool { return sessionsOf(t, database, other.name) == 0 }, "the look closes its connection")
	require.NoError(t, holder.reason())
}

func TestEngineLock_ALookThatFailsLeavesTheSessionOfTheLockAlone(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	lock := heldLock(t, database, 0)
	first := lockSession(t, database)

	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 2 }, "the engine has a second connection that asks")

	conn, err := pgx.Connect(t.Context(), database.URL())
	require.NoError(t, err)

	defer func() { _ = conn.Close(context.WithoutCancel(t.Context())) }()

	_, err = conn.Exec(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = $1 AND pid <> $2`, lock.name, first)
	require.NoError(t, err)

	soon(t, lock.away.Load, "the look fails")
	soon(t, func() bool { return !lock.away.Load() }, "the next look gets an answer")
	assert.Equal(t, first, lockSession(t, database), "a look that fails does not free the lock")
}

func TestEngineLock_TheTimeToGiveUpCutsALook(t *testing.T) {
	t.Parallel()

	lock := &engineLock{database: storetest.NewPostgres(t), name: "beehest-lock-late"}
	require.ErrorIs(t, lock.check(t.Context(), time.Now()), errNoAnswer)
	assert.Nil(t, lock.look)
}

func TestEngineLock_AReleaseEndsBothSessionsAndTheNextStartFindsTheLockFree(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	lock, err := lockOn(t, database, 0)
	require.NoError(t, err)
	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 2 }, "the engine has a second connection that asks")
	// A look that the release cuts closes its connection by itself, so the release comes between two looks.
	soon(t, func() bool { return lock.trip.Load() > 0 }, "the first look has its answer")

	lock.release()
	assert.Zero(t, lockSession(t, database), "the release waits for the end of the session of the lock")
	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 0 }, "both sessions end")
}

func TestEngineLock_AReleaseWaitsForTheServerToEndTheSession(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		near, far := net.Pipe()
		held := watched(near)

		var (
			over    atomic.Bool
			goodbye error
		)

		served := inBackground(func() {
			_, goodbye = io.ReadFull(far, make([]byte, 5))

			time.Sleep(lockBye / 2)
			over.Store(true)

			_ = far.Close()
		})

		held.leave()

		waited := over.Load()

		<-served
		require.NoError(t, goodbye, "the release says goodbye to the server")
		assert.True(t, waited, "the server ended the session before the release returned")
	})
}

func TestEngineLock_AReleaseCutsALookThatWaits(t *testing.T) {
	t.Parallel()

	wire, behind := through(t, storetest.NewPostgres(t))
	lock, err := lockOn(t, behind, 0)
	require.NoError(t, err)

	wire.mute()
	time.Sleep(2 * lookPause)

	released := inBackground(lock.release)

	select {
	case <-released:
	case <-time.After(lookAnswer / 2):
		require.Fail(t, "the release waits for the look")
	}

	require.NoError(t, lock.reason(), "a release is no loss")
}

func TestEngineLock_ALockOfAnotherSessionOfThisEngineIsHeld(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	lock := heldLock(t, database, 0)

	same := &engineLock{database: sameDatabase(t, database), name: lock.name}
	require.NoError(t, same.check(t.Context(), time.Now().Add(soonBound)), "an answer that was lost can leave the lock on a session that the engine closed")
	same.hangUp(t.Context())
}

func TestEngineLock_ThisMachineHasNoClockOnTheConnectionOfTheLock(t *testing.T) {
	t.Parallel()

	lock := heldLock(t, storetest.NewPostgres(t), 0)
	conn, ok := lock.hold.conn.(*net.TCPConn)
	require.True(t, ok)

	raw, err := conn.SyscallConn()
	require.NoError(t, err)

	alive := -1

	require.NoError(t, raw.Control(func(fd uintptr) {
		alive, err = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_KEEPALIVE)
	}))
	require.NoError(t, err)
	assert.Zero(t, alive, "a keepalive of this machine would free the lock while the agents work")
}

func TestShutdown_AnEngineThatLostItsDatabaseWaitsForNoAnswer(t *testing.T) {
	t.Parallel()

	engine := &Engine{holder: &engineLock{lost: make(chan struct{}), why: errFake}}
	close(engine.holder.lost)

	select {
	case <-engine.databaseGone(t.Context()):
	case <-time.After(soonBound):
		require.Fail(t, "the stop waits for a database that another engine has")
	}
}

func TestOutageLog_TheEndOfAnOutageForgetsItsErrors(t *testing.T) {
	t.Parallel()

	seen, now := &outage{}, time.Now()

	for range 3 {
		seen.pass("refused", now)
	}

	assert.Equal(t, 2, seen.over())

	since, written := seen.pass("refused", now)
	assert.True(t, written, "the first error of the next outage is written in full")
	assert.Zero(t, since)
	assert.Zero(t, seen.over())
}

func TestEngineLock_AnAnswerStartsTheTimeToGiveUpAgain(t *testing.T) {
	t.Parallel()

	lock := heldLock(t, storetest.NewPostgres(t), 3*time.Second)

	select {
	case <-lock.Lost():
		require.Fail(t, "an engine whose looks are answered gave up", lock.reason())
	case <-time.After(5 * time.Second):
	}
}

func TestEngineLock_TheEndOfTheSessionIsSeenAtOnce(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		near, far := net.Pipe()
		lock := &engineLock{hold: watched(near)}

		require.NoError(t, far.Close())
		<-lock.hold.ended

		began := time.Now()

		require.True(t, lock.pause(t.Context()))
		assert.Zero(t, time.Since(began), "the look comes at once")
		require.True(t, lock.pause(t.Context()))
		assert.Equal(t, lookPause, time.Since(began), "the next look waits for the pause again")
	})
}

// refuseNew makes the server refuse each new connection to the database, and ends the connection of the lock that asks. The session of the lock stays. It returns what lets new connections in again.
func refuseNew(t *testing.T, database config.Database, lock *engineLock) func() {
	t.Helper()

	setup, err := pgx.ParseConfig(database.URL())
	require.NoError(t, err)

	// The server refuses this change from a session of the database itself.
	conn, err := pgx.Connect(t.Context(), database.Named("postgres").URL())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(t.Context())) })

	run := func(statement string, args ...any) {
		_, err := conn.Exec(context.WithoutCancel(t.Context()), statement, args...)
		require.NoError(t, err)
	}
	allow := func(yes string) {
		run(`ALTER DATABASE ` + pgx.Identifier{setup.Database}.Sanitize() + ` ALLOW_CONNECTIONS ` + yes)
	}

	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 2 }, "the engine has a second connection that asks")
	allow("false")
	run(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = $1 AND pid NOT IN (SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND objid = 4131305)`, lock.name)

	return func() { allow("true") }
}

func TestEngineLock_AServerThatRefusesTheConnectionThatAsksTakesNoLock(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	lock := heldLock(t, database, 4*time.Second)
	first := lockSession(t, database)
	allowed := refuseNew(t, database, lock)

	select {
	case <-lock.Lost():
		require.Fail(t, "the engine gave up while its lock was held and the server answered", lock.reason())
	case <-time.After(8 * time.Second):
	}

	allowed()
	soon(t, func() bool { return sessionsOf(t, database, lock.name) == 2 }, "the engine asks again")
	assert.Equal(t, first, lockSession(t, database))
	require.NoError(t, lock.reason())
}

func TestEngineLock_AServerThatEndedTheSessionAndRefusesTheEngineIsGivenUp(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	lock := heldLock(t, database, 2*time.Second)
	refuseNew(t, database, lock)
	lock.hold.close()

	require.ErrorContains(t, requireLost(t, lock), "got no answer")
}

func TestShutdown_ADatabaseThatAnswersTooLateIsLeft(t *testing.T) {
	t.Parallel()

	engine := &Engine{holder: &engineLock{lost: make(chan struct{})}}
	assert.False(t, engine.holder.tooFar(), "a stop waits for a database that answers in time")
	engine.holder.trip.Store(int64(stopTrip + 1))

	select {
	case <-engine.databaseGone(t.Context()):
	case <-time.After(soonBound):
		require.Fail(t, "the stop waits for a database that it cannot use")
	}
}

func TestEngineLock_AnAddressWithABadSettingOfThePoolIsNamedByItsHostAndNotThePassword(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase("postgres://beehest:" + deadWord + "@nowhere.invalid/x?pool_max_conns=many")
	require.NoError(t, err)

	_, err = lockOn(t, database, 0)
	require.ErrorContains(t, err, "cannot reach the database at nowhere.invalid")
	require.ErrorContains(t, err, "pool_max_conns")
	assert.NotContains(t, err.Error(), deadWord)
}

// goneSession is a lock of a database that needs no server. release calls release first, which is its first act.
func goneSession(t *testing.T, release func()) *engineLock {
	t.Helper()

	near, far := net.Pipe()
	require.NoError(t, far.Close())

	done := make(chan struct{})
	close(done)

	return &engineLock{lost: make(chan struct{}), done: done, stop: release, hold: watched(near)}
}

// An engine that got the state folder while the database was still locked would be refused for the database.
func TestShutdown_TheDatabaseIsFreedWhileTheStateFolderIsStillLocked(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	folder, err := holdEngine(dir)
	require.NoError(t, err)

	released, locked := false, false
	engine := &Engine{lock: folder, holder: goneSession(t, func() {
		released = true
		locked, err = engineRuns(dir, nil)
		require.NoError(t, err)
	})}
	quiet := make(chan struct{})
	close(quiet)

	require.NoError(t, engine.freeLocks(quiet))
	assert.True(t, released)
	assert.True(t, locked, "the state folder was free before the database")

	running, err := engineRuns(dir, nil)
	require.NoError(t, err)
	assert.False(t, running)
}

// A signal can end the stop after a failed launch, so the error of the launch names why the database was lost. The stop does not say it a second time.
func TestLaunch_TheErrorOfALaunchThatLostItsDatabaseNamesTheReason(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.fresh(t)

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)

	engine.holder = goneSession(t, func() {})
	engine.holder.why = errFake
	close(engine.holder.lost)
	engine.openAtLaunch = map[string]bool{"run": true}

	err = engine.launchAndSchedule()
	require.ErrorIs(t, err, errLostAtLaunch)
	require.ErrorIs(t, err, errFake)
	require.NoError(t, engine.Shutdown(t.Context()))
}

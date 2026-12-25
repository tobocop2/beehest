package flow

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/inbox"
)

// lookedFor is the result of one oldestBefore.
type lookedFor struct {
	taken takenMessage
	err   error
}

// lookFor runs oldestBefore for the topic chat of the test run until the time.
func lookFor(ctx context.Context, engine *Engine, until time.Time) <-chan lookedFor {
	done := make(chan lookedFor, 1)

	go func() {
		taken, err := engine.oldestBefore(ctx, inbox.Wait{Run: testRun, Topics: []string{"chat"}, Until: until})
		done <- lookedFor{taken: taken, err: err}
	}()

	return done
}

func TestUntilWake_AnIdleWaitReadsAgainOnlyForAWakeOrItsEnd(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Poll = time.Millisecond

	far := time.Now().Add(time.Hour)
	wake := make(chan struct{}, 1)
	again := make(chan error, 1)

	go func() { again <- engine.untilWake(t.Context(), wake, far, false) }()

	select {
	case err := <-again:
		require.FailNow(t, "an idle wait reads the inbox again with no reason", "error: %v", err)
	case <-time.After(300 * time.Millisecond): // 300 polls
	}

	wake <- struct{}{}

	require.NoError(t, promptly(t, again))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, engine.untilWake(ctx, wake, far, false), context.Canceled)
	require.NoError(t, engine.untilWake(t.Context(), wake, time.Now().Add(-time.Hour), false), "a wait whose time is over looks at once")
}

// oneRead is how often a wait reads the clock for one read that finds nothing: after the read, and for its sleep.
const oneRead = 2

// countClockReads counts how often the engine reads the clock of its waits.
func countClockReads(engine *Engine) *atomic.Int64 {
	reads := &atomic.Int64{}
	engine.deps.Clock.Reading = func() time.Time {
		reads.Add(1)

		return time.Now()
	}

	return reads
}

func TestTake_AnIdleWaitReadsTheInboxOnce(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Poll = time.Millisecond

	clockReads := countClockReads(engine)
	ctx, cancel := context.WithCancel(t.Context())
	done := lookFor(ctx, engine, time.Now().Add(time.Hour))

	eventually(t, func() bool { return clockReads.Load() >= oneRead })
	time.Sleep(300 * time.Millisecond) // 300 polls
	assert.Equal(t, int64(oneRead), clockReads.Load(), "an idle wait reads the inbox again with no reason")

	cancel()
	require.ErrorIs(t, promptly(t, done).err, context.Canceled)
}

// No follower runs, so only the wake of the message itself can end the wait. The engine reads the clock first after its first look, which finds nothing.
func TestTake_AMessageThatComesAfterTheFirstLookWakesTheWait(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))

	var (
		once sync.Once
		sent error
	)

	engine.deps.Clock.Reading = func() time.Time {
		once.Do(func() { sent = sendEnvelope(t.Context(), engine.inbox, testRun, chat("c-1", "7")) })

		return time.Now()
	}

	got := promptly(t, lookFor(t.Context(), engine, time.Now().Add(time.Hour)))
	require.NoError(t, errors.Join(sent, got.err))
	assert.Equal(t, "c-1", got.taken.Message.ID)
}

func TestInboxBeat_TheEngineLooksEachSecondAndMakesTheSafetyReadOnceAMinute(t *testing.T) {
	t.Parallel()

	beat := (&Engine{}).inboxBeat()
	assert.Equal(t, time.Second, beat.Every)
	assert.Equal(t, time.Minute, beat.Safety)
}

func TestTake_ADroppedNoticeEndsInATakeAtTheNextSafetyRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := idleEngine(t, h)
	engine.deps.Clock.Look = 50 * time.Millisecond

	clockReads := countClockReads(engine)
	done := lookFor(t.Context(), engine, time.Now().Add(time.Hour))

	eventually(t, func() bool { return clockReads.Load() >= oneRead }) // the first read of the wait found nothing
	engine.followInbox()

	// The follower looks for numbers above 0, so nothing tells it of a message with the number 0.
	sqlOnInbox(t, h, `INSERT INTO messages (run, key, topic, envelope, seq, sent) VALUES ('`+testRun+`', 'c-1', 'chat', '{"topic":"chat","sender":"person","id":"c-1","value":7}', 0, 0)`)

	got := promptly(t, done)
	require.NoError(t, got.err)
	assert.Equal(t, "c-1", got.taken.Message.ID)
}

func TestTake_AWaitWithNoMessageEndsAtItsTimeAndNotAtAPoll(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Poll = time.Hour

	until := time.Now().Add(300 * time.Millisecond)
	got := promptly(t, lookFor(t.Context(), engine, until))

	require.NoError(t, got.err)
	assert.True(t, got.taken.TimedOut)
	assert.False(t, time.Now().Before(until), "the wait ended before its time")
}

func TestTake_AMachineThatSleptPastTheTimeEndsTheWait(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	reading, reads := newReadingClock(), &atomic.Int64{}
	engine.deps.Clock.Reading = func() time.Time {
		defer reads.Add(1)

		return reading.read()
	}

	done := lookFor(t.Context(), engine, reading.read().Add(time.Hour))

	eventually(t, func() bool { return reads.Load() >= oneRead }) // the wait sleeps for the hour
	engine.followInbox()
	reading.advance(2 * time.Hour)

	got := promptly(t, done)
	require.NoError(t, got.err)
	assert.True(t, got.taken.TimedOut)
}

func TestShutdown_TheEngineListensOnceOnPostgresAndLeavesNoConnection(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	pool, err := sameDatabase(t, h.opts.Database).Pool(t.Context())
	require.NoError(t, err)

	eventually(t, func() bool { return listening(t, pool) == 1 })
	require.NoError(t, engine.Shutdown(t.Context()))
	eventually(t, func() bool { return listening(t, pool) == 0 })
}

// listening counts the connections to the database that listen for messages to the runs.
func listening(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()

	var count int

	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = 'LISTEN beehest_inbox'`).Scan(&count))

	return count
}

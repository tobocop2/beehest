package flow

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		taken, err := engine.oldestBefore(ctx, inboxWait{run: testRun, topics: []string{"chat"}, until: until})
		done <- lookedFor{taken: taken, err: err}
	}()

	return done
}

func TestUntilLook_AnIdleWaitReadsAgainOnlyForAWakeTheEndOrTheSlowLook(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Poll = time.Millisecond

	far := time.Now().Add(time.Hour)
	wake := make(chan struct{}, 1)
	again := make(chan error, 1)

	go func() { again <- engine.untilLook(t.Context(), wake, far, false) }()

	select {
	case err := <-again:
		require.FailNow(t, "an idle wait reads the inbox again with no reason", "error: %v", err)
	case <-time.After(300 * time.Millisecond): // 300 polls
	}

	wake <- struct{}{}

	require.NoError(t, promptly(t, again))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, engine.untilLook(ctx, wake, far, false), context.Canceled)
	require.NoError(t, engine.untilLook(t.Context(), wake, time.Now().Add(-time.Hour), false), "a wait whose time is over looks at once")
}

func TestTake_AnIdleWaitReadsTheInboxOnce(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Poll = time.Millisecond

	// A wait reads the clock once after a read that finds nothing, and once for its sleep.
	const oneRead = 2

	var clockReads atomic.Int64

	engine.deps.Clock.Reading = func() time.Time {
		clockReads.Add(1)

		return time.Now()
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := lookFor(ctx, engine, time.Now().Add(time.Hour))

	eventually(t, func() bool { return clockReads.Load() >= oneRead })
	time.Sleep(300 * time.Millisecond) // 300 polls
	assert.Equal(t, int64(oneRead), clockReads.Load(), "an idle wait reads the inbox again with no reason")

	cancel()
	require.ErrorIs(t, promptly(t, done).err, context.Canceled)
}

func TestTake_ALostWakeStillEndsInATake(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := idleEngine(t, h) // an engine that did not launch follows nothing, so no wake comes from another process
	engine.deps.Clock.Look = 50 * time.Millisecond

	done := lookFor(t.Context(), engine, time.Now().Add(time.Hour))
	require.NoError(t, sendEnvelope(t.Context(), h.client(t, testVersion).inbox, testRun, chat("c-1", "7")))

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

	h := newHarness(t)
	reading := newReadingClock()
	h.reading = reading.read
	engine := h.engine(t)

	done := lookFor(t.Context(), engine, reading.read().Add(time.Hour))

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

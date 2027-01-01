package flow

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const usageWaitMessage = "the run waits for a usage limit"

// waitReset is the reset time of the waits of these tests.
var waitReset = time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)

// sevenDayWait is a wait of one login on its seven-day window.
func sevenDayWait(login string, use float64) model.UsageWait {
	return model.UsageWait{Login: login, Window: "seven_day", Use: use, Limit: 90, ResetsAt: waitReset}
}

// namedRefusal is a refusal of a pool that names what the wait depends on.
type namedRefusal struct{ wait model.UsageWait }

func (r *namedRefusal) Error() string { return "no claude runner is under the cap" }

func (r *namedRefusal) ResetAt() (time.Time, bool) { return r.wait.ResetsAt, true }

func (r *namedRefusal) UsageWait() (model.UsageWait, bool) { return r.wait, true }

// waitingPool refuses each pick with the wait that it holds, then picks alice once open says so. standing is the answer for each named runner.
type waitingPool struct {
	noReset

	mu       sync.Mutex
	waits    []model.UsageWait // the refusals in order. The last one repeats.
	refusals int               // the number of picks that are refused. A negative number refuses until open.
	opened   bool
	// each refuses every other pick, so each call of a run waits once before it starts.
	each     bool
	calls    int
	standing Standing
}

func (p *waitingPool) Pick(context.Context, string, string, []string, bool) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.calls++

	if p.opened || p.each && p.calls%2 == 0 || !p.each && p.refusals >= 0 && p.calls > p.refusals {
		return "alice", nil
	}

	return "", &namedRefusal{wait: p.waits[min(p.calls, len(p.waits))-1]}
}

func (p *waitingPool) Standing(context.Context, string, string) (Standing, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.opened {
		return Standing{State: StandingRoom}, nil
	}

	return p.standing, nil
}

func (p *waitingPool) open() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.opened = true
}

func (p *waitingPool) picks() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.calls
}

// onBothDatabases runs test as a subtest of its own on SQLite and on Postgres.
func onBothDatabases(t *testing.T, name string, test func(*testing.T, *harness)) {
	t.Helper()

	for database, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(database+"/"+name, func(t *testing.T) {
			t.Parallel()
			test(t, newOn(t))
		})
	}
}

// loggedEngine is an engine of the harness that writes its log to out.
func loggedEngine(t *testing.T, h *harness, out *safeBuffer) *Engine {
	t.Helper()

	return h.engineWith(t, func(e *Engine) { e.logger = slog.New(slog.NewTextHandler(out, nil)) })
}

// waitLines are the lines of the log that say that a run waits for a usage limit.
func waitLines(out *safeBuffer) []string {
	out.mu.Lock()
	defer out.mu.Unlock()

	var lines []string

	for line := range strings.Lines(out.text.String()) {
		if strings.Contains(line, usageWaitMessage) {
			lines = append(lines, line)
		}
	}

	return lines
}

// fallbackCall is a workflow file with one agent call that has a fallback, whose own pick is the pool.
const fallbackCall = "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/work.md\", model = \"paid\", " + fallbackArg + ")\n"

func TestUsageWait_TheLogHasOneLineForEachWaitAndNotOneForEachLook(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.wall = func() time.Time { return waitReset.Add(time.Hour) }
	pool := &waitingPool{refusals: 4, waits: []model.UsageWait{sevenDayWait("one", 93), sevenDayWait("one", 94), sevenDayWait("one", 95), sevenDayWait("two", 97)}}
	h.picker = pool
	out := &safeBuffer{}

	_, err := loggedEngine(t, h, out).Run(testItem, testProject)

	require.NoError(t, err)
	require.Equal(t, 5, pool.picks())

	lines := waitLines(out)
	require.Len(t, lines, 2, "three looks at one wait are one line, and the wait on another login is one more")

	for _, part := range []string{"level=WARN", "login=one", "window=seven_day", "use_percent=93", "limit_percent=90", "resets_at=2026-11-01T05:00:00Z", "item=" + testItem} {
		assert.Contains(t, lines[0], part)
	}

	assert.Contains(t, lines[1], "login=two")
}

func TestUsageWait_ARestartOfTheEngineWritesNoSecondLine(t *testing.T) {
	t.Parallel()

	for name, flowText := range map[string]string{"the_pick_of_the_run": defaultFlow, "a_call_with_a_fallback": fallbackCall} {
		onBothDatabases(t, name, func(t *testing.T, h *harness) {
			t.Helper()

			h.flowIs(t, flowText)
			h.wall = func() time.Time { return waitReset.Add(time.Hour) }
			wait := sevenDayWait("one", 93)
			pool := &waitingPool{refusals: -1, waits: []model.UsageWait{wait}, standing: Standing{State: StandingSpent, Reset: waitReset, Wait: sevenDayWait("free", 99)}}
			h.picker = pool
			before, after := &safeBuffer{}, &safeBuffer{}

			first, err := NewEngine(t.Context(), h.opts, h.deps())
			require.NoError(t, err)

			first.logger = slog.New(slog.NewTextHandler(before, nil))
			require.NoError(t, first.Launch())

			done := runInBackground(first, testItem)

			waitOn(t, condition(func() bool { return pool.picks() >= 3 }))
			require.NoError(t, first.Shutdown(t.Context()))
			receive(t, done)

			seen := pool.picks()
			loggedEngine(t, h, after)
			waitOn(t, condition(func() bool { return pool.picks() >= seen+3 }))
			pool.open()
			waitOn(t, condition(func() bool { return len(h.agents.seen()) == 1 }))

			assert.Len(t, waitLines(before), 1)
			assert.Empty(t, waitLines(after), "nothing changed, so the new engine says nothing")
		})
	}
}

func TestUsageWait_AWaitAfterTheRunWentOnIsANewLine(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, fallbackCall+"    agent(name = \"c1\", prompt = \"prompts/work.md\", model = \"paid\", "+fallbackArg+")\n")
	h.wall = func() time.Time { return waitReset.Add(time.Hour) }
	pool := &waitingPool{each: true, waits: []model.UsageWait{sevenDayWait("one", 93)}, standing: Standing{State: StandingSpent}}
	h.picker = pool
	out := &safeBuffer{}

	_, err := loggedEngine(t, h, out).Run(testItem, testProject)

	require.NoError(t, err)
	require.Equal(t, 4, pool.picks())
	assert.Len(t, waitLines(out), 2, "each call waited, and the first call ran between the two waits")
}

// cancelingPool cancels the run while the call reads its fallback, so the run is canceled before it records its wait.
type cancelingPool struct {
	*waitingPool

	cancel func()
}

func (p cancelingPool) Standing(ctx context.Context, project, login string) (Standing, error) {
	p.cancel()

	return p.waitingPool.Standing(ctx, project, login)
}

func TestUsageWait_ARunCanceledBeforeTheRecordOfItsWaitWritesNoLine(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, fallbackCall)
	h.wall = func() time.Time { return waitReset.Add(-time.Hour) }

	var (
		client   *Client
		canceled error
	)

	spent := Standing{State: StandingSpent, Reset: waitReset, Wait: sevenDayWait("free", 99)}
	h.picker = cancelingPool{
		waitingPool: &waitingPool{refusals: -1, waits: []model.UsageWait{sevenDayWait("one", 93)}, standing: spent},
		cancel:      func() { canceled = client.Cancel(testItem) },
	}
	out := &safeBuffer{}
	engine := loggedEngine(t, h, out)
	client = h.client(t, testVersion)

	result := receive(t, runInBackground(engine, testItem))

	require.NoError(t, canceled)
	require.ErrorIs(t, result.err, dbos.ErrWorkflowCancelled)
	assert.Empty(t, waitLines(out))
}

// movedWait is the wait of sevenDayWait with its reset time moved by the given time.
func movedWait(move time.Duration) model.UsageWait {
	wait := sevenDayWait("one", 93)
	wait.ResetsAt = wait.ResetsAt.Add(move)

	return wait
}

// resetsOf are the reset times that the lines name, in order.
func resetsOf(lines []string) []string {
	resets := make([]string, 0, len(lines))

	for _, line := range lines {
		_, reset, _ := strings.Cut(strings.TrimSpace(line), "resets_at=")
		resets = append(resets, reset)
	}

	return resets
}

func TestUsageWait_AResetThatMovedByAMinuteSinceTheLastLineIsANewLine(t *testing.T) {
	t.Parallel()

	const s, ms = time.Second, time.Millisecond

	for name, tc := range map[string]struct {
		moves []time.Duration // the move of the reset time at each look
		lines []string        // the reset times that the log names
	}{
		"a_slow_move_of_five_minutes": {
			[]time.Duration{0, 50 * s, 100 * s, 150 * s, 200 * s, 250 * s, 300 * s},
			[]string{"2026-11-01T05:00:00Z", "2026-11-01T05:01:40Z", "2026-11-01T05:03:20Z", "2026-11-01T05:05:00Z"},
		},
		"one_move_of_five_minutes":  {[]time.Duration{0, 0, 300 * s, 300 * s}, []string{"2026-11-01T05:00:00Z", "2026-11-01T05:05:00Z"}},
		"jitter_over_a_minute_edge": {[]time.Duration{-100 * ms, 100 * ms, -100 * ms, 100 * ms}, []string{"2026-11-01T04:59:59Z"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.wall = func() time.Time { return waitReset.Add(24 * time.Hour) }

			waits := make([]model.UsageWait, len(tc.moves))
			for i, move := range tc.moves {
				waits[i] = movedWait(move)
			}

			h.picker = &waitingPool{refusals: len(waits), waits: waits}
			out := &safeBuffer{}

			_, err := loggedEngine(t, h, out).Run(testItem, testProject)

			require.NoError(t, err)
			assert.Equal(t, tc.lines, resetsOf(waitLines(out)))
		})
	}
}

func TestUsageWait_ARestartDuringACreepWritesNoLineAndStatusShowsTheNewestReset(t *testing.T) {
	t.Parallel()

	onBothDatabases(t, "the_pick_of_the_run", func(t *testing.T, h *harness) {
		t.Helper()

		h.wall = func() time.Time { return waitReset.Add(time.Hour) }
		// The line of 100 s is the last one, and the newest look is 50 s after it.
		newest := movedWait(150 * time.Second)
		pool := &waitingPool{refusals: -1, waits: []model.UsageWait{movedWait(0), movedWait(50 * time.Second), movedWait(100 * time.Second), newest}}
		h.picker = pool
		before, after := &safeBuffer{}, &safeBuffer{}

		first, err := NewEngine(t.Context(), h.opts, h.deps())
		require.NoError(t, err)

		first.logger = slog.New(slog.NewTextHandler(before, nil))
		require.NoError(t, first.Launch())

		client := h.client(t, testVersion)
		done := runInBackground(first, testItem)
		read := newStatusRead(client)
		showsNewest := waiting[struct{}]{what: "the status to show the newest reset time", run: runOfClient(t, client), last: read.last, read: func() (struct{}, bool, error) {
			infos := read.next()

			return struct{}{}, read.err == nil && len(infos) == 1 && infos[0].UsageWait != nil && infos[0].UsageWait.ResetsAt.Equal(newest.ResetsAt), nil
		}}

		waitOn(t, showsNewest)
		require.NoError(t, first.Shutdown(t.Context()))
		receive(t, done)

		seen := pool.picks()
		loggedEngine(t, h, after)
		waitOn(t, condition(func() bool { return pool.picks() >= seen+3 }))
		waitOn(t, showsNewest)
		pool.open()
		waitOn(t, condition(func() bool { return len(h.agents.seen()) == 1 }))

		assert.Equal(t, []string{"2026-11-01T05:00:00Z", "2026-11-01T05:01:40Z"}, resetsOf(waitLines(before)))
		assert.Empty(t, waitLines(after), "the reset time did not move by a minute since the last line")
	})
}

func TestUsageWait_AStandingThatNamesNoLoginIsNoWait(t *testing.T) {
	t.Parallel()

	named := Standing{State: StandingSpent, Wait: sevenDayWait("one", 93)}

	assert.Nil(t, waitOfStanding(Standing{State: StandingSpent, Reset: waitReset}), "a wait with no login would show an empty text")
	assert.Equal(t, &named.Wait, waitOfStanding(named))
}

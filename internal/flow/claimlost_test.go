package flow

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// sleep moves the wall reading of the clock and leaves the monotonic reading behind, as a sleeping machine does.
func (c *leaseClock) sleep(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.asleep += by
}

// timerSet is the After of a test clock: it records each timer and fires them on demand.
type timerSet struct {
	mu     sync.Mutex
	timers []*testTimer
}

type testTimer struct {
	after   time.Duration
	fire    func()
	stopped bool
}

func (s *timerSet) after(d time.Duration, f func()) func() {
	s.mu.Lock()
	defer s.mu.Unlock()

	timer := &testTimer{after: d, fire: f}
	s.timers = append(s.timers, timer)

	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()

		timer.stopped = true
	}
}

// all lists the timers set so far.
func (s *timerSet) all() []*testTimer {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]*testTimer(nil), s.timers...)
}

// stoppedAt reports whether the timer at index was stopped.
func (s *timerSet) stoppedAt(index int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.timers[index].stopped
}

// fireLast starts the function of the newest timer, as the clock does when its time is up.
func (s *timerSet) fireLast() {
	all := s.all()
	all[len(all)-1].fire()
}

// timed is a run whose agent step is in flight, over a clock the test sets and timers the test fires.
type timed struct {
	inFlight
	timers *timerSet
}

func runTimed(t *testing.T, change func(*Deps)) timed {
	t.Helper()

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	harness.agents.pid = startSleeper(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	timers := &timerSet{}
	finish := sync.OnceFunc(func() { close(harness.agents.gate) })
	t.Cleanup(finish)

	engine := launchedWith(t, harness, func(deps *Deps) {
		clk.install(&deps.Clock)
		deps.Clock.After = timers.after

		if change != nil {
			change(deps)
		}
	})
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the agent to start", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})

	return timed{inFlight: inFlight{harness: harness, engine: engine, clock: clk, done: done, agent: harness.agents.pid, finish: finish}, timers: timers}
}

// gatedBeats holds each renewal until the test sends on release or the context of the renewal ends, then fails with errFake.
// It reports the deadline of the context of each renewal.
type gatedBeats struct {
	deadlines chan time.Time
	release   chan struct{}
}

func (gatedBeats) Renewed(context.Context, string, string, string) (time.Time, error) {
	return time.Time{}, nil
}

func (g gatedBeats) Beat(ctx context.Context, _, _ string) (string, error) {
	deadline, _ := ctx.Deadline()
	g.deadlines <- deadline

	select {
	case <-g.release:
	case <-ctx.Done():
	}

	return "", errFake
}

func TestTrust_TheEngineTrustsAClaimForTheLeaseAStoreGrantsLessOneTick(t *testing.T) {
	t.Parallel()

	assert.Equal(t, model.ClaimLease, trustLimit+tickInterval)
}

func TestTrust_ATakeThisRunMadeIsTrustedFromTheStartOfTheTake(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	harness.life.onClaim = func() { clk.advance(10 * time.Second) }

	timers := &timerSet{}
	engine := launchedWith(t, harness, func(deps *Deps) {
		clk.install(&deps.Clock)
		deps.Clock.After = timers.after
	})

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	first := timers.all()[0]
	assert.Equal(t, trustLimit-10*time.Second, first.after, "the lease began when the take began, 10 seconds before the claim step returned")
	assert.True(t, timers.stoppedAt(0), "the end of the run stops the timer")
	assert.Empty(t, harness.beats.seen(), "a take this run made needs no renewal before the first agent")
}

func TestTrust_AGoodRenewalArmsANewTimerAndStopsTheOldOne(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.advance(100 * time.Second)
	run.engine.beatClaims()

	timers := run.timers.all()
	require.Len(t, timers, 2)
	assert.True(t, run.timers.stoppedAt(0), "the timer of the take is stopped")
	assert.False(t, run.timers.stoppedAt(1))
	assert.Equal(t, trustLimit, timers[1].after, "the new timer counts from the start of the renewal")

	timers[0].fire()
	assert.True(t, alive(run.agent), "a timer that a renewal replaced ends nothing")
	assert.NotEmpty(t, run.engine.holds.snapshot())

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestTrust_ARenewalOfARunThatIsGoneLeavesNoTimerBehind(t *testing.T) {
	t.Parallel()

	timers := &timerSet{}
	harness := newHarness(t)
	engine := launchedWith(t, harness, func(deps *Deps) { deps.Clock.After = timers.after })

	engine.trust(&attempt{id: "run-gone"}, time.Now(), time.Now())

	require.Len(t, timers.all(), 1)
	assert.True(t, timers.stoppedAt(0))
}

func TestTrust_ARenewalIsStampedAtItsStartNotAtItsEnd(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.advance(50 * time.Second)

	start := run.clock.Now()
	once := sync.Once{}

	run.harness.beats.hook(func() { once.Do(func() { run.clock.advance(100 * time.Second) }) })
	run.engine.beatClaims()

	for _, row := range run.engine.holds.snapshot() {
		assert.True(t, row.renewed.Equal(start), "the renewal took 100 seconds, and the lease began when it started")
	}

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestTrust_AHangingRenewalCannotHoldTheCancelPastTheDeadline(t *testing.T) {
	t.Parallel()

	beats := gatedBeats{deadlines: make(chan time.Time, 4), release: make(chan struct{})}
	run := runTimed(t, func(deps *Deps) {
		deps.Beats = beats
		deps.Clock.Beat = 30 * time.Second
	})

	t.Cleanup(func() { close(beats.release) })

	run.clock.advance(trustLimit - time.Second)

	go run.engine.beatClaims()

	deadline := receive(t, beats.deadlines)
	assert.LessOrEqual(t, time.Until(deadline), time.Second, "the renewal gets the time left to the deadline, not its 30 second limit")

	run.clock.advance(time.Second)
	run.timers.fireLast()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	require.ErrorContains(t, outcome.err, "its lease can end")
}

func TestTrust_AProcessThatRanWithNoRenewalForTheLimitGivesUpTheClaimWithNoRenewal(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.advance(trustLimit)
	run.engine.beatClaims()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	assert.Empty(t, run.harness.beats.seen(), "a stall is not a wake: the claim goes and the store is not asked")
	require.ErrorContains(t, outcome.err, "Run beehest resume "+testItem+" to claim it again")

	run.finish()
	_, err := resumeAndJoin(t, run.engine, run.harness.client(t, testVersion))
	require.NoError(t, err, "the command of the hint works")
}

func TestTrust_ASleepAndAStallTogetherGiveUpTheClaimWithNoRenewal(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(wakeSleep)
	run.clock.advance(trustLimit)
	run.engine.beatClaims()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	assert.Empty(t, run.harness.beats.seen(), "the monotonic age is at the limit, so the wake earns no renewal")
}

func TestTrust_AReadAfterAWakeAsksTheStoreOnceAndKeepsTheClaim(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(wakeSleep)

	_, err := run.engine.claimed(testRun, testItem, testProject)
	require.NoError(t, err, "the store row is still ours, so the read passes")
	assert.Len(t, run.harness.beats.seen(), 1)
	assert.True(t, alive(run.agent))

	_, err = run.engine.claimed(testRun, testItem, testProject)
	require.NoError(t, err)
	assert.Len(t, run.harness.beats.seen(), 1, "the renewal stamped both readings, so the next read asks nothing")

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestTrust_AClaimVerifiedAfterAWakeStaysTrustedForTheWholeLimit(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(wakeSleep)
	run.engine.beatClaims()
	run.clock.advance(trustLimit - time.Second)

	_, err := run.engine.claimed(testRun, testItem, testProject)
	require.NoError(t, err, "the wall age counts from the renewal, not from before the sleep")
	assert.Len(t, run.harness.beats.seen(), 1)

	timers := run.timers.all()
	require.Len(t, timers, 2)
	assert.Equal(t, trustLimit, timers[1].after, "the timer of the verified claim counts the whole limit")

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestTrust_AReadAfterAWakeGivesUpTheClaimWhenAnotherEngineHoldsTheRow(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.harness.beats.fail(testOwner+testItem, "heartbeat for session-x failed: it holds no claim row", nil)
	run.clock.sleep(wakeSleep)

	_, err := run.engine.claimed(testRun, testItem, testProject)
	require.ErrorIs(t, err, errClaimLost)
	require.ErrorContains(t, err, "after a wake, another engine holds the claim")
	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
}

func TestTrust_AReadAfterAWakeGivesUpTheClaimWhenTheRenewalFails(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.harness.beats.fail(testOwner+testItem, "", errFake)
	run.clock.sleep(wakeSleep)

	_, err := run.engine.claimed(testRun, testItem, testProject)
	require.ErrorIs(t, err, errClaimLost)
	require.ErrorContains(t, err, "after a wake, the claim renewal failed: "+errFake.Error())
	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
}

func TestTrust_TheTimerAfterAWakeVerifiesTheClaimAndArmsANewTimer(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(wakeSleep)
	run.timers.fireLast()

	assert.Len(t, run.harness.beats.seen(), 1, "the timer asks the store before it decides")
	assert.True(t, alive(run.agent))
	assert.NotEmpty(t, run.engine.holds.snapshot())

	timers := run.timers.all()
	require.Len(t, timers, 2)
	assert.True(t, run.timers.stoppedAt(0))
	assert.Equal(t, trustLimit, timers[1].after)

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestTrust_TheTimerAfterAWakeGivesUpTheClaimWhenAnotherEngineHoldsTheRow(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.harness.beats.fail(testOwner+testItem, "heartbeat for session-x failed: it holds no claim row", nil)
	run.clock.sleep(wakeSleep)
	run.timers.fireLast()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	require.ErrorContains(t, outcome.err, "after a wake, another engine holds the claim")
}

func TestTrust_AWaitForTheClaimAfterAWakeAsksTheStoreAndReturnsTheClaim(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(wakeSleep)

	claim, holder, err := run.engine.awaitClaim(t.Context(), PhaseInput{Run: testRun, Item: testItem})
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NotNil(t, holder)
	assert.Len(t, run.harness.beats.seen(), 1)

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestClaimHold_WokeIsTrueOnlyWhenTheWallAgeReachedTheLimitAndTheMonotonicAgeDidNot(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_000_000, 0)

	cases := map[string]struct {
		row   claimHold
		mono  time.Duration
		sleep time.Duration
		woke  bool
	}{
		"no sleep":                         {row: claimHold{renewed: now}},
		"a sleep below the limit":          {row: claimHold{renewed: now}, sleep: trustLimit - time.Second},
		"a sleep at the limit":             {row: claimHold{renewed: now}, sleep: trustLimit, woke: true},
		"a sleep far above the limit":      {row: claimHold{renewed: now}, sleep: 8 * time.Hour, woke: true},
		"a stall at the limit":             {row: claimHold{renewed: now}, mono: trustLimit},
		"a stall and a sleep":              {row: claimHold{renewed: now}, mono: trustLimit, sleep: wakeSleep},
		"a freed claim":                    {row: claimHold{renewed: now, released: true}, sleep: wakeSleep},
		"a lost claim":                     {row: claimHold{renewed: now, lost: "gone"}, sleep: wakeSleep},
		"no good renewal yet":              {row: claimHold{}, sleep: wakeSleep},
		"a stamp that carries its wall":    {row: claimHold{renewed: now, wall: now.Round(0).Add(wakeSleep)}, sleep: wakeSleep},
		"a stamp whose wall is far behind": {row: claimHold{renewed: now, wall: now.Round(0).Add(-wakeSleep)}, woke: true},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clk := clock{
				Now:  func() time.Time { return now.Add(tc.mono) },
				Wall: func() time.Time { return now.Round(0).Add(tc.mono + tc.sleep) },
			}

			assert.Equal(t, tc.woke, tc.row.woke(clk))
		})
	}
}

func TestHolds_WokenFindsTheClaimOfTheRunThatWoke(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_000_000, 0)
	clk := clock{Now: func() time.Time { return now }, Wall: func() time.Time { return now.Round(0).Add(wakeSleep) }}
	first := &attempt{id: "run-1"}

	var held holds

	held.mu.Lock()
	held.rows = map[*attempt]claimHold{first: {renewed: now}}
	held.mu.Unlock()

	a, row, woke := held.woken("run-1", clk)
	assert.True(t, woke)
	assert.Same(t, first, a)
	assert.Equal(t, now, row.renewed)

	_, _, woke = held.woken("run-2", clk)
	assert.False(t, woke, "a run with no claim has nothing to verify")
}

func TestTrust_TheReasonOfALostDeadlineNamesTheLastFailure(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.harness.beats.fail(testOwner+testItem, "", errFake)
	run.clock.advance(time.Minute)
	run.engine.beatClaims()
	run.timers.fireLast()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	require.ErrorContains(t, outcome.err, "the last renewal failed with: "+errFake.Error())
}

// failedAtTheAgent runs an item to a failed agent, then lets the agent work again. It returns the harness, the engine, the clock of the engine
// and the number of agent runs so far.
func failedAtTheAgent(t *testing.T) (*harness, *Engine, *leaseClock, int) {
	t.Helper()

	harness := newHarness(t)
	harness.agents.err = errFake
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	engine := launchedWith(t, harness, func(deps *Deps) { clk.install(&deps.Clock) })

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, errFake.Error())
	require.Empty(t, harness.beats.seen())

	harness.agents.mu.Lock()
	agents := len(harness.agents.requests)
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	return harness, engine, clk, agents
}

// resumeTheRun puts the failed run back, as beehest resume does. The claim step of the run then replays with the fresh claim that the resume took,
// so the run does not know how old that lease is.
// It returns the result of that same run, joined by its id.
func resumeTheRun(t *testing.T, harness *harness, engine *Engine) (ItemResult, error) {
	t.Helper()

	return resumeAndJoin(t, engine, harness.client(t, testVersion))
}

func TestFirstTrust_ARunWithAReplayedClaimNeedsOneGoodRenewalBeforeItsWork(t *testing.T) {
	t.Parallel()

	harness, engine, _, _ := failedAtTheAgent(t)
	_, err := resumeTheRun(t, harness, engine)
	require.NoError(t, err)

	assert.Equal(t, []string{testProject + "/" + testOwner + testItem + "#2"}, harness.beats.seen(), "one renewal of the fresh claim ran before the work continued")
}

func TestFirstTrust_ARenewalThatFailsOnceIsTriedAgainBeforeTheWorkStarts(t *testing.T) {
	t.Parallel()

	harness, engine, _, _ := failedAtTheAgent(t)
	owner := testOwner + testItem + "#2"

	// The renewal fails once: the hook runs after the fake read that it fails, and it mends the tracker for the next renewal.
	harness.beats.fail(owner, "", errFake)
	harness.beats.hook(func() { harness.beats.fail("", "", nil) })
	result, err := resumeTheRun(t, harness, engine)
	require.NoError(t, err, "a tracker call that was busy once does not end the resumed run")
	assert.Equal(t, ItemResult{Item: testItem}, result)
	assert.Equal(t, []string{testProject + "/" + owner, testProject + "/" + owner}, harness.beats.seen(), "the first renewal failed and the second worked")
}

func TestFirstTrust_ARunThatIsCanceledWhileItTriesTheRenewalAgainTriesNoMore(t *testing.T) {
	t.Parallel()

	harness, engine, _, agents := failedAtTheAgent(t)
	harness.beats.fail(testOwner+testItem+"#2", "", errFake)
	harness.beats.hook(func() { stopRun(engine, runID(testItem, 1)) })
	_, err := resumeTheRun(t, harness, engine)
	require.Error(t, err)
	assert.Len(t, harness.beats.seen(), 1, "the cancel ended the wait before the second try")
	assert.Len(t, harness.agents.seen(), agents)
}

func TestFirstTrust_ARenewalThatFailsUntilTheLimitKeepsTheWorkFromStarting(t *testing.T) {
	t.Parallel()

	harness, engine, clk, agents := failedAtTheAgent(t)
	harness.beats.fail(testOwner+testItem+"#2", "", errFake)
	harness.beats.hook(func() { clk.advance(2 * time.Minute) })
	_, err := resumeTheRun(t, harness, engine)
	require.ErrorContains(t, err, "before the first agent starts")
	require.ErrorContains(t, err, errFake.Error())
	assert.Greater(t, len(harness.beats.seen()), 1, "the renewal was tried again until the limit passed")

	assert.Len(t, harness.agents.seen(), agents, "no step ran on a claim nobody renewed")
}

func TestFirstTrust_ATrackerThatSaysTheClaimIsGoneEndsTheRunBeforeItsWork(t *testing.T) {
	t.Parallel()

	harness, engine, _, agents := failedAtTheAgent(t)
	harness.beats.fail(testOwner+testItem+"#2", "heartbeat for session-x failed: it holds no claim row", nil)
	_, err := resumeTheRun(t, harness, engine)
	require.ErrorContains(t, err, errClaimLost.Error())
	require.ErrorContains(t, err, "it holds no claim row")
	assert.Len(t, harness.agents.seen(), agents)
}

// phaseCount counts the phase workflows in the store that have one of the statuses, or all of them when no status is named.
func phaseCount(t *testing.T, engine *Engine, statuses ...dbos.WorkflowStatusType) int {
	t.Helper()

	options := []dbos.ListWorkflowsOption{dbos.WithFilterName(phaseName)}
	if len(statuses) > 0 {
		options = append(options, dbos.WithFilterStatus(statuses...))
	}

	rows, err := dbos.ListWorkflows(engine.ctx, options...)
	require.NoError(t, err)

	return len(rows)
}

func TestRunAgent_NoAgentStartsAfterTheClaimIsLostWhileThePhaseWaitsToStart(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	gated := &gateInAgents{inner: harness.agents, entered: make(chan struct{}, 1), hold: make(chan struct{}), returned: make(chan struct{}, 1)}
	engine := launchedWith(t, harness, func(deps *Deps) { deps.Agents = gated })
	done := runInBackground(engine, testItem)

	receive(t, gated.entered)

	harness.beats.fail(testOwner+testItem, "heartbeat for session-x failed: it holds no claim row", nil)
	harness.tick(t)

	outcome := receive(t, done)
	require.ErrorIs(t, outcome.err, errClaimLost)

	close(gated.hold)
	receive(t, gated.returned)
	waitOn(t, condition(func() bool { return phaseCount(t, engine, dbos.WorkflowStatusError) == 1 }))

	assert.Empty(t, harness.agents.seen(), "the phase read the lost claim and started no agent")
}

func TestQueuePhase_QueuesNoPhaseForARunThatHoldsNoTrustedClaim(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)

	_, err := engine.queuePhase(engine.ctx, PhaseInput{Item: testItem, Project: testProject, Login: testLogin})

	require.ErrorIs(t, err, errClaimLost)
	assert.Zero(t, phaseCount(t, engine), "the guard on the phase start queued nothing")
	assert.Empty(t, harness.agents.seen())
}

func TestRunAgent_AnOrphanPhaseOfALostRunStartsNoAgentWhenANewRunHoldsTheItem(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	gated := &gateInAgents{inner: harness.agents, entered: make(chan struct{}, 1), hold: make(chan struct{}), returned: make(chan struct{}, 1)}
	engine := launchedWith(t, harness, func(deps *Deps) {
		deps.Agents = gated
		deps.Clock.Grace = 20 * time.Millisecond
	})
	done := runInBackground(engine, testItem)

	receive(t, gated.entered)

	harness.beats.fail(testOwner+testItem, "heartbeat for session-x failed: it holds no claim row", nil)
	harness.tick(t)

	outcome := receive(t, done)
	require.ErrorIs(t, outcome.err, errClaimLost)

	// A new run takes the item and holds a trusted claim on it. The orphan phase belongs to the lost run, not to this one.
	holdClaim(engine, "item-"+testItem+"-r2", claimHold{project: testProject, owner: testOwner + testItem + "#2", renewed: time.Now()})

	close(gated.hold)
	receive(t, gated.returned)
	waitOn(t, condition(func() bool { return phaseCount(t, engine, dbos.WorkflowStatusError) == 1 }))

	assert.Empty(t, harness.agents.seen(), "the claim of the new run is not the claim of the orphan")
}

func TestRunAgent_AResumedRunQueuesNoPhaseAndStartsNoAgentBeforeItsFirstTrust(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, errFake.Error())

	started := len(harness.agents.seen())

	harness.agents.mu.Lock()
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	// The renewal of the fresh claim hangs, so the resumed run has no first trust.
	release, renewing := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	reached := sync.OnceFunc(func() { close(renewing) })
	t.Cleanup(unblock)
	harness.beats.hook(func() {
		reached()
		receive(t, release)
	})

	handle := resumeRun(t, engine, harness.client(t, testVersion))

	done := make(chan runOutcome, 1)

	go func() {
		result, err := resultOfHandle(t, engine.ctx, handle)
		done <- runOutcome{result: result, err: err}
	}()

	receive(t, renewing)
	assert.Zero(t, phaseCount(t, engine, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusPending), "no phase holds the login while the run has no trusted claim")
	assert.Len(t, harness.agents.seen(), started, "no agent starts while the run has no trusted claim")

	unblock()

	outcome := receive(t, done)
	require.NoError(t, outcome.err)
	assert.Equal(t, ItemResult{Item: testItem}, outcome.result)
	assert.Greater(t, len(harness.agents.seen()), started, "the new phase started its agent once the run held a trusted claim")
}

func TestAwaitClaim_AnOpenRunWithNoFirstTrustIsWaitedForUntilTheContextEnds(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := idleEngine(t, harness)
	run := runID(testItem, 1)

	open, err := engine.runOpen(run)
	require.NoError(t, err)
	assert.False(t, open, "a run that is not in the store is not open")

	enqueueRun(t, harness.client(t, testVersion), run, ItemInput{Item: testItem, Project: testProject}, testVersion)

	open, err = engine.runOpen(run)
	require.NoError(t, err)
	assert.True(t, open)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, _, err = engine.awaitClaim(ctx, PhaseInput{Run: run, Item: testItem})

	require.ErrorIs(t, err, context.Canceled)
}

func TestAwaitClaim_AnOpenRunIsWaitedForPastTheGraceTime(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := idleEngine(t, harness)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	clk.install(&engine.deps.Clock)
	engine.deps.Clock.Grace = 20 * time.Millisecond
	engine.deps.Clock.Poll = time.Millisecond

	run := runID(testItem, 1)
	enqueueRun(t, harness.client(t, testVersion), run, ItemInput{Item: testItem, Project: testProject}, testVersion)

	// A claim with no renewal yet makes each pass read the clock of the engine, so the reads count the passes of a wait for an open run.
	holdClaim(engine, run, claimHold{})

	done := claimWait(t, engine, run)

	// The grace time ends on the clock of the engine, and the wait goes on for the open run through passes after it.
	passesOfTheWait(t, clk, done, claimWaitPasses)
	clk.advance(20 * engine.deps.Clock.Grace)
	passesOfTheWait(t, clk, done, claimWaitPasses)
	holdClaim(engine, run, claimHold{renewed: clk.Now()})

	require.NoError(t, receive(t, done), "the run is open, so the grace time does not end the wait")
}

func TestAwaitClaim_TheGraceTimeCountsOnTheClockOfTheEngine(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	clk.install(&engine.deps.Clock)
	engine.deps.Clock.Poll = time.Millisecond
	engine.deps.Clock.Grace = time.Minute

	done := make(chan error, 1)
	reads := clk.readCount()

	go func() {
		_, _, err := engine.awaitClaim(t.Context(), PhaseInput{Run: "item-12-r9", Item: testItem})
		done <- err
	}()

	// Each pass of the wait reads the clock, so five reads show five passes that did not end the wait.
	waitOn(t, condition(func() bool { return clk.readCount() >= reads+5 }))

	select {
	case err := <-done:
		t.Fatalf("the wait ended before the grace time passed on the clock of the engine: %v", err)
	default:
	}

	clk.advance(time.Minute)

	require.ErrorIs(t, receive(t, done), errClaimLost)
}

func TestAwaitClaim_AGraceTimeLetsARunThatIsNotOpenYetTakeItsClaim(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	clk.install(&engine.deps.Clock)
	engine.deps.Clock.Grace = time.Minute
	engine.deps.Clock.Poll = time.Millisecond

	done := claimWait(t, engine, "run-late")

	// The claim comes after passes of the wait that did not end it, and the grace time is not over on the clock of the engine.
	passesOfTheWait(t, clk, done, claimWaitPasses)
	holdClaim(engine, "run-late", claimHold{renewed: clk.Now()})

	require.NoError(t, receive(t, done))
}

func TestAwaitClaim_AResumeThatTookAClaimForTheRunKeepsThePhaseWaitingPastTheGraceTime(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	clk.install(&engine.deps.Clock)
	engine.deps.Clock.Grace = 20 * time.Millisecond
	engine.deps.Clock.Poll = time.Millisecond

	// beehest resume saves the fresh token before it reopens a merge or a command job, and the run itself reopens later, as slowly as the host is.
	require.NoError(t, saveOwner(engine.dir, "item-12-r9", "owner-12"))

	saved := clk.Now()
	require.NoError(t, os.Chtimes(ownerPath(engine.dir, "item-12-r9"), saved, saved))

	done := claimWait(t, engine, "item-12-r9")

	passesOfTheWait(t, clk, done, claimWaitPasses)
	clk.advance(10 * engine.deps.Clock.Grace)
	passesOfTheWait(t, clk, done, claimWaitPasses)
	holdClaim(engine, "item-12-r9", claimHold{renewed: clk.Now()})

	require.NoError(t, receive(t, done))
}

// claimWaitPasses is the number of reads of the clock that shows at least one pass of awaitClaim that did not end it. A pass reads the clock a few times.
const claimWaitPasses = 20

// claimWait runs awaitClaim of the run in the background. The outcome is the error of the wait, or the error of the claim that it returned.
func claimWait(t *testing.T, engine *Engine, run string) <-chan error {
	t.Helper()

	done := make(chan error, 1)

	go func() {
		claim, _, err := engine.awaitClaim(t.Context(), PhaseInput{Run: run, Item: testItem})
		if err == nil {
			err = claim.Err()
		}

		done <- err
	}()

	return done
}

// passesOfTheWait waits for the reads of the clock that show passes of the wait, and fails the test when the wait has ended in the meantime.
func passesOfTheWait(t *testing.T, clk *leaseClock, done <-chan error, reads int) {
	t.Helper()

	from := clk.readCount()
	waitOn(t, condition(func() bool { return clk.readCount() >= from+reads || len(done) > 0 }))

	select {
	case err := <-done:
		t.Fatalf("the wait ended while it had to go on: %v", err)
	default:
	}
}

// The wait reads the age of the saved token on the clock of the engine, so the test sets the clock and the file time and calls the check once.
// No goroutine, sleep or poll takes part, so host load cannot change which branch runs.
func TestWaitOrStop_ATokenYoungerThanTheClaimLeaseKeepsThePhaseWaitingOnceTheGraceTimeIsOver(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	clk.install(&engine.deps.Clock)

	require.NoError(t, saveOwner(engine.dir, "item-12-r9", "owner-12"))

	saved := clk.Now().Add(-model.ClaimLease / 2)
	require.NoError(t, os.Chtimes(ownerPath(engine.dir, "item-12-r9"), saved, saved))

	in := PhaseInput{Run: "item-12-r9", Item: testItem}
	graceEnd := clk.Now().Add(-time.Second)

	require.NoError(t, engine.waitOrStop(in, "no trust yet", true, graceEnd), "the token is half a lease old, so the wait goes on")

	clk.advance(model.ClaimLease)

	require.ErrorIs(t, engine.waitOrStop(in, "no trust yet", true, graceEnd), errClaimLost, "the token is now older than the lease")
}

func TestAwaitClaim_ATokenThatIsNotYoungerThanTheClaimLeaseDoesNotKeepThePhaseWaiting(t *testing.T) {
	t.Parallel()

	cases := map[string]time.Duration{
		"older than the lease": -model.ClaimLease - time.Minute,
		"dated in the future":  time.Hour,
		"far in the future":    24 * time.Hour,
		"just past the lease":  -model.ClaimLease - time.Second,
	}

	for name, offset := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stopsByItself(t, offset)
		})
	}
}

// stopsByItself saves a token whose file time is offset from now and expects the phase to stop with the claim lost, not to wait for its context.
// A resume that died, or a run that failed, leaves its token behind, and a clock that was wrong when it wrote the file leaves one dated ahead.
func stopsByItself(t *testing.T, offset time.Duration) {
	t.Helper()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Grace = 20 * time.Millisecond
	engine.deps.Clock.Poll = storePoll

	require.NoError(t, saveOwner(engine.dir, "item-12-r9", "owner-12"))

	old := time.Now().Add(offset)
	require.NoError(t, os.Chtimes(ownerPath(engine.dir, "item-12-r9"), old, old))

	ctx, cancel := context.WithTimeout(t.Context(), soonBound)
	defer cancel()

	_, _, err := engine.awaitClaim(ctx, PhaseInput{Run: "item-12-r9", Item: testItem})

	require.ErrorIs(t, err, errClaimLost)
	require.NoError(t, ctx.Err(), "the phase stopped by itself and not by the end of the context")
}

func TestAwaitClaim_ARunThatEndedWithNoTrustStopsTheWaitWhenTheGraceTimeIsOver(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.Grace = 20 * time.Millisecond
	engine.deps.Clock.Poll = storePoll

	_, _, err := engine.awaitClaim(t.Context(), PhaseInput{Run: "item-12-r9", Item: testItem})

	require.ErrorIs(t, err, errClaimLost)
	require.ErrorContains(t, err, "holds no claim on the item")
}

// shortSleep is how long the machine sleeps in the stamp tests: below the trust limit, so no sleep reaches the limit by itself.
const shortSleep = 4 * time.Minute

// onLeaseClock is an engine over a test clock whose monotonic reading stays and whose wall reading jumps by each sleep. Its timers never fire.
func onLeaseClock(t *testing.T) (*harness, *Engine, *leaseClock) {
	t.Helper()

	harness := newHarness(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}

	timers := &timerSet{}

	return harness, launchedWith(t, harness, func(deps *Deps) {
		clk.install(&deps.Clock)
		deps.Clock.After = timers.after
	}), clk
}

// heldAttempt is an attempt of the run testRun that holds a claim for the item and has no first trust yet.
func heldAttempt(engine *Engine) *attempt {
	a := &attempt{id: testRun, in: ItemInput{Item: testItem, Project: testProject}, cancel: func() {}}
	engine.holds.add(a, claimHold{project: testProject, owner: testOwner})

	return a
}

func TestTrust_ATickRenewalAfterAShortSleepStampsTheWallReading(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(shortSleep)
	run.engine.beatClaims()
	assert.Len(t, run.harness.beats.seen(), 1, "a sleep below the limit renews at the tick, as before")

	run.clock.advance(trustLimit - time.Second)

	_, err := run.engine.claimed(testRun, testItem, testProject)
	require.NoError(t, err)
	assert.Len(t, run.harness.beats.seen(), 1, "the tick stamped the wall reading of the renewal, so the sleep before it does not age the claim again")

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestTrust_ARunThatReachedItsReleaseStampsTheWallReadingOfItsReplay(t *testing.T) {
	t.Parallel()

	harness, engine, clk := onLeaseClock(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	renewals := len(harness.beats.seen())
	a := heldAttempt(engine)

	clk.sleep(shortSleep)
	require.NoError(t, engine.trustClaim(t.Context(), a, claimTake{owner: testOwner + testItem}))
	assert.Len(t, harness.beats.seen(), renewals, "a run that reached its release renews nothing")

	clk.advance(trustLimit - time.Second)

	_, _, reason, _ := engine.holds.distrust(testRun, engine.deps.Clock)
	assert.Empty(t, reason, "the claim is trusted for the replay from the moment it was stamped, whatever the machine slept before")
}

func TestTrust_ATakeThatBeganBeforeASleepKeepsItsOwnWallReading(t *testing.T) {
	t.Parallel()

	_, engine, clk := onLeaseClock(t)
	a := heldAttempt(engine)
	took := clk.Now()

	clk.sleep(wakeSleep)
	require.NoError(t, engine.firstTrust(t.Context(), a, claimTake{owner: testOwner, took: took}))

	_, _, woke := engine.holds.woken(testRun, engine.deps.Clock)
	assert.True(t, woke, "the lease began at the take, before the sleep, so the claim is unverified after it")
}

func TestTrust_AFirstRenewalAfterAShortSleepStampsTheWallReading(t *testing.T) {
	t.Parallel()

	harness, engine, clk := onLeaseClock(t)
	a := heldAttempt(engine)

	clk.sleep(shortSleep)
	require.NoError(t, engine.firstRenewal(t.Context(), a, testOwner))
	assert.Len(t, harness.beats.seen(), 1)

	clk.advance(trustLimit - time.Second)

	_, _, reason, _ := engine.holds.distrust(testRun, engine.deps.Clock)
	assert.Empty(t, reason, "the renewal stamped its own wall reading, so the sleep before it does not age the claim again")
}

// blockingBeats answers a renewal, once on is set, by waiting for its context to end. It reports how much time that context had when the call began.
type blockingBeats struct {
	beats
	on   atomic.Bool
	left chan time.Duration
}

func (b *blockingBeats) Beat(ctx context.Context, project, owner string) (string, error) {
	if !b.on.Load() {
		return b.beats.Beat(ctx, project, owner)
	}

	deadline, _ := ctx.Deadline()
	b.left <- time.Until(deadline)

	<-ctx.Done()

	return "", ctx.Err()
}

func TestTrust_AVerificationRenewalThatHangsEndsAtTheNormalLimitAndGivesUpTheClaim(t *testing.T) {
	t.Parallel()

	const limit = 200 * time.Millisecond

	hanging := &blockingBeats{left: make(chan time.Duration, 1)}
	run := runTimed(t, func(deps *Deps) {
		hanging.beats, deps.Beats = deps.Beats, hanging
		deps.Clock.Beat = limit
	})

	hanging.on.Store(true)
	run.clock.sleep(wakeSleep)
	run.engine.beatClaims()

	left := receive[time.Duration](t, hanging.left)
	assert.Positive(t, left, "the renewal runs under the normal limit of a renewal, not under no time")
	assert.LessOrEqual(t, left, limit)

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	require.ErrorContains(t, outcome.err, "after a wake, the claim renewal failed")
}

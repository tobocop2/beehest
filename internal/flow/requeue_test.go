package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// These tests run the example round with a fake clock that moves one minute at each reading, so a requeue timer of minutes ends in real milliseconds.
// The result waits poll at 10 ms, and the loops that count the passes of the round keep the poll of the harness, so each phase of a child ends at once and the pass counts stay the same.

const requeueKey = "requeue_minutes"

// requeueEndShare is the share of the remaining time of the test that a wait leaves, so a wait that hangs fails with its message.
const requeueEndShare = 5

// requeueClockReadings is the number of readings of the fake clock, one minute each, that a round with the timer off lets pass: many times the default timer.
const requeueClockReadings = 60

// requeueReady is a queued item with no branch: its child ends at once.
const requeueReady = "9"

// requeueQueue counts the queue passes of the round by the reads of the open pull requests and hides one row until the first pass has read the queue.
type requeueQueue struct {
	*servedOnce

	hide string
}

func (q *requeueQueue) passes() int {
	q.seenMu.Lock()
	defer q.seenMu.Unlock()

	return q.reads
}

func (q *requeueQueue) ItemList(ctx context.Context, project, label string) ([]model.Item, error) {
	n := q.passes()

	items, err := q.servedOnce.ItemList(ctx, project, label)
	if n == 0 && q.hide != "" {
		items = slices.DeleteFunc(items, func(item model.Item) bool { return item.ID == q.hide })
	}

	return items, err
}

// requeueRound is a round over the item 1 (held until release) and, when hidden, the ready row 9 that the first queue read does not show. Its ticks count the readings of the fake clock.
type requeueRound struct {
	rig     *roundRig
	queue   *requeueQueue
	release chan struct{}
	engine  *Engine
	done    chan runOutcome
	client  *Client
	owner   *answering
	ticks   atomic.Int64
}

func startRequeue(t *testing.T, items string, hidden, hold bool, change func(*roundRig)) *requeueRound {
	t.Helper()

	rig := newRoundRig(t, items)
	rig.setRound("lane_cap", json.Number("4"))

	if change != nil {
		change(rig)
	}

	p := &requeueRound{rig: rig, release: make(chan struct{})}

	if hold {
		p.release = holdItems(rig.h, "1")
	}

	served, isServed := rig.h.queue.(*servedOnce)
	require.True(t, isServed, "the queue of the rig is the served queue")

	p.queue = &requeueQueue{servedOnce: served}
	if hidden {
		p.queue.hide = requeueReady
	}

	rig.h.queue = p.queue

	start := time.Now()

	p.engine = rig.engineWith(t, func(deps *Deps) {
		deps.Clock.Reading = func() time.Time { return start.Add(time.Duration(p.ticks.Add(1)) * time.Minute) }
		deps.Clock.Window = 20 * time.Millisecond
		deps.Clock.OwnerWait = 10 * time.Millisecond
		deps.Clock.Result = 10 * time.Millisecond
	})
	rig.last = p.engine

	p.done = make(chan runOutcome, 1)

	roundItem := model.RoundItem(rig.roundBaseOf(t))

	go func() {
		result, err := p.engine.runEntry(roundItem, testProject, rig.file, "", modeOff())
		p.done <- runOutcome{result: result, err: err}
	}()

	p.client = rig.h.client(t, testVersion)
	p.owner = &answering{}

	return p
}

// requeueEnd is the time at which a wait of these tests gives up: near the end of the test, or after eventTimeout when the test has no limit.
func requeueEnd(t *testing.T) time.Time {
	t.Helper()

	if end, limited := t.Deadline(); limited {
		return end.Add(-time.Until(end) / requeueEndShare)
	}

	return time.Now().Add(eventTimeout)
}

// requeueUntil polls the condition until it holds or the test is near its end, and reports whether it held.
func requeueUntil(t *testing.T, cond func() bool) bool {
	t.Helper()

	end := requeueEnd(t)

	for time.Now().Before(end) {
		if cond() {
			return true
		}

		time.Sleep(20 * time.Millisecond)
	}

	return cond()
}

// finish lets the held child go and answers the owner until the run of the round item and its chain of passes end. It reports false when they did not end before requeueEnd.
func (p *requeueRound) finish(t *testing.T) (runOutcome, bool) {
	t.Helper()

	select {
	case <-p.release:
	default:
		close(p.release)
	}

	var (
		out   runOutcome
		begun bool
	)

	end := requeueEnd(t)

	for time.Now().Before(end) {
		if !begun {
			select {
			case out = <-p.done:
				begun = true
			default:
			}
		}

		p.rig.answerOnce(t, p.client, p.owner)

		if begun && !p.chainRuns(t) {
			return out, true
		}

		time.Sleep(50 * time.Millisecond)
	}

	return runOutcome{}, false
}

// chainRuns reports whether a pass of the round runs now.
func (p *requeueRound) chainRuns(t *testing.T) bool {
	t.Helper()

	return chainRuns(passRunsOf(t, p.client, p.rig.roundBaseOf(t)))
}

func (p *requeueRound) reads() int { return p.queue.passes() }

func (p *requeueRound) started(item string) bool { return slices.Contains(p.rig.kids.started(), item) }

// requeueSettings is the text of the settings, or the refusal, with the requeue key set to value. A nil value leaves the key out.
func requeueSettings(t *testing.T, value any) (string, string) {
	t.Helper()

	settings := roundSettings()
	if value != nil {
		settings[requeueKey] = value
	}

	shown, err := settingsOf(t, roundVars(settings))
	if err != nil {
		return "", err.Error()
	}

	return shown, ""
}

// requeueSpawned reports whether pass n of the round recorded a spawn step.
func requeueSpawned(t *testing.T, engine *Engine, n int) bool {
	t.Helper()

	return strings.Contains(strings.Join(stepNames(t, engine), " "), fmt.Sprintf("spawn:round-spawn-%d#", n))
}

func requeueStateOf(t *testing.T, out ItemResult) string {
	t.Helper()

	var value roundValue

	require.NoError(t, json.Unmarshal(out.Value, &value))

	return value.State
}

func TestRound_TheSettingsGiveTheRequeueMinutesTheDefaultOfTenAndTakeZeroAndAWholeNumber(t *testing.T) {
	t.Parallel()

	shown, refusal := requeueSettings(t, nil)
	require.Empty(t, refusal)
	assert.Contains(t, shown, `"requeue_minutes": 10`, "the default")

	shown, refusal = requeueSettings(t, json.Number("0"))
	assert.Empty(t, refusal, "zero turns the timer off and is accepted")
	assert.Contains(t, shown, `"requeue_minutes": 0`)

	shown, refusal = requeueSettings(t, json.Number("7"))
	assert.Empty(t, refusal, "seven is accepted")
	assert.Contains(t, shown, `"requeue_minutes": 7`)
}

func TestRound_ARequeueMinutesBelowZeroOrOfAnotherTypeOrAboveTheLimitIsRefusedWithTheKey(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		value any
		text  string
	}{
		"below_zero":    {json.Number("-1"), "vars.round.requeue_minutes is -1"},
		"float":         {json.Number("1.5"), "vars.round.requeue_minutes"},
		"string":        {"10", "vars.round.requeue_minutes"},
		"bool":          {true, "vars.round.requeue_minutes"},
		"above_limit":   {json.Number("1441"), "vars.round.requeue_minutes is 1441"},
		"at_the_limit":  {json.Number("1440"), ""},
		"much_too_high": {json.Number("999999999999"), "vars.round.requeue_minutes"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, refusal := requeueSettings(t, c.value)
			if c.text == "" {
				assert.Empty(t, refusal, "the limit itself is accepted")

				return
			}

			require.NotEmpty(t, refusal)
			assert.Contains(t, refusal, c.text)
			assert.NotContains(t, refusal, "is not a round setting", "the key is known, so the refusal is about the value")
		})
	}
}

func TestRound_TheRequeueTimerOffReadsTheQueueOnlyWhenAChildEnds(t *testing.T) {
	t.Parallel()

	p := startRequeue(t, "1 "+requeueReady, true, true, func(rig *roundRig) { rig.setRound(requeueKey, json.Number("0")) })

	require.True(t, requeueUntil(t, func() bool { return p.reads() >= 1 }), "the first pass reads the queue")
	require.True(t, requeueUntil(t, func() bool { return p.ticks.Load() >= requeueClockReadings }), "the clock runs far past the default timer")

	assert.Equal(t, 1, p.reads(), "a held child and a clock that moves: one queue read")
	assert.False(t, p.started(requeueReady), "the hidden row is not spawned")

	_, ended := p.finish(t)
	assert.True(t, ended, "the round ends after the child ends and the owner answers")
	assert.GreaterOrEqual(t, p.reads(), 2, "the end of the child starts the next pass")
}

func TestRound_TheRequeueTimerStartsAPassThatSpawnsAReadyRowIntoAFreeLaneWhileAChildRuns(t *testing.T) {
	t.Parallel()

	p := startRequeue(t, "1 "+requeueReady, true, true, func(rig *roundRig) { rig.setRound(requeueKey, json.Number("10")) })

	ok := requeueUntil(t, func() bool { return p.reads() >= 2 && requeueSpawned(t, p.engine, 2) })
	assert.True(t, ok, "the timer starts pass 2 while child 1 is held, and pass 2 spawns the ready row: reads=%d", p.reads())

	assert.True(t, p.chainRuns(t), "the chain of passes goes on: the open child 1 was not canceled or lost")
	assert.False(t, itemEnded(p.rig.last, "1"), "child 1 is held and still open")

	_, _ = p.finish(t)
}

func TestRound_TheRequeueTimerReadsTheQueueAgainAndKeepsTheOpenChildWhenNoRowIsReady(t *testing.T) {
	t.Parallel()

	p := startRequeue(t, "1", false, true, func(rig *roundRig) { rig.setRound(requeueKey, json.Number("10")) })

	ok := requeueUntil(t, func() bool { return p.reads() >= 3 })
	assert.True(t, ok, "two timers end, so the queue is read in pass 2 and pass 3 with child 1 open: reads=%d", p.reads())

	names := strings.Join(stepNames(t, p.engine), " ")
	assert.NotContains(t, names, "round-spawn-2", "no ready row, no second spawn")
	assert.Contains(t, names, "round-gather-2", "the gather waits again")

	_, _ = p.finish(t)
}

func TestRound_TheRequeueTimerSpawnsNothingWhenEveryLaneIsBusy(t *testing.T) {
	t.Parallel()

	p := startRequeue(t, "1 "+requeueReady, true, true, func(rig *roundRig) {
		rig.h.opts.MaxConcurrent = 1
		rig.h.opts.PerLogin = 1
		rig.setRound(requeueKey, json.Number("10"))
	})

	ok := requeueUntil(t, func() bool { return p.reads() >= 3 })
	assert.True(t, ok, "the timer reads the queue again: reads=%d", p.reads())
	assert.False(t, requeueSpawned(t, p.engine, 2), "the ready row waits: the one slot of the items queue holds child 1")
	assert.False(t, requeueSpawned(t, p.engine, 3), "no spawn in a later pass either")

	_, _ = p.finish(t)
}

func TestRound_AChildThatEndsBeforeTheRequeueTimerStartsTheNextPassAtOnce(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, requeueReady)
	rig.setRound(requeueKey, json.Number("1440"))

	engine := rig.engine(t)
	rig.last = engine

	out, err := rig.runOn(t, engine)
	require.NoError(t, err)
	assert.Equal(t, "waiting", requeueStateOf(t, out))

	names := strings.Join(stepNames(t, engine), " ")
	assert.Contains(t, names, "item_list:round-queue-2-items#", "the end of the child starts pass 2")
	assert.NotContains(t, names, "item_list:round-queue-4-items#", "no timer pass between")
}

func TestRound_ARoundThatFindsNothingToMoveEndsWaitingAfterOneQueueReadWhateverTheTimer(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound(requeueKey, json.Number("1440"))

	engine := rig.engine(t)
	rig.last = engine

	out, err := rig.runOn(t, engine)
	require.NoError(t, err)
	assert.Equal(t, "waiting", requeueStateOf(t, out), "the pass that finds nothing to move returns waiting")

	names := strings.Join(stepNames(t, engine), " ")
	assert.Contains(t, names, "item_list:round-queue-1-items#")
	assert.NotContains(t, names, "item_list:round-queue-2-items#", "one queue read")
}

func TestRound_TimerPassesDoNotUseUpThePassBound(t *testing.T) {
	t.Parallel()

	// The test lowers the bound of the copy of the example to 2, so that a few timer passes stand for 500.
	p := startRequeue(t, "1", false, true, func(rig *roundRig) {
		rig.setRound(requeueKey, json.Number("1"))
		rewriteExample(t, rig, swap{"MAX_PASSES = 500\n", "MAX_PASSES = 2\n"})
	})

	ok := requeueUntil(t, func() bool { return p.reads() >= 8 })
	assert.True(t, ok, "more timer passes than the bound of 2: reads=%d", p.reads())

	assert.True(t, p.chainRuns(t), "the chain did not end at the pass bound: timer passes stand outside it")

	_, _ = p.finish(t)
}

// swap is a text of the example and the text that replaces it.
type swap struct{ from, to string }

// rewriteExample makes each swap in the copy of the example that the rig runs, and fails when a text is not there.
func rewriteExample(t *testing.T, rig *roundRig, swaps ...swap) {
	t.Helper()

	data, err := os.ReadFile(rig.file)
	require.NoError(t, err)

	text := string(data)

	for _, one := range swaps {
		require.Contains(t, text, one.from, "the example holds the text to replace")

		text = strings.Replace(text, one.from, one.to, 1)
	}

	require.NoError(t, os.WriteFile(rig.file, []byte(text), 0o600)) //nolint:gosec // the copy of the example goes to a temporary folder of the test
}

// firstPassOfBoundedRound runs the round over an empty queue with the bound of the example lowered, and returns whether pass 1 read the queue and the text that the round ends with.
// A pass whose number is above the bound reads nothing and ends the chain waiting with a message.
func firstPassOfBoundedRound(t *testing.T, minutes string, swaps ...swap) (bool, string) {
	t.Helper()

	rig := newRoundRig(t, "")
	rig.setRound(requeueKey, json.Number(minutes))
	rewriteExample(t, rig, swaps...)

	engine := rig.engine(t)
	rig.last = engine

	out, err := rig.runOn(t, engine)
	require.NoError(t, err)
	require.Equal(t, "waiting", requeueStateOf(t, out), "the round ends waiting")
	require.Len(t, rig.questions, 1)

	return strings.Contains(strings.Join(stepNames(t, engine), " "), "item_list:round-queue-1-items#"), rig.questions[0]
}

func TestRound_TheRequeueTimerAddsAFiniteNumberOfPassesToTheBound(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile(newRoundRig(t, "").file)
	require.NoError(t, err)

	found := regexp.MustCompile(`(?m)^MAX_TIMER_PASSES = (\d+)$`).FindSubmatch(source)
	require.NotNil(t, found, "the example sets the timer passes")

	most, err := strconv.Atoi(string(found[1]))
	require.NoError(t, err)
	assert.Positive(t, most)
	assert.LessOrEqual(t, most, 1_000_000, "the timer passes are a finite number that a round can reach")

	none := swap{"MAX_PASSES = 500\n", "MAX_PASSES = 0\n"}

	read, _ := firstPassOfBoundedRound(t, "10", none, swap{"MAX_TIMER_PASSES = " + string(found[1]) + "\n", "MAX_TIMER_PASSES = 1\n"})
	assert.True(t, read, "with a timer, the timer passes add to the bound, so pass 1 runs")

	read, message := firstPassOfBoundedRound(t, "10", none, swap{"MAX_TIMER_PASSES = " + string(found[1]) + "\n", "MAX_TIMER_PASSES = 0\n"})
	assert.False(t, read, "a pass above the bound reads no queue")
	assert.Contains(t, message, "beehest round continue main")
}

func TestRound_ARequeueTimerOfZeroKeepsTheBoundOfThePassesOfTheExample(t *testing.T) {
	t.Parallel()

	read, message := firstPassOfBoundedRound(t, "0", swap{"MAX_PASSES = 500\n", "MAX_PASSES = 0\n"})
	assert.False(t, read, "no timer, no timer passes: the bound is the passes of the example")
	assert.Contains(t, message, "the most that one chain of passes runs")
}

// gatherDeadline returns the output of the recorded deadline step of the first gather wait of the round, or false when it is not recorded yet.
func gatherDeadline(engine *Engine) (string, bool) {
	rows, err := engine.store().List()
	if err != nil {
		return "", false
	}

	for _, row := range rows {
		if !strings.HasPrefix(row.ID, passPrefix) {
			continue
		}

		if text, found := gatherDeadlineOf(engine, row.ID); found {
			return text, true
		}
	}

	return "", false
}

// gatherDeadlineOf is gatherDeadline for the steps of one pass run.
func gatherDeadlineOf(engine *Engine, id string) (string, bool) {
	steps, err := dbos.GetWorkflowSteps(engine.ctx, id)
	if err != nil {
		return "", false
	}

	for _, step := range steps {
		if strings.HasPrefix(step.StepName, "first_of:round-gather-1#") && strings.HasSuffix(step.StepName, ".deadline") {
			text, isText := step.Output.(string)

			return text, isText
		}
	}

	return "", false
}

func TestRound_TheDeadlineOfTheGatherWaitIsTheRequeueMinutesAfterTheStart(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.setRound(requeueKey, json.Number("7"))

	release := holdItems(rig.h, "1")

	defer close(release)

	// The clock stands still, so the deadline that the round records minus this time is the length of the timer.
	start := time.Date(2031, time.March, 4, 5, 6, 7, 0, time.UTC)

	engine := rig.engineWith(t, func(deps *Deps) {
		deps.Clock.Reading = func() time.Time { return start }
		deps.Clock.Window = 20 * time.Millisecond
	})
	rig.last = engine

	ran := make(chan error, 1)

	roundItem := model.RoundItem(rig.roundBaseOf(t))

	go func() {
		_, runErr := engine.runEntry(roundItem, testProject, rig.file, "", modeOff())
		ran <- runErr
	}()

	var recorded string

	waitOn(t, condition(func() bool {
		var found bool

		recorded, found = gatherDeadline(engine)

		return found
	}))

	millis, err := strconv.ParseInt(recorded, 10, 64)
	require.NoError(t, err)
	assert.Equal(t, 7*time.Minute, time.UnixMilli(millis).Sub(start), "the timer of the gather wait is requeue_minutes minutes")
}

func TestRound_ARestartDuringTheGatherWaitKeepsTheDeadlineOfTheTimer(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.setRound(requeueKey, json.Number("1440"))

	release := holdItems(rig.h, "1")
	stopped, stop := context.WithCancel(t.Context())

	deps := rig.deps()
	deps.Gate = rig.itemGate()

	first, err := NewEngine(stopped, rig.h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	roundItem := model.RoundItem(rig.roundBaseOf(t))

	_, err = first.runEntry(roundItem, testProject, rig.file, "", modeOff())
	require.NoError(t, err, "pass 0 ends at once and asks for pass 1, which waits in its gather")

	var before string

	waitOn(t, condition(func() bool {
		var found bool

		before, found = gatherDeadline(first)

		return found
	}))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))

	close(release)

	// The second engine recovers the pass that the first one left open, and the chain goes on from its record.
	second := rig.engine(t)
	rig.last = second

	base := rig.roundBaseOf(t)
	client := rig.h.client(t, testVersion)
	rig.awaitChain(t, client, &answering{}, base)

	out, err := rig.lastResult(second, roundChain{passes: passRunsOf(t, client, base)})
	require.NoError(t, err)
	assert.Equal(t, "waiting", requeueStateOf(t, out))

	after, found := gatherDeadline(second)
	require.True(t, found)
	assert.Equal(t, before, after, "the restart keeps the first deadline of the wait")

	names := strings.Join(stepNames(t, second), " ")
	assert.Contains(t, names, "item_list:round-queue-2-items#", "the end of the child starts pass 2")
	assert.NotContains(t, names, "round-gather-2", "the timer of a day did not fire: pass 2 had no child to gather")
}

func TestRound_ADryRunWithTheRequeueTimerOnEndsAtOnce(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	vars := roundVars(with(roundSettings(), map[string]any{"base": "integration", requeueKey: json.Number("10")}))

	require.NoError(t, DryRun(t.Context(), flowModules(), dryRoundFile, "round/integration", nil, &out, WithVars(vars)), out.String())

	assert.Contains(t, out.String(), "next_pass:round-next-0#1", "the dry run runs pass 0, which asks for pass 1")
	assert.NotContains(t, out.String(), "round-queue", "the dry run starts no pass, so it reads no queue")
	assert.NotContains(t, out.String(), "first_of", "a dry run starts no pass, so it gathers nothing")
}

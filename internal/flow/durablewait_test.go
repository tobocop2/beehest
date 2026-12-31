package flow

import (
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// jumpingClock is the wall clock of an engine that a test moves, as a wake from a sleep of the machine or a change of the time does.
// It counts its readings, so a test can tell that a wait read the clock again.
type jumpingClock struct {
	ahead atomic.Int64
	reads atomic.Int64
}

func (c *jumpingClock) now() time.Time {
	c.reads.Add(1)

	return wallNow().Add(time.Duration(c.ahead.Load()))
}

func (c *jumpingClock) jump(d time.Duration) { c.ahead.Add(int64(d)) }

// recordedSleeps is the count of the ends of waits that the run holds.
func recordedSleeps(engine *Engine) (int, error) {
	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)

	count := 0

	for _, step := range steps {
		if step.StepName == sleepStep {
			count++
		}
	}

	return count, err
}

// waitsFor waits until the run records the end of a wait.
func waitsFor(t *testing.T, engine *Engine) {
	t.Helper()

	waitOn(t, waiting[struct{}]{what: "the run to record the end of its wait", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		count, err := recordedSleeps(engine)

		return struct{}{}, err == nil && count > 0, nil
	}})
}

const hourNap = "def main(item):\n    s = sleep(\"1h\", name = \"nap\")\n    fail(\"SLEPT %s\" % s.slept)\n"

func TestSleep_AClockThatJumpsForwardEndsTheWait(t *testing.T) {
	t.Parallel()

	for name, flow := range map[string]string{
		"the_sleep_builtin":            hourNap,
		"the_wait_between_two_retries": "def main(item):\n    command(run = [\"fetch\"], retries = 1, backoff = \"10m\", name = \"fetch\")\n    fail(\"SLEPT\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clock := &jumpingClock{}
			h := newHarness(t)
			h.reading = clock.now
			h.commands.reply = codes(7, 0)
			h.flowIs(t, flow)
			engine := h.engine(t)

			done := runInBackground(engine, testItem)
			waitsFor(t, engine)
			clock.jump(2 * time.Hour)

			require.ErrorContains(t, receive(t, done).err, "SLEPT")
		})
	}
}

func TestLoginStep_AClockThatJumpsPastTheResetEndsTheWait(t *testing.T) {
	t.Parallel()

	clock := &jumpingClock{}
	h := newHarness(t)
	h.reading = clock.now
	h.picker = &capLogins{refusals: 1, refusal: &capRefusal{text: "no claude runner is under both caps", reset: wallNow().Add(time.Hour)}}
	engine := h.engine(t)

	done := runInBackground(engine, testItem)
	waitsFor(t, engine)
	clock.jump(2 * time.Hour)

	require.NoError(t, receive(t, done).err)
}

func TestSleep_AClockThatJumpsBackDoesNotMakeTheWaitLonger(t *testing.T) {
	t.Parallel()

	const length = 4 * time.Second

	clock := &jumpingClock{}
	h := newHarness(t)
	h.reading = clock.now
	h.flowIs(t, "def main(item):\n    sleep(\""+length.String()+"\", name = \"nap\")\n    fail(\"WOKE\")\n")
	engine := h.engine(t)

	began := time.Now()
	done := runInBackground(engine, testItem)
	waitsFor(t, engine)
	clock.jump(-time.Hour)

	require.ErrorContains(t, receive(t, done).err, "WOKE")
	assert.GreaterOrEqual(t, time.Since(began), length, "the wait did not end early")
}

func TestSleep_AClockThatJumpsForwardAfterARestartEndsTheResumedWait(t *testing.T) {
	t.Parallel()

	for name, jumpsBeforeTheRestart := range map[string]bool{"while_no_engine_runs": true, "in_the_resumed_wait": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clock := &jumpingClock{}
			h := newHarness(t)
			h.reading = clock.now
			file := writeFlow(t, hourNap)
			interruptedAfterTheDeadlineIsRecorded(t, h, file)

			if jumpsBeforeTheRestart {
				clock.jump(2 * time.Hour)
			}

			next := h.engine(t)
			seen := clock.reads.Load()
			done := make(chan error, 1)

			go func() {
				_, err := next.RunFile(testItem, testProject, file, modeOff())
				done <- err
			}()

			if !jumpsBeforeTheRestart {
				// The resumed wait reads the clock for its time left and then once for each part.
				waitOn(t, condition(func() bool { return clock.reads.Load() >= seen+3 }))
				clock.jump(2 * time.Hour)
			}

			err := waitOn(t, waiting[error]{what: "the resumed sleep to end", run: runOfEngine(t, next), ch: done})
			if jumpsBeforeTheRestart {
				require.Error(t, err)
				assert.Regexp(t, `SLEPT 0$`, err.Error(), "no time was left at the restart")
			} else {
				require.ErrorContains(t, err, "SLEPT ")
			}
		})
	}
}

func TestSleep_AWaitThatCannotBeRecordedIsAnError(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	// A context of no run records no step.
	_, err := engine.sleep(engine.ctx, time.Hour)

	require.Error(t, err)
}

func TestSleep_TheRecordedEndIsRoundedUpToTheNextMillisecond(t *testing.T) {
	t.Parallel()

	start := time.UnixMilli(1_900_000_000_000).Add(500 * time.Microsecond)
	h := newHarness(t)
	h.reading = func() time.Time { return start }
	h.flowIs(t, "def main(item):\n    sleep(\"1ms\", name = \"nap\")\n    fail(\"WOKE\")\n")
	engine := h.engine(t)

	require.ErrorContains(t, receive(t, runInBackground(engine, testItem)).err, "WOKE")

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var ends []int64

	for _, step := range steps {
		if step.StepName == sleepStep {
			ends = append(ends, recordedTime(step.Output).UnixMilli())
		}
	}

	// The wake is at 1.5 ms after the whole millisecond of the start, and the record holds the next whole one.
	assert.Equal(t, []int64{1_900_000_000_002}, ends, strconv.Quote("a wait never ends early"))
}

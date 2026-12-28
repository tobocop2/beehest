package flow

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordedWait is the test of a wait that a test of the wait reads the failure from. Fatalf keeps the text and ends the goroutine of the wait, as FailNow ends a test.
type recordedWait struct{ text *string }

func (recordedWait) Helper() {}

func (r recordedWait) Fatalf(format string, args ...any) {
	*r.text = fmt.Sprintf(format, args...)

	runtime.Goexit()
}

// failureOfWait runs the wait in its own goroutine and returns the text of its failure, or "" when the wait found its fact.
func failureOfWait[T any](w waiting[T], window time.Duration) string {
	var text string

	done := make(chan struct{})

	go func() {
		defer close(done)

		waitOnFor(recordedWait{text: &text}, w, window)
	}()

	<-done

	return text
}

func neverFound() (int, bool, error) { return 0, false, nil }

// stuckWindow is the window of the guard in the tests that need it to be longer than the 100 ms tick of the wait, so a guard that a tick resets never fires.
const stuckWindow = 300 * time.Millisecond

func TestWaitOn_ARunThatRecordsAStepInEachWindowOfTheGuardKeepsTheWaitOpenPastTheWindow(t *testing.T) {
	t.Parallel()

	// The wait reads every 100 ms. The fact comes at the sixth read, after the first window of 400 ms and before the cap of three windows.
	const window = 400 * time.Millisecond

	var checks, reads atomic.Int32

	read := func() (int, bool, error) { return 7, reads.Add(1) >= 6, nil }
	steps := func() (int, error) { return int(checks.Add(1)), nil }

	got := waitOnFor(t, waiting[int]{what: "a fact that comes at the sixth read", read: read, steps: steps}, window)

	assert.Equal(t, 7, got)
	assert.GreaterOrEqual(t, checks.Load(), int32(2), "the guard fired and read the steps of the run")
}

func TestWaitOn_ARunThatHasStoppedAtStepsAboveZeroFailsTheWaitInTheFirstWindow(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	steps := func() (int, error) {
		calls.Add(1)

		return 5, nil
	}

	failure := failureOfWait(waiting[int]{what: "a fact of a stuck run", read: neverFound, steps: steps}, stuckWindow)

	assert.Contains(t, failure, "recorded no new step in the last 300ms; it has 5")
	assert.Equal(t, int32(2), calls.Load(), "one read of the steps when the wait began, and one at the end of the first window")
}

func TestWaitOn_ARunThatRecordsStepsWithoutEndFailsTheWaitAtTheCapOfWindows(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	steps := func() (int, error) { return int(calls.Add(1)), nil }

	failure := failureOfWait(waiting[int]{what: "a fact that never comes", read: neverFound, steps: steps}, stuckWindow)

	assert.Contains(t, failure, "the run still records steps")
	assert.Contains(t, failure, fmt.Sprintf("the wait ends after %d windows", waitCapWindows))
	assert.Equal(t, int32(1+waitCapWindows), calls.Load(), "one read when the wait began and one at the end of each window")
}

func TestWaitOn_AStepCountThatCannotBeReadFailsTheWaitAtTheEndOfTheFirstWindow(t *testing.T) {
	t.Parallel()

	steps := func() (int, error) { return 0, errors.New("the store is gone") }

	failure := failureOfWait(waiting[int]{what: "a fact of a run", read: neverFound, steps: steps}, 100*time.Millisecond)

	assert.Contains(t, failure, "the steps of the run cannot be read: the store is gone")
}

func TestWaitOn_AFactThatComesBeforeTheFirstWindowEndsIsTheResultOfTheWait(t *testing.T) {
	t.Parallel()

	read := func() (int, bool, error) { return 9, true, nil }

	assert.Empty(t, failureOfWait(waiting[int]{what: "a fact that is there", read: read}, time.Minute))
}

func TestWaitOn_AdvancedSaysWhetherTheCountOfStepsGrewAndKeepsTheHighestCount(t *testing.T) {
	t.Parallel()

	errRead := errors.New("steps unreadable")

	count := func(n int, err error) func() (int, error) { return func() (int, error) { return n, err } }

	for _, tc := range []struct {
		name  string
		steps func() (int, error)
		want  int
		moved bool
		err   error
	}{
		{"no run and no count never advances", nil, 3, false, nil},
		{"a count above the seen one moves", count(5, nil), 5, true, nil},
		{"the same count does not move", count(3, nil), 3, false, nil},
		{"a lower count does not move", count(2, nil), 3, false, nil},
		{"a read that fails is an error", count(0, errRead), 3, false, errRead},
	} {
		got, moved, err := waiting[int]{steps: tc.steps}.advanced(3)

		assert.Equal(t, tc.want, got, tc.name)
		assert.Equal(t, tc.moved, moved, tc.name)
		assert.ErrorIs(t, err, tc.err, tc.name)
	}
}

func TestWaitOn_TheStepsOfARunAreTheStepsItRecorded(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	engine := rig.h.engine(t)
	run := runOfEngine(t, engine)

	_, err := runPipeline(engine, file)
	require.NoError(t, err)

	recorded, err := run.stepsDone()
	require.NoError(t, err)
	assert.Positive(t, recorded, "a finished run recorded its steps")

	got, moved, err := waiting[int]{run: run}.advanced(0)
	require.NoError(t, err)
	assert.True(t, moved, "a wait with a run reads the steps of that run")
	assert.Equal(t, recorded, got)
}

func TestWaitOn_ARunThatWaitsPastTheBoundFailsTheWaitWithItsDeadlineAndNotAtTheGuard(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    wait(name = \"ask\", question = \"What now?\", timeout = \"1h\")\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	failure := failureOfWait(waiting[int]{what: "a fact that never comes", run: runOfClient(t, client), read: neverFound}, eventTimeout)

	assert.Contains(t, failure, "the run "+testRun+" waits in step")
	assert.NotContains(t, failure, "recorded no new step", "the look at the run ends the wait, not the guard")

	require.NoError(t, client.Reply(testItem, Reply{Text: "go on"}))
	require.NoError(t, waitOn(t, waiting[runOutcome]{what: "the run to end with the answer", run: runOfClient(t, client), ch: done}).err)
}

// runThatEnded runs a workflow to its end and returns the run.
func runThatEnded(t *testing.T) *runRef {
	t.Helper()

	return runThatEndedWith(t, "def main(item):\n    pass\n")
}

// runThatEndedWith is runThatEnded with the flow of the run. A flow that fails ends the run with an error.
func runThatEndedWith(t *testing.T, flow string) *runRef {
	t.Helper()

	h := newHarness(t)
	h.flowIs(t, flow)

	_, err := h.engine(t).Run(testItem, testProject)
	require.Equal(t, strings.Contains(flow, "fail("), err != nil, "the end of the run: %v", err)

	return runOfClient(t, h.client(t, testVersion))
}

func TestWaitOn_ARunThatEndedKeepsTheWaitOpenUntilItsCallReturns(t *testing.T) {
	t.Parallel()

	// The call returns at the 30th read, one read each 100 ms. Two looks at the run, one each second, come before that.
	done := make(chan int, 1)
	reads := 0

	read := func() (int, bool, error) {
		if reads++; reads == 30 {
			done <- 7
		}

		return 0, false, nil
	}

	assert.Empty(t, failureOfWait(waiting[int]{what: "the return of the call", run: runThatEnded(t), ch: done, read: read}, eventTimeout))
}

func TestWaitOn_ARunThatEndedFailsAWaitWithNoCallAtOnce(t *testing.T) {
	t.Parallel()

	failure := failureOfWait(waiting[int]{what: "a fact that never comes", run: runThatEnded(t), read: neverFound}, eventTimeout)

	assert.Contains(t, failure, "the run "+testRun+" ended with status SUCCESS")
}

func TestWaitOn_ACallThatNeverReturnsAfterTheRunEndedFailsTheWaitAtTheGuard(t *testing.T) {
	t.Parallel()

	run := runThatEndedWith(t, "def main(item):\n    fail(\"broke\")\n")
	recorded, err := run.stepsDone()
	require.NoError(t, err)

	failure := failureOfWait(waiting[int]{what: "the return of the call", run: run, ch: make(chan int)}, stuckWindow)

	assert.Contains(t, failure, fmt.Sprintf("recorded no new step in the last 300ms; it has %d", recorded))
	assert.Contains(t, failure, "the run "+testRun+" ended with status ERROR and the error")
	assert.Contains(t, failure, "broke")
}

func TestWaitOn_ARunThatSleepsAfterTheFirstWindowEndsKeepsTheWaitOpenUntilTheRenewedBound(t *testing.T) {
	t.Parallel()

	// The run goes to sleep when the guard fires the first time. It wakes after the first bound of the wait and before the renewed one. The wait looks at the run once each second,
	// so two looks see it asleep past the bound unless the guard renewed the bound. The clock is the fake clock of the bubble, so the speed of the host changes nothing.
	const (
		window = 4 * time.Second
		sleep  = 2500 * time.Millisecond
	)

	synctest.Test(t, func(t *testing.T) {
		var (
			reads, looks int
			wake         time.Time
		)

		done := make(chan int, 1)

		steps := func() (int, error) {
			if reads++; reads == 2 {
				wake = time.Now().Add(sleep)
				time.AfterFunc(sleep, func() { done <- 7 })
			}

			return reads, nil
		}

		stall := func(bound time.Time) string {
			if !wake.IsZero() {
				looks++
			}

			if wake.After(bound) {
				return "the run sleeps until after the bound"
			}

			return ""
		}

		got := waitOnFor(t, waiting[int]{what: "the end of a run that sleeps after the first window", ch: done, steps: steps, stall: stall}, window)

		assert.Equal(t, 7, got)
		assert.Equal(t, 2, reads, "the guard fired once: the end of the run came inside the second window")
		assert.GreaterOrEqual(t, looks, 2, "two looks saw the run asleep, as many as confirm a stall")
	})
}

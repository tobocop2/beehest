package flow

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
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

func TestWaitOn_ARunThatSleepsAfterTheFirstWindowEndsKeepsTheWaitOpenUntilTheRenewedBound(t *testing.T) {
	t.Parallel()

	// The run holds an agent until the guard fires the first time, so its sleep starts after the first window. The sleep of 2.5 s ends after the first bound of the wait,
	// and the wait reads the run at 1 s intervals, so two reads see it parked unless the guard renewed the bound. The renewed bound ends after the sleep.
	const window = 4 * time.Second

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	release := sync.OnceFunc(func() { close(harness.agents.gate) })
	t.Cleanup(release)
	harness.flowIs(t, "def main(item):\n    agent(name = \"work\", prompt = \"prompts/work.md\", model = \"m\")\n    wait(name = \"ask\", question = \"What now?\", timeout = \"2500ms\")\n")
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	var reads atomic.Int32

	steps := func() (int, error) {
		count := int(reads.Add(1))
		if count >= 2 {
			release()
		}

		return count, nil
	}

	done := runInBackground(engine, testItem)
	got := waitOnFor(t, waiting[runOutcome]{what: "the end of a run that sleeps after the first window", run: runOfClient(t, client), ch: done, steps: steps}, window)

	require.NoError(t, got.err)
	assert.Equal(t, int32(2), reads.Load(), "the guard fired once: the end of the run came inside the second window")
}

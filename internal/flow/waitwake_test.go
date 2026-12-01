package flow

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// countedFact is a fact that a test sets, and the number of reads that a wait made of it.
type countedFact struct {
	set   atomic.Bool
	reads atomic.Int32
}

func (f *countedFact) waiting(wake *wakeups) waiting[struct{}] {
	return waiting[struct{}]{what: "a counted fact", wake: wake, read: func() (struct{}, bool, error) {
		f.reads.Add(1)

		return struct{}{}, f.set.Load(), nil
	}}
}

func TestWaitOn_AFakeFactWakesTheWaitOnTheBroadcastOfTheHarness(t *testing.T) {
	t.Parallel()

	var fact countedFact

	wake := newWakeups()

	// The fact comes before the first guard read at runCheckEvery, so only the broadcast can end the wait in time.
	time.AfterFunc(runCheckEvery/10, func() {
		fact.set.Store(true)
		wake.fire()
	})

	began := time.Now()
	waitOn(t, fact.waiting(wake))

	assert.Less(t, time.Since(began), runCheckEvery*9/10, "the wait ended on the broadcast, not on a guard read")
	assert.LessOrEqual(t, fact.reads.Load(), int32(2), "one read at the start and one after the firing")
}

func TestWaitOn_AFactThatTheFakeRecordedBeforeTheWaitIsFoundAtOnce(t *testing.T) {
	t.Parallel()

	var fact countedFact

	fact.set.Store(true)

	began := time.Now()
	waitOn(t, fact.waiting(newWakeups()))

	assert.Less(t, time.Since(began), runCheckEvery/2, "the first read of the wait found the fact")
	assert.Equal(t, int32(1), fact.reads.Load())
}

func TestWaitOn_AMissedWakeIsFoundByTheGuardRead(t *testing.T) {
	t.Parallel()

	var fact countedFact

	// The fact is set and nothing fires, so only the guard read can find it.
	time.AfterFunc(runCheckEvery/10, func() { fact.set.Store(true) })

	began := time.Now()
	waitOn(t, fact.waiting(newWakeups()))

	took := time.Since(began)
	assert.GreaterOrEqual(t, took, runCheckEvery/2, "no firing woke the wait before its guard read")
	assert.Less(t, took, runCheckEvery*3/2, "the guard read found the fact")
}

func TestWaitOn_ReadsOnlyOnTheGuardWhenNothingFires(t *testing.T) {
	t.Parallel()

	var fact countedFact

	time.AfterFunc(runCheckEvery*7/2, func() { fact.set.Store(true) })

	waitOn(t, fact.waiting(nil))

	// The base ticked every 5 ms and read about 70 times in this span. The start read and four guard reads are at most 5.
	assert.LessOrEqual(t, fact.reads.Load(), int32(5))
}

func TestWakeups_AFiringAfterTheTakeWakesTheWaiterThatTookIt(t *testing.T) {
	t.Parallel()

	wake := newWakeups()
	taken := wake.next()

	wake.fire()

	select {
	case <-taken:
	default:
		t.Fatal("a firing after next did not close the channel that next returned")
	}

	select {
	case <-wake.next():
		t.Fatal("a firing closed the channel of the next wait")
	default:
	}
}

func TestWakeups_ANilBroadcastNeverFiresAndNeverWakes(t *testing.T) {
	t.Parallel()

	var wake *wakeups

	wake.fire()

	assert.Nil(t, wake.next())
}

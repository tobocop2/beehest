package flow

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRig_TheTimerOfATrustTicksAtEachQuarterOfItsTimeUntilItStops(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		rig := &harness{ticks: make(chan time.Time)}
		start := time.Now()
		lapsed := make(chan time.Time, 1)
		stop := rig.after(ticksPerTrust*time.Minute, func() { lapsed <- time.Now() })

		for quarter := range ticksPerTrust - 1 {
			<-rig.ticks

			assert.Equal(t, start.Add(time.Duration(quarter+1)*time.Minute), time.Now())
		}

		assert.Equal(t, start.Add(ticksPerTrust*time.Minute), <-lapsed, "the timer of the engine still runs at its time")
		stop()
		synctest.Wait()

		assertNoTick(t, rig)
	})
}

func TestRig_AStoppedTimerOfATrustNeitherRunsNorTicks(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		rig := &harness{ticks: make(chan time.Time)}
		stop := rig.after(time.Hour, func() { t.Error("the stopped timer ran") })

		stop()
		stop()
		time.Sleep(2 * time.Hour)
		synctest.Wait()

		assertNoTick(t, rig)
	})
}

// assertNoTick fails when the rig holds a tick to send now.
func assertNoTick(t *testing.T, rig *harness) {
	t.Helper()

	select {
	case <-rig.ticks:
		t.Error("the stopped timer ticked")
	default:
	}
}

package host_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

const watchPoll = 2 * time.Millisecond

var errStop = errors.New("the stop failed")

// diskHost is a host whose jobs run until the test ends them or the host cancels them. Its free space is set by the test.
// A cancel takes a moment to free the disk, as a job that ends takes a moment to leave its files.
type diskHost struct {
	stubHost

	mu          sync.Mutex
	free        uint64
	readable    bool
	reads       int
	cancelErr   error
	cancelFails int // the number of cancels that return cancelErr before one succeeds
	// cancelAlways makes every cancel return cancelErr.
	cancelAlways bool
	freed        uint64
	jobs         map[model.JobID]chan model.JobState
	canceled     []model.JobID
	entered      chan model.JobID
	// after, when set, is the status that the host reports from then on.
	after *model.HostStatus
}

func newDiskHost(free uint64) *diskHost {
	return &diskHost{free: free, readable: true, freed: 60 * gb, jobs: map[model.JobID]chan model.JobState{}, entered: make(chan model.JobID, 16)}
}

func (d *diskHost) Status(context.Context) (model.HostStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.reads++

	if d.statusErr != nil {
		return model.HostStatus{}, d.statusErr
	}

	if d.after != nil {
		return *d.after, nil
	}

	return model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: d.free, Readable: d.readable}}, nil
}

func (d *diskHost) Submit(context.Context, model.JobSpec) (model.JobID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	id := model.JobID(strconv.Itoa(len(d.jobs) + 1))
	d.jobs[id] = make(chan model.JobState, 1)

	return id, nil
}

// addJob makes a job that the host runs and that no guard submitted, as a job that an earlier beehest started.
func (d *diskHost) addJob(ids ...model.JobID) {
	d.mu.Lock()
	defer d.mu.Unlock()

	for _, id := range ids {
		d.jobs[id] = make(chan model.JobState, 1)
	}
}

// Wait says the job is entered, and then waits for its end. The guard has put the job in its fleet before this call.
func (d *diskHost) Wait(_ context.Context, id model.JobID) (model.JobState, error) {
	d.mu.Lock()
	ended := d.jobs[id]
	d.mu.Unlock()

	d.entered <- id

	return <-ended, nil
}

func (d *diskHost) Cancel(_ context.Context, id model.JobID) error {
	d.mu.Lock()
	d.canceled = append(d.canceled, id)

	if d.cancelAlways || d.cancelFails > 0 {
		d.cancelFails = max(d.cancelFails-1, 0)
		d.mu.Unlock()

		return d.cancelErr
	}

	d.mu.Unlock()

	time.Sleep(30 * time.Millisecond)

	d.mu.Lock()
	defer d.mu.Unlock()

	d.free = d.freed
	d.jobs[id] <- model.JobCanceled

	return nil
}

func (d *diskHost) setFree(free uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.free = free
}

func (d *diskHost) finish(id model.JobID) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.jobs[id] <- model.JobSucceeded
}

func (d *diskHost) cancels() []model.JobID {
	d.mu.Lock()
	defer d.mu.Unlock()

	return append([]model.JobID(nil), d.canceled...)
}

func (d *diskHost) statusReads() int {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.reads
}

type waited struct {
	state model.JobState
	err   error
}

// startWait runs Wait of the guard for the job, and returns when the guard has put the job in its fleet and the host has begun to wait.
func startWait(t *testing.T, d *diskHost, guard host.Host, id model.JobID) <-chan waited {
	t.Helper()

	return startWaitAt(t, d, guard, id, 0)
}

// startWaitAt is startWait for a wait whose context carries the place, as the wait of the engine does. A place of zero carries none.
func startWaitAt(t *testing.T, d *diskHost, guard host.Host, id model.JobID, place uint) <-chan waited {
	t.Helper()

	out := make(chan waited, 1)

	go func() {
		state, err := guard.Wait(host.WithPlace(t.Context(), place), id)
		out <- waited{state, err}
	}()

	select {
	case got := <-d.entered:
		require.Equal(t, id, got)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the wait did not begin", "job %s", id)
	}

	return out
}

func newGuard(d *diskHost) host.Host {
	return host.WithDiskWait(d, 50, 0, watchPoll, host.NewFleet())
}

func TestDiskWatch_AHostUnderTheFloorStopsTheYoungestJobWithADiskReason(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	d.addJob("1", "2")

	guard := newGuard(d)
	older := startWait(t, d, guard, "1")
	younger := startWait(t, d, guard, "2")

	d.setFree(10 * gb)

	got := <-younger
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state, "the youngest job ends with the disk reason, not as canceled or failed")
	assert.Equal(t, []model.JobID{"2"}, d.cancels(), "only the youngest job stops: the stop frees the space, and the older job keeps running")

	d.finish("1")

	got = <-older
	require.NoError(t, got.err)
	assert.Equal(t, model.JobSucceeded, got.state)
}

func TestDiskWatch_AStopForTheDiskIsNotAFailedJob(t *testing.T) {
	t.Parallel()

	assert.True(t, model.JobDiskFull.Terminal())
	assert.NotEqual(t, model.JobFailed, model.JobDiskFull)
}

func TestDiskWatch_AHostWithEnoughSpaceStopsNoJob(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	d.addJob("1")

	ended := startWait(t, d, newGuard(d), "1")
	base := d.statusReads()

	require.Eventually(t, func() bool { return d.statusReads() >= base+3 }, 5*time.Second, time.Millisecond, "the guard reads the disk at each poll")
	d.finish("1")

	got := <-ended
	require.NoError(t, got.err)
	assert.Equal(t, model.JobSucceeded, got.state)
	assert.Empty(t, d.cancels())
}

func TestDiskWatch_AnUnreadableDiskStopsNoJob(t *testing.T) {
	t.Parallel()

	for name, unread := range map[string]func(*diskHost){
		"the host says the reading is not readable": func(d *diskHost) { d.readable = false },
		"the status read fails":                     func(d *diskHost) { d.statusErr = errDown },
	} {
		d := newDiskHost(0)
		d.addJob("1")
		unread(d)

		ended := startWait(t, d, newGuard(d), "1")
		base := d.statusReads()

		require.Eventually(t, func() bool { return d.statusReads() >= base+3 }, 5*time.Second, time.Millisecond, name)
		d.finish("1")

		got := <-ended
		require.NoError(t, got.err, name)
		assert.Equal(t, model.JobSucceeded, got.state, name)
		assert.Empty(t, d.cancels(), name)
	}
}

func TestDiskWatch_AStopThatKeepsFailingIsAnErrorAndTheJobKeepsItsState(t *testing.T) {
	t.Parallel()

	d := newDiskHost(10 * gb)
	d.addJob("1")
	d.cancelErr, d.cancelAlways = errStop, true

	ended := startWait(t, d, newGuard(d), "1")

	require.Eventually(t, func() bool { return len(d.cancels()) >= 2 }, 5*time.Second, time.Millisecond, "a failed stop is tried again at the next poll")
	d.finish("1")

	got := <-ended
	require.ErrorIs(t, got.err, errStop)
	assert.Contains(t, got.err.Error(), "may still run")
	assert.Equal(t, model.JobSucceeded, got.state, "a job that was not stopped keeps the state it ended in")
}

func TestDiskWatch_AStopThatFailsOnceIsTriedAgainAndTheJobEndsForTheDisk(t *testing.T) {
	t.Parallel()

	d := newDiskHost(10 * gb)
	d.addJob("1")
	d.cancelErr, d.cancelFails = errStop, 1

	got := <-startWait(t, d, newGuard(d), "1")

	require.NoError(t, got.err, "the second stop took, so the wait has no error")
	assert.Equal(t, model.JobDiskFull, got.state)
	assert.Equal(t, []model.JobID{"1", "1"}, d.cancels())
}

func TestDiskWatch_AGuardWithNoPollDoesNotReadTheDiskWhileAJobRuns(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	guard := host.WithDiskFloor(d, 50)

	id, err := guard.Submit(t.Context(), model.JobSpec{Name: "a"})
	require.NoError(t, err)

	d.setFree(10 * gb)

	base := d.statusReads()
	d.finish(id)

	state, err := guard.Wait(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)
	assert.Equal(t, base, d.statusReads())
	assert.Empty(t, d.cancels())
}

func TestDiskWatch_AJobThatABeehestBeforeStartedIsStoppedLikeAnyOtherJob(t *testing.T) {
	t.Parallel()

	d := newDiskHost(10 * gb)
	d.addJob("9") // the guard never submitted it: a restart waits for it again

	got := <-startWait(t, d, newGuard(d), "9")

	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state)
	assert.Equal(t, []model.JobID{"9"}, d.cancels())
}

func TestDiskWatch_AJobThatIsSubmittedAndNeverWaitedDoesNotBlockTheOthers(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	guard := newGuard(d)

	first, err := guard.Submit(t.Context(), model.JobSpec{Name: "a"})
	require.NoError(t, err)

	_, err = guard.Submit(t.Context(), model.JobSpec{Name: "b"}) // the second job: nobody waits for it
	require.NoError(t, err)

	ended := startWait(t, d, guard, first)

	d.setFree(10 * gb)

	got := <-ended
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state, "the job that is waited for is the youngest of the fleet")
	assert.Equal(t, []model.JobID{first}, d.cancels())
}

func TestDiskWatch_TwoWaitsThatEndInEitherOrderLeaveTheLastOneAsTheYoungest(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ first, last model.JobID }{
		"the older job ends first":   {first: "1", last: "2"},
		"the younger job ends first": {first: "2", last: "1"},
	} {
		d := newDiskHost(60 * gb)
		d.addJob("1", "2")

		guard := newGuard(d)
		results := map[model.JobID]<-chan waited{"1": startWait(t, d, guard, "1"), "2": startWait(t, d, guard, "2")}

		d.finish(tc.first)
		require.Equal(t, model.JobSucceeded, (<-results[tc.first]).state, name)
		d.setFree(10 * gb)

		got := <-results[tc.last]
		require.NoError(t, got.err, name)
		assert.Equal(t, model.JobDiskFull, got.state, name)
		assert.Equal(t, []model.JobID{tc.last}, d.cancels(), name)
	}
}

// endOf reads the end of a wait, and fails the test when the job does not end soon, as when the guard stops another job.
func endOf(t *testing.T, end <-chan waited) waited {
	t.Helper()

	select {
	case got := <-end:
		return got
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the job did not end", "the guard stopped another job")

		return waited{}
	}
}

// stoppedFirst waits for the first stop that the guard asks of the host, and requires that it names want. A wrong job fails the test here, with the two ids.
func stoppedFirst(t *testing.T, d *diskHost, want model.JobID, why string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for len(d.cancels()) == 0 {
		require.True(t, time.Now().Before(deadline), "the guard stopped no job")
		time.Sleep(time.Millisecond)
	}

	require.Equal(t, want, d.cancels()[0], why)
}

// submitPlaced submits one job through the guard and starts its wait with the place in the context of the wait.
func submitPlaced(t *testing.T, d *diskHost, guard host.Host, place uint) (model.JobID, <-chan waited) {
	t.Helper()

	id, err := guard.Submit(t.Context(), model.JobSpec{Name: "job", Command: "true"})
	require.NoError(t, err)

	return id, startWaitAt(t, d, guard, id, place)
}

func TestFleet_ShedsTheLowestPlaceFirstAndTheYoungestOnATie(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	guard := newGuard(d)

	oldLow, oldLowEnd := submitPlaced(t, d, guard, 5)
	_, urgentEnd := submitPlaced(t, d, guard, 1)

	d.setFree(10 * gb)

	stoppedFirst(t, d, oldLow, "the job with place 5 stops first although the job with place 1 started later")

	got := endOf(t, oldLowEnd)
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state, "the job with place 5 stops although the job with place 1 started later")
	assert.Equal(t, []model.JobID{oldLow}, d.cancels(), "only the job with the lowest place stops")

	d.finish("2")

	got = <-urgentEnd
	require.NoError(t, got.err)
	assert.Equal(t, model.JobSucceeded, got.state)
}

func TestFleet_ShedsTheYoungestWhenTheLowestPlaceIsShared(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	guard := newGuard(d)

	_, firstEnd := submitPlaced(t, d, guard, 5)
	second, secondEnd := submitPlaced(t, d, guard, 5)

	d.setFree(10 * gb)

	stoppedFirst(t, d, second, "two jobs with the same place: the one that started last stops first")

	got := endOf(t, secondEnd)
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state)
	assert.Equal(t, []model.JobID{second}, d.cancels(), "two jobs with the same place: the one that started last stops")

	d.finish("1")
	<-firstEnd
}

func TestFleet_ShedsTheYoungestWhenNoPlaceIsKnown(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	guard := newGuard(d)

	_, firstEnd := submitPlaced(t, d, guard, 0)
	second, secondEnd := submitPlaced(t, d, guard, 0)

	d.setFree(10 * gb)

	stoppedFirst(t, d, second, "jobs with no place stop the youngest first")

	got := endOf(t, secondEnd)
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state)
	assert.Equal(t, []model.JobID{second}, d.cancels(), "jobs with no place stop the youngest first")

	d.finish("1")
	<-firstEnd
}

func TestFleet_ShedsAJobWithNoPlaceBeforeAJobWithAPlace(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	guard := newGuard(d)

	unplaced, unplacedEnd := submitPlaced(t, d, guard, 0)
	_, placedEnd := submitPlaced(t, d, guard, 6)

	d.setFree(10 * gb)

	stoppedFirst(t, d, unplaced, "a job with no known place stops before a job with place 6")

	got := endOf(t, unplacedEnd)
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state)
	assert.Equal(t, []model.JobID{unplaced}, d.cancels(), "a job with no known place counts as the lowest place, even before place 6")

	d.finish("2")
	<-placedEnd
}

func TestFleet_AJobThatABeehestBeforeStartedKeepsThePlaceThatTheRestartGivesItsWait(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	d.addJob("1", "2") // the guard never submitted them: a restart waits for them again, with the place that the engine restores

	guard := newGuard(d)
	p0End := startWaitAt(t, d, guard, "1", 1)
	p3End := startWaitAt(t, d, guard, "2", 5)

	d.setFree(10 * gb)

	stoppedFirst(t, d, "2", "after a restart a job of place 5 stops before a job of place 1, so the restart does not make every job unplaced")

	got := endOf(t, p3End)
	require.NoError(t, got.err)
	assert.Equal(t, model.JobDiskFull, got.state)
	assert.Equal(t, []model.JobID{"2"}, d.cancels(), "only the job of place 5 stops")

	d.finish("1")
	<-p0End
}

func TestFleet_TheEntryOfAPlaceLeavesWhenTheWaitReturns(t *testing.T) {
	t.Parallel()

	d := newDiskHost(60 * gb)
	d.addJob("1", "2")

	guard := newGuard(d)

	first := startWaitAt(t, d, guard, "1", 1)
	d.finish("1")
	require.Equal(t, model.JobSucceeded, endOf(t, first).state)

	// The same id waits again with no place, as a job that a restart finds again. A kept entry of place 1 would put it after the job of place 6.
	again := startWaitAt(t, d, guard, "1", 0)
	other := startWaitAt(t, d, guard, "2", 6)

	d.setFree(10 * gb)

	stoppedFirst(t, d, "1", "the job with no place stops first: the place of its first wait is gone")

	require.Equal(t, model.JobDiskFull, endOf(t, again).state)

	d.finish("2")
	<-other
}

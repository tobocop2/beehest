package host

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// Fleet is the jobs of one build host that a wait of its disk guard follows now, in the order their waits began. Every guard of one host shares one Fleet.
type Fleet struct {
	mu      sync.Mutex
	count   uint64
	running map[model.JobID]uint64
	places  map[model.JobID]uint
	stopped map[model.JobID]bool
}

// NewFleet returns a Fleet with no job.
func NewFleet() *Fleet {
	return &Fleet{running: map[model.JobID]uint64{}, places: map[model.JobID]uint{}, stopped: map[model.JobID]bool{}}
}

// add joins a job to the fleet with its place in the queue, which the stop order reads. A place of zero means the place is not known, and records nothing.
func (f *Fleet) add(id model.JobID, place uint) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.count++
	f.running[id] = f.count

	if place != 0 {
		f.places[id] = place
	}
}

func (f *Fleet) remove(id model.JobID) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.running, id)
	delete(f.places, id)
	delete(f.stopped, id)
}

// lowest is the job that the guard stops first among the running jobs, and false when none runs. It is the job with the highest place number,
// and the youngest of them on a tie. A job with no known place counts as the highest number.
func (f *Fleet) lowest() (model.JobID, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var (
		best  model.JobID
		rank  uint
		order uint64
	)

	for id, n := range f.running {
		if r := f.rank(id); r > rank || (r == rank && n > order) {
			best, rank, order = id, r, n
		}
	}

	return best, order > 0
}

// rank is the place number of a running job, and the highest number for a job with no known place. The caller holds the lock.
func (f *Fleet) rank(id model.JobID) uint {
	if place := f.places[id]; place != 0 {
		return place
	}

	return math.MaxUint
}

func (f *Fleet) markStopped(id model.JobID) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.stopped[id] = true
}

func (f *Fleet) wasStopped(id model.JobID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.stopped[id]
}

// Wait is the Wait of the host. At each poll the wait of the job that the fleet stops first reads the free space with DiskFloor.
// When the host is under its floor, that wait stops its job, and the state of the job is JobDiskFull: a problem of the host, not a result of the job.
// A job joins the fleet when its wait starts, with the place that the context of the wait carries, and leaves it when the wait returns, with its place.
// A job that failed while the temporary folder, on a file system of its own, is under the floor is JobDiskFull too.
// A job that is submitted and never waited is not in the fleet and keeps no entry. A job that a restarted beehest waits for again joins with the place
// that the engine restores, so the restart does not make every job unplaced. A disk that cannot be read stops no job. A guard with no poll does not watch the disk.
func (f floored) Wait(ctx context.Context, id model.JobID) (model.JobState, error) {
	if f.poll <= 0 {
		return f.Host.Wait(ctx, id)
	}

	f.fleet.add(id, Place(ctx))
	defer f.fleet.remove(id)

	tick, end := context.WithCancel(ctx)
	defer end()

	stop := make(chan error, 1)

	go func() { stop <- f.watch(tick, ctx, id) }()

	state, err := f.Host.Wait(ctx, id)

	end()

	return f.ended(ctx, id, state, err, <-stop)
}

// ended gives the end of a wait: that of afterStop, and then that of the temporary folder.
func (f floored) ended(ctx context.Context, id model.JobID, state model.JobState, err, stopErr error) (model.JobState, error) {
	state, err = f.afterStop(id, state, err, stopErr)

	return f.afterTemp(ctx, state), err
}

// afterTemp makes a failed job one that the disk stopped when the temporary folder of the host, on a file system of its own, is under the floor.
func (f floored) afterTemp(ctx context.Context, state model.JobState) model.JobState {
	if state != model.JobFailed {
		return state
	}

	status, err := f.Status(ctx)
	if err != nil || tempBelowFloor(status.Disk, f.floorGB) == nil {
		return state
	}

	return model.JobDiskFull
}

// afterStop gives the end of a wait that the disk watch may have stopped. A job that the watch canceled ends as JobDiskFull.
// A stop that failed joins the error, because the job may still run.
func (f floored) afterStop(id model.JobID, state model.JobState, err, stopErr error) (model.JobState, error) {
	if stopErr != nil {
		err = errors.Join(err, fmt.Errorf("job %s: the host is under its disk floor and the stop of the job failed, so it may still run: %w", id, stopErr))
	}

	if state == model.JobCanceled && f.fleet.wasStopped(id) {
		state = model.JobDiskFull
	}

	return state, err
}

// watch reads the disk at each poll for the job id while it is the job that the fleet stops first, until tick ends. It stops the job when the host is under its floor.
// The stop runs on ctx, not on tick, so the end of the wait does not cut the stop. A stop that fails is tried again at the next poll,
// because a job that stays first to stop and runs on would keep every other job from being read. The result is the error of the last try.
func (f floored) watch(tick, ctx context.Context, id model.JobID) error {
	var stopErr error

	for {
		select {
		case <-tick.Done():
			return stopErr
		case <-time.After(f.poll):
		}

		stopped, err := f.stopIfLow(tick, ctx, id)
		if stopped {
			return nil
		}

		if err != nil {
			stopErr = err
		}
	}
}

// stopIfLow stops the job when the fleet stops it first and the host is under its floor. It says whether the stop took, and gives the error of a stop that failed.
func (f floored) stopIfLow(tick, ctx context.Context, id model.JobID) (bool, error) {
	if lowest, ok := f.fleet.lowest(); !ok || lowest != id {
		return false, nil
	}

	if !errors.Is(DiskFloor(tick, f.Host, f.floorGB), ErrDiskLow) {
		return false, nil
	}

	if err := f.Cancel(ctx, id); err != nil {
		return false, err
	}

	f.fleet.markStopped(id)

	return true, nil
}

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

// place records the place in the queue of a submitted job, which the stop order of the fleet reads. A place of zero records nothing.
func (f *Fleet) place(id model.JobID, place uint) {
	if place == 0 {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.places[id] = place
}

func (f *Fleet) add(id model.JobID) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.count++
	f.running[id] = f.count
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
// A job joins the fleet when its wait starts and leaves it when the wait returns, so a job that is submitted and never waited, or a job that
// a restarted beehest waits for again, counts like any other. A disk that cannot be read stops no job. A guard with no poll does not watch the disk.
func (f floored) Wait(ctx context.Context, id model.JobID) (model.JobState, error) {
	if f.poll <= 0 {
		return f.Host.Wait(ctx, id)
	}

	f.fleet.add(id)
	defer f.fleet.remove(id)

	tick, end := context.WithCancel(ctx)
	defer end()

	stop := make(chan error, 1)

	go func() { stop <- f.watch(tick, ctx, id) }()

	state, err := f.Host.Wait(ctx, id)

	end()

	return f.afterStop(id, state, err, <-stop)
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

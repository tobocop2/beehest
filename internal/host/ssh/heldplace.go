package ssh

import (
	"cmp"
	"context"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// markerWords is the fewest words of the marker of a waiting job: the job key, then what the job waits for.
const markerWords = 2

// waitSeen is what the engine last read about the wait of one job.
type waitSeen struct {
	// looked is when the load of the host was last read for the job.
	looked time.Time
	text   string
}

// noteWait logs what a waiting job waits for, when the wait starts and when the holder of its place changes.
// A read of the load is a heavy call, so it runs at the first poll of the wait and then once in each stop limit.
// It keeps the last text of a job that ends, for the error of a job that reached its run limit while it waited.
func (s scheduler) noteWait(ctx context.Context, unit string, r reading, state model.JobState) {
	switch {
	case state.Terminal():
		return
	case !r.waiting && r.running():
		s.h.forgetWait(unit)

		return
	case len(r.waitsFor) < markerWords || !s.h.lookDue(unit):
		return
	}

	key, waitsFor := r.waitsFor[0], r.waitsFor[1:]

	if text := s.waitText(ctx, unit, waitsFor); s.h.newText(unit, text) {
		s.h.log.InfoContext(ctx, "a job waits on the build host", "job", unit, "key", key, "wait", text)
	}
}

// waitText reads who has the place that the job waits for and says it. It is empty for a read that fails:
// the job goes on waiting, and the poll itself reports a host that does not answer.
func (s scheduler) waitText(ctx context.Context, unit string, waitsFor []string) string {
	var load model.HostLoad

	if waitsFor[0] != host.WaitsForDrain {
		var err error
		if load, err = s.h.ReadLoad(ctx); err != nil {
			return ""
		}
	}

	return host.WaitText(unit, waitsFor, load)
}

// lookDue says whether the holders are read for the waiting job now, and records the read.
func (h *Host) lookDue(unit string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.clock.Now()
	seen, known := h.waits[unit]

	if known && now.Sub(seen.looked) < cmp.Or(h.config.StopLimit, config.DefaultStopLimit) {
		return false
	}

	if h.waits == nil {
		h.waits = map[string]waitSeen{}
	}

	seen.looked = now
	h.waits[unit] = seen

	return true
}

// newText records the text of a waiting job and says whether it differs from the one before.
func (h *Host) newText(unit, text string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	seen := h.waits[unit]
	if text == "" || text == seen.text {
		return false
	}

	seen.text = text
	h.waits[unit] = seen

	return true
}

// forgetWait drops what the engine read about a job that no longer waits, and returns its last text.
func (h *Host) forgetWait(unit string) string {
	h.mu.Lock()
	defer h.mu.Unlock()

	text := h.waits[unit].text
	delete(h.waits, unit)

	return text
}

// endedWaiting is the error of a job that reached `host.max_run` while it waited, with what it waited for. It is nil for every other end.
func (h *Host) endedWaiting(unit string, state model.JobState) error {
	if text := h.forgetWait(unit); text != "" && state == model.JobTimedOut {
		return &model.WaitedError{Wait: text}
	}

	return nil
}

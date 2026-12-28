package host

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// Asked is one host that ReadCandidates reads, with the limits of that host. A nil Host is never ready, and Err is why beehest could not build it.
type Asked struct {
	Name   string
	Host   Host
	Limits Admission
	Err    error
}

// Candidate is what one read of a host says about a new gate on it.
type Candidate struct {
	Name string
	// Ready is true for a host that is up, is not draining and has its disk floor.
	Ready bool
	// Low is true for a host that is up and not draining, and whose free space is under its disk floor.
	Low bool
	// Closed says why a host that answered is not ready. It is empty for a ready host and for a host that did not answer.
	Closed string
	// Reserved is true while one job has the whole host or waits for it.
	Reserved bool
	// Over is true for a host over its own target_load or max_memory_pressure. A limit that is not set is never passed.
	Over bool
	// Load is the load average of one minute for each core. It counts only when LoadKnown is true.
	Load      float64
	LoadKnown bool
	// Gates is the number of gate slots that the jobs of every engine hold on the host.
	Gates int
	// Err is why the read failed. On a ready host only its load could not be read.
	Err error
}

// ReadCandidates reads every host at once and once. It returns one candidate for each host, in the order of asked.
// The timeout holds for a host that reads its load, so such hosts that do not answer end together. Any other provider can need longer for its state, so its read has no limit here.
func ReadCandidates(ctx context.Context, asked []Asked, timeout time.Duration) []Candidate {
	read := make([]Candidate, len(asked))

	var group sync.WaitGroup

	for i, one := range asked {
		group.Go(func() { read[i] = readCandidate(ctx, one, timeout) })
	}

	group.Wait()

	return read
}

// readCandidate reads one host, under the timeout when it reads its load.
func readCandidate(ctx context.Context, asked Asked, timeout time.Duration) Candidate {
	candidate := Candidate{Name: asked.Name, Err: asked.Err}
	if asked.Host == nil {
		return candidate
	}

	h, floorGB := unguarded(asked.Host)

	status, load, err := stateAndLoad(ctx, h, timeout)
	if err != nil {
		candidate.Err = fmt.Errorf("read the host: %w", err)
	}

	return candidate.placed(status, floorGB).rated(load, asked.Limits)
}

// placed is the candidate with what its state and its disk say about a new gate.
func (c Candidate) placed(status model.HostStatus, floorGB int) Candidate {
	space := spaceOf(status.Disk, floorGB)

	switch {
	case status.State == model.HostUp && space == nil:
		c.Ready = true
	case status.State == model.HostUp:
		c.Low, c.Closed = errors.Is(space, ErrDiskLow), space.Error()
	case status.State != "":
		c.Closed = "the host is " + string(status.State)
	}

	return c
}

// spaceOf is belowFloor for a host that has a floor. A floor of zero is none.
func spaceOf(disk model.DiskReading, floorGB int) error {
	if floorGB == 0 {
		return nil
	}

	return belowFloor(disk, floorGB)
}

// rated is the candidate with the figures of the load reading.
func (c Candidate) rated(load model.HostLoad, limits Admission) Candidate {
	c.Reserved, c.Over = load.Whole.Held || load.Whole.Waiting, limits.passedBy(load)

	if load.Cores > 0 {
		c.Load, c.LoadKnown = perCore(load), true
	}

	for _, held := range load.Held {
		if held.Class == model.GateClass {
			c.Gates++
		}
	}

	return c
}

// stateAndLoad reads the state of the host, and its load when the provider reads one. When only the load cannot be read, it gives the state with the error of the load.
func stateAndLoad(ctx context.Context, h Host, timeout time.Duration) (model.HostStatus, model.HostLoad, error) {
	var loadErr error

	// Only a provider that reads its load implements Reader.
	if reader, ok := h.(Reader); ok {
		readCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		status, load, err := reader.ReadHost(readCtx)
		if err == nil {
			return status, load, nil
		}

		ctx, loadErr = readCtx, err
	}

	status, err := h.Status(ctx)
	if err != nil {
		return model.HostStatus{}, model.HostLoad{}, err
	}

	return status, model.HostLoad{}, loadErr
}

// unguarded is the host inside the wrapper of the disk floor, and its floor. A host with no wrapper has the floor zero.
func unguarded(h Host) (Host, int) { //nolint:ireturn // the wrapper holds a Host of any provider
	if guard, ok := h.(interface{ guarded() (Host, int) }); ok {
		return guard.guarded()
	}

	return h, 0
}

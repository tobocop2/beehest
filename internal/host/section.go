package host

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// ReadTimeout is the time that beehest status gives to the read of one build host.
const ReadTimeout = 10 * time.Second

// VerdictNotApplicable is the verdict of a host whose provider has no reading. Its provider owns admission and the slots.
const VerdictNotApplicable VerdictWord = "n/a"

// StateUnreadable is the state of a host that did not answer, or whose answer beehest does not read.
const StateUnreadable = "unreadable"

// Reader is a build host that reports its state and its load.
type Reader interface {
	Status(ctx context.Context) (model.HostStatus, error)
	ReadLoad(ctx context.Context) (model.HostLoad, error)
}

// Declared is one build host that the projects declare, with the figures that rate a reading of it.
// A nil Reader is a host of a provider that has no reading.
type Declared struct {
	Name     string
	Provider model.HostProvider
	Reader   Reader
	// Caps is the slot count of each class on the host.
	Caps   map[string]int
	Limits Admission
}

// LoadAverages are the load averages of one, five and fifteen minutes.
type LoadAverages struct {
	One     float64 `json:"one"`
	Five    float64 `json:"five"`
	Fifteen float64 `json:"fifteen"`
}

// SlotUse is the use of one slot class. Jobs names the unit of each holder that has one, so it can be shorter than Taken.
type SlotUse struct {
	Class string   `json:"class"`
	Cap   int      `json:"cap"`
	Taken int      `json:"taken"`
	Jobs  []string `json:"jobs"`
}

// Figures is what one answered read of a host shows. MemoryPressure is nil when the host has no pressure file.
type Figures struct {
	Load           LoadAverages `json:"load"`
	Cores          int          `json:"cores"`
	MemoryPressure *float64     `json:"memory_pressure,omitempty"`
	DiskFreeBytes  uint64       `json:"disk_free_bytes"`
	Waiting        int          `json:"waiting"`
	Slots          []SlotUse    `json:"slots"`
}

// Reading is the one value that the text and the JSON of beehest status print for a build host.
// State is empty for a host with no reading, and Figures is nil for a host that did not answer or is absent.
type Reading struct {
	Name     string             `json:"name"`
	Provider model.HostProvider `json:"provider"`
	State    string             `json:"state,omitempty"`
	Verdict  VerdictWord        `json:"verdict"`
	ReadAt   time.Time          `json:"read_at"`
	// Error is why the host is unreadable. It is empty for a host that answered.
	Error string `json:"error,omitempty"`
	*Figures
}

// ReadHosts reads every host at once, so N hosts that do not answer end together after one timeout. It returns one reading for each host, in the order of hosts.
func ReadHosts(ctx context.Context, hosts []Declared, clock func() time.Time, timeout time.Duration) []Reading {
	readings := make([]Reading, len(hosts))

	var group sync.WaitGroup

	for i, declared := range hosts {
		group.Go(func() { readings[i] = readHost(ctx, declared, clock(), timeout) })
	}

	group.Wait()

	return readings
}

// readHost reads one host under the timeout. A call that fails, a timeout and an answer that does not parse give the verdict unreadable.
func readHost(ctx context.Context, declared Declared, at time.Time, timeout time.Duration) Reading {
	reading := Reading{Name: declared.Name, Provider: declared.Provider, ReadAt: at}

	if declared.Reader == nil {
		reading.Verdict = VerdictNotApplicable

		return reading
	}

	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return reading.answered(readCtx, declared, timeout)
}

// answered asks the host for its state, and for its load when the host is there.
func (r Reading) answered(readCtx context.Context, declared Declared, timeout time.Duration) Reading {
	status, err := declared.Reader.Status(readCtx)
	if err != nil {
		return r.failed(readCtx, err, timeout)
	}

	r.State = string(status.State)

	if status.State == model.HostAbsent {
		r.Verdict = Verdict(VerdictInput{State: status.State})

		return r
	}

	return r.loaded(readCtx, declared, status.State, timeout)
}

// loaded adds the load of a host that is there. A read of the load that fails gives the verdict unreadable.
func (r Reading) loaded(readCtx context.Context, declared Declared, state model.HostState, timeout time.Duration) Reading {
	load, err := declared.Reader.ReadLoad(readCtx)
	if err != nil {
		return r.failed(readCtx, err, timeout)
	}

	r.Figures = figuresOf(load, declared.Caps)
	r.Verdict = Verdict(VerdictInput{State: state, Load: load, Caps: declared.Caps, Limits: declared.Limits})

	return r
}

// failed marks the reading unreadable. A read that ran out of time says how long it waited, and any other failure says that the read failed.
func (r Reading) failed(readCtx context.Context, err error, timeout time.Duration) Reading {
	r.State = StateUnreadable
	r.Verdict = Verdict(VerdictInput{Unreadable: true})

	if errors.Is(readCtx.Err(), context.DeadlineExceeded) {
		r.Error = fmt.Sprintf("no answer in %s", timeout)
	} else {
		r.Error = fmt.Sprintf("the read failed: %s", err)
	}

	return r
}

// figuresOf turns one load reading into the figures of the status. A held slot of a class that has no cap is not shown.
func figuresOf(load model.HostLoad, caps map[string]int) *Figures {
	figures := &Figures{
		Load:          LoadAverages{One: load.One, Five: load.Five, Fifteen: load.Fifteen},
		Cores:         load.Cores,
		DiskFreeBytes: load.Disk.FreeBytes,
		Waiting:       load.Waiting,
		Slots:         slotUses(caps, load.Held),
	}

	if load.PressureKnown {
		figures.MemoryPressure = &load.Pressure
	}

	return figures
}

// slotUses counts the held slots of each class that has a cap, in the order of the class names.
func slotUses(caps map[string]int, held []model.SlotHolder) []SlotUse {
	uses := make([]SlotUse, 0, len(caps))

	for _, class := range slices.Sorted(maps.Keys(caps)) {
		uses = append(uses, useOf(class, caps[class], held))
	}

	return uses
}

// useOf counts the holders of one class, and names the unit of each holder that has one.
func useOf(class string, limit int, held []model.SlotHolder) SlotUse {
	use := SlotUse{Class: class, Cap: limit, Jobs: []string{}}

	for _, holder := range held {
		if holder.Class != class {
			continue
		}

		use.Taken++

		if holder.Unit != "" {
			use.Jobs = append(use.Jobs, holder.Unit)
		}
	}

	return use
}

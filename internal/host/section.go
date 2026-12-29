package host

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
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
	// ReadHost reads the state, the disk and the load of the host in one call, so a host costs one call for each status.
	ReadHost(ctx context.Context) (model.HostStatus, model.HostLoad, error)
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
	// FloorGB is the disk floor of the host. Cleanup is true when the project sets a cleanup command.
	FloorGB int
	Cleanup bool
	// BuildErr is why beehest could not build the host. The host is unreadable, and the status call still ends.
	BuildErr error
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
	// Drain is the note of the drain, or nil for a host that is not draining.
	Drain *Drain `json:"drain,omitempty"`
	// WholeHost is the job that has the whole host or waits for it, or nil when there is none.
	WholeHost *WholeHost `json:"whole_host,omitempty"`
	// DiskLow is nil for a host that has its disk floor.
	DiskLow *DiskLow `json:"disk_low,omitempty"`
	// Waits holds each job that waits on the host.
	Waits []JobWait `json:"waits,omitempty"`
}

// Drain says who keeps new jobs off the host, since when and why. A field that the marker does not name is missing.
type Drain struct {
	By     string     `json:"by,omitempty"`
	Since  *time.Time `json:"since,omitempty"`
	Reason string     `json:"reason,omitempty"`
	// Text is the note as the text of the status prints it.
	Text string `json:"-"`
}

// WholeHost is a job that takes the whole host. Waiting is true while other jobs still run there. Job is empty when the host names no unit.
type WholeHost struct {
	Job     string `json:"job,omitempty"`
	Waiting bool   `json:"waiting"`
}

// JobWait is one job that waits on a build host: the run that submitted it, when its call has one, and what it waits for.
type JobWait struct {
	Job  string `json:"job"`
	Run  string `json:"run,omitempty"`
	Text string `json:"text"`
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

	if declared.BuildErr != nil {
		return reading.unbuilt(declared.BuildErr)
	}

	if declared.Reader == nil {
		reading.Verdict = VerdictNotApplicable

		return reading
	}

	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return reading.answered(readCtx, declared, timeout)
}

// answered reads the state and the load of the host in one call. An absent host has no figures, and its verdict is unreadable.
func (r Reading) answered(readCtx context.Context, declared Declared, timeout time.Duration) Reading {
	status, load, err := declared.Reader.ReadHost(readCtx)
	if err != nil {
		return r.failed(readCtx, err, timeout)
	}

	r.State = string(status.State)

	if status.State == model.HostAbsent {
		r.Verdict = Verdict(VerdictInput{State: status.State})

		return r
	}

	in := VerdictInput{State: status.State, Load: load, Caps: declared.Caps, Limits: declared.Limits, FloorGB: declared.FloorGB}
	r.Figures, r.Verdict = figuresOf(load, declared.Caps), Verdict(in)
	r.DiskLow = diskLowOf(in, declared)

	return r
}

// unbuilt marks the reading of a host that beehest could not build as unreadable, with the reason.
func (r Reading) unbuilt(err error) Reading {
	r.State = StateUnreadable
	r.Verdict = Verdict(VerdictInput{Unreadable: true})
	r.Error = fmt.Sprintf("the host cannot be built: %s", err)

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
		WholeHost:     wholeOf(load.Whole),
		Waits:         waitsOf(load),
	}

	if load.PressureKnown {
		figures.MemoryPressure = &load.Pressure
	}

	if load.Draining {
		figures.Drain = drainOf(load.Drain)
	}

	return figures
}

// wholeOf is the job that has the whole host or waits for it, and nil when there is none.
func wholeOf(use model.WholeHostUse) *WholeHost {
	if !use.Held && !use.Waiting {
		return nil
	}

	return &WholeHost{Job: use.Unit, Waiting: use.Waiting}
}

// waitsOf says for each waiting job what it waits for. A job with words that beehest does not read is left out.
func waitsOf(load model.HostLoad) []JobWait {
	var waits []JobWait

	for _, wait := range load.Waits {
		unit := strings.TrimSuffix(wait.Unit, ".service")

		text := WaitText(unit, wait.For, load)
		if text == "" {
			continue
		}

		run, _, _ := strings.Cut(wait.Key, ":")
		if wait.Key == noKey {
			run = ""
		}

		waits = append(waits, JobWait{Job: unit, Run: run, Text: text})
	}

	return waits
}

// drainOf is the note of a drain as the status shows it.
func drainOf(note model.DrainNote) *Drain {
	drain := &Drain{By: note.By, Reason: note.Reason, Text: note.String()}
	if !note.Since.IsZero() {
		drain.Since = &note.Since
	}

	return drain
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

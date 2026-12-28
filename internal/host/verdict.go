package host

import (
	"errors"

	"github.com/tobocop2/beehest/internal/model"
)

// VerdictWord is the word that beehest status prints for a build host.
type VerdictWord string

// The verdicts of a build host. Verdict returns the first one that matches, in this order.
const (
	VerdictUnreadable VerdictWord = "unreadable"
	VerdictDraining   VerdictWord = "draining"
	VerdictReserved   VerdictWord = "reserved"
	VerdictDiskLow    VerdictWord = "disk_low"
	VerdictOverloaded VerdictWord = "overloaded"
	VerdictUnderused  VerdictWord = "underused"
	VerdictBusy       VerdictWord = "busy"
	VerdictIdle       VerdictWord = "idle"
)

const (
	// defaultTargetLoad is the load per core over which a host is overloaded when host.target_load is not set.
	defaultTargetLoad = 1.0
	// underusedLoad is the highest load per core at which waiting jobs show that the slot caps, not the machine, hold the jobs back.
	underusedLoad = 0.5
)

// VerdictInput is what HostVerdict reads: one reading of the host, its state, the slot caps of the config and the admission keys.
// Only MaxPressure and TargetLoad of Limits count, and a zero value is a key that is not set.
type VerdictInput struct {
	// Unreadable is true when the read did not answer in time or its output did not parse. The other fields are then not used.
	Unreadable bool
	State      model.HostState
	Load       model.HostLoad
	// Caps is the slot count of each class, as the config sets it. A held slot of a class that is not in Caps does not count as taken.
	Caps   map[string]int
	Limits Admission
	// FloorGB is the disk floor of the host. Zero is none.
	FloorGB int
}

// Verdict returns the verdict word of a host. An absent host is unreadable, whatever reading comes with it. It compares the load and the pressure as the admission of a job does: a figure at its limit is not over it.
func Verdict(in VerdictInput) VerdictWord {
	switch {
	case in.noReading(), in.State == model.HostAbsent:
		return VerdictUnreadable
	case in.State == model.HostDraining:
		return VerdictDraining
	case in.reserved():
		return VerdictReserved
	case in.diskLow():
		return VerdictDiskLow
	case in.overloaded():
		return VerdictOverloaded
	default:
		return in.work()
	}
}

// work is the verdict word of a host that takes jobs, from the jobs that run and wait there.
func (in VerdictInput) work() VerdictWord {
	switch {
	case in.Load.Waiting > 0 && perCore(in.Load) <= underusedLoad:
		return VerdictUnderused
	case in.Load.Waiting > 0 || in.taken() > 0:
		return VerdictBusy
	default:
		return VerdictIdle
	}
}

// reserved reports whether a job has the whole host. The cleanup of a host under its floor also has it, and then the floor is the reason.
func (in VerdictInput) reserved() bool {
	return in.Load.Whole.Held && (in.Load.Cleanup.State != model.CleanupRunning || !in.diskLow())
}

// diskLow reports whether the free space is under the floor of the host.
func (in VerdictInput) diskLow() bool {
	return errors.Is(spaceOf(in.Load.Disk, in.FloorGB), ErrDiskLow)
}

// noReading reports whether the read failed or its figures name no core, so no figure can rate the host.
func (in VerdictInput) noReading() bool {
	return in.Unreadable || in.Load.Cores < 1
}

// perCore is the load average of one minute for each core, the figure that the admission of a job compares. The load names at least one core.
func perCore(load model.HostLoad) float64 {
	return load.One / float64(load.Cores)
}

// overloaded reports whether the host is over its limits. A target_load that is not set counts as the default.
func (in VerdictInput) overloaded() bool {
	limits := in.Limits
	if limits.TargetLoad <= 0 {
		limits.TargetLoad = defaultTargetLoad
	}

	return limits.passedBy(in.Load)
}

// passedBy reports whether the load per core or the memory pressure is over its limit. A limit that is not set, and a figure that the host does not give, are never over.
func (a Admission) passedBy(load model.HostLoad) bool {
	if a.TargetLoad > 0 && load.Cores > 0 && perCore(load) > a.TargetLoad {
		return true
	}

	return a.MaxPressure > 0 && load.PressureKnown && load.Pressure > float64(a.MaxPressure)
}

// taken is the count of held slots of a class that has a cap.
func (in VerdictInput) taken() int {
	n := 0

	for _, held := range in.Load.Held {
		if in.Caps[held.Class] > 0 {
			n++
		}
	}

	return n
}

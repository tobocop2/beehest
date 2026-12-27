package host

import "github.com/tobocop2/beehest/internal/model"

// VerdictWord is the word that beehest status prints for a build host.
type VerdictWord string

// The verdicts of a build host. Verdict returns the first one that matches, in this order.
const (
	VerdictUnreadable VerdictWord = "unreadable"
	VerdictDraining   VerdictWord = "draining"
	VerdictReserved   VerdictWord = "reserved"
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
}

// Verdict returns the verdict word of a host. An absent host is unreadable, whatever reading comes with it. It compares the load and the pressure as the admission of a job does: a figure at its limit is not over it.
func Verdict(in VerdictInput) VerdictWord {
	switch {
	case in.noReading():
		return VerdictUnreadable
	case in.State == model.HostAbsent:
		return VerdictUnreadable
	case in.State == model.HostDraining:
		return VerdictDraining
	case in.Load.Whole.Held:
		return VerdictReserved
	case in.overloaded():
		return VerdictOverloaded
	case in.Load.Waiting > 0 && in.perCore() <= underusedLoad:
		return VerdictUnderused
	case in.Load.Waiting > 0 || in.taken() > 0:
		return VerdictBusy
	default:
		return VerdictIdle
	}
}

// noReading reports whether the read failed or its figures name no core, so no figure can rate the host.
func (in VerdictInput) noReading() bool {
	return in.Unreadable || in.Load.Cores < 1
}

// perCore is the load average of one minute for each core, the figure that the admission of a job compares.
func (in VerdictInput) perCore() float64 {
	return in.Load.One / float64(in.Load.Cores)
}

// overloaded reports whether the load per core or the memory pressure is over its limit.
func (in VerdictInput) overloaded() bool {
	target := in.Limits.TargetLoad
	if target <= 0 {
		target = defaultTargetLoad
	}

	if in.perCore() > target {
		return true
	}

	return in.Limits.MaxPressure > 0 && in.Load.PressureKnown && in.Load.Pressure > float64(in.Limits.MaxPressure)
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

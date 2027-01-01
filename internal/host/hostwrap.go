package host

import (
	"cmp"
	"fmt"
	"path"

	"github.com/tobocop2/beehest/internal/model"
)

// The names of the files in the state folder of beehest on a host. The two locks start with a dot, which no slot class does, so no class folder has their name.
const (
	// DrainMarker is the file that a person makes to keep new jobs off the host.
	DrainMarker = "drain"
	// SlotsFolder holds the lock files of the slots and the two locks of the whole host.
	SlotsFolder = "slots"
	// TurnLock is held by the job that waits for the whole host or has it.
	TurnLock = ".turn.lock"
	// WholeLock is shared by every other job while it runs, and held alone by the job that has the whole host.
	WholeLock = ".host.lock"
	// WaitingSuffix ends the name of the file of a job that waits.
	WaitingSuffix = ".waiting"
	// noKey is the first word of the file of a job that waits and has no job key.
	noKey = "-"
)

// The file of a job that waits holds the key of the call that submitted the job, then what the job waits for.
// After WaitsForSlot come the class and the count of the slot.
const (
	WaitsForDrain = "drain"
	WaitsForWhole = "whole"
	WaitsForJobs  = "jobs"
	WaitsForSlot  = "slot"
)

// hostHead starts the job script: the slot folder, the state folder, the marker, the stop trap and bh_lock, which returns 1 for a held lock and ends the job on any other failure of flock.
const hostHead = `mkdir -p %[1]s || exit 1; bh_h=%[2]s; bh_m=%[3]s; bh_w=; bh_turn=0
trap 'rm -f "$bh_m"; exit 143' HUP INT TERM
bh_lock() {
flock -n "$@"; bh_rc=$?
case $bh_rc in 0 | 1) return "$bh_rc" ;; 126 | 127) echo "cannot run flock, which each job on this host needs. Install util-linux (flock) on the host" >&2 ;; *) echo "cannot take a lock of this host: flock ended with exit $bh_rc" >&2 ;; esac
rm -f "$bh_m"; exit "$bh_rc"
}
`

// drained leaves bh_enter while the drain marker is there.
const drained = `bh_on=` + WaitsForDrain + `; bh_why='the end of the drain of this host'; { test -e "$bh_h/` + DrainMarker + `" || test -L "$bh_h/` + DrainMarker + `"; } && return 1
`

// leaveHost gives the lock of the whole host back and leaves bh_enter with a failure.
const leaveHost = `{ exec 7>&-; return 1; }`

// enterBeside is bh_enter of a job that runs beside others: it looks at the turn for an instant, shares the lock of the whole host and takes its slot. A failure gives everything back.
// File descriptor 7 stays open in the command and its children, so the share ends with the last of them. The arguments are those of enterAlone, and the unit is not used.
// Each redirect names its file as a literal word: in the C locale, dash 0.5.13 changes a letter such as "ü" of a variable in a redirect target.
const enterBeside = `bh_enter() {
` + drained + `bh_on=` + WaitsForWhole + `; bh_why='the job that takes the whole host'
exec 6>>%[4]s; bh_lock -s 6; bh_rc=$?; exec 6>&-; test "$bh_rc" = 0 || return 1
exec 7>>%[5]s; bh_lock -s 7 || ` + leaveHost + `
bh_on=%[6]s; bh_why=%[1]s
%[2]s && return 0
` + leaveHost + `
}
`

// enterAlone is bh_enter of a job that takes the whole host: it takes the turn and keeps it, then the lock of the whole host, then its slot. Each lock file gets the unit of the job.
// The arguments are the reason text of the slot as a shell word, the command that takes the slot, the unit, the turn lock and the lock of the whole host as shell words, and the marker text of the slot.
const enterAlone = `bh_enter() {
bh_on=` + WaitsForWhole + `; bh_why='another job that takes the whole host'
[ "$bh_turn" = 1 ] || {
exec 6>>%[4]s; bh_lock 6 || { exec 6>&-; return 1; }
echo %[3]s > %[4]s; bh_turn=1
}
` + drained + `bh_on=` + WaitsForJobs + `; bh_why='the running jobs, because this job takes the whole host'
exec 7>>%[5]s; bh_lock 7 || ` + leaveHost + `
echo %[3]s > %[5]s
bh_on=%[6]s; bh_why=%[1]s
%[2]s && return 0
` + leaveHost + `
}
`

// hostWait tries bh_enter until it succeeds. The job says each new reason once, and its marker exists while it waits and holds what it waits for. The arguments are the marker as a shell word, the wait in seconds and the job key as a shell word.
const hostWait = `until bh_enter; do
[ "$bh_w" = "$bh_why" ] || { echo "waiting for $bh_why"; bh_w=$bh_why; }; echo %[3]s "$bh_on" > %[1]s; sleep %[2]d; done
trap - HUP INT TERM; rm -f "$bh_m"
`

// GuardedJob is a job on a host that a person can drain and that one job can have alone.
type GuardedJob struct {
	// Slot is the slot of the job. The zero Slot takes none.
	Slot model.Slot
	// Admission limits the start of a job with a slot.
	Admission Admission
	// State is the state folder of beehest on the host, as an absolute path.
	State string
	// Unit names the job in the status and in the name of its marker.
	Unit string
	// Command is what the job runs.
	Command string
	// Key is the job key of the call that submitted the job, or empty.
	Key string
}

// Script returns the job script. It runs the command after the host is not drained, no other job has the whole host or waits for it, and the slot is free.
// A job with a whole slot runs only while no other job does.
func (j GuardedJob) Script() string {
	slots := path.Join(j.State, SlotsFolder)
	folder := path.Join(slots, j.Slot.Class)
	marker := model.ShellQuote(path.Join(j.State, j.Unit+WaitingSuffix))
	head := fmt.Sprintf(hostHead, model.ShellQuote(folder), model.ShellQuote(j.State), marker)

	enter := enterBeside
	if j.Slot.Whole {
		enter = enterAlone
	}

	define, take := j.take(model.ShellQuote(folder))
	reason := model.ShellQuote("a slot of class " + j.Slot.Class + " on this host")

	waitsFor := model.ShellQuote(fmt.Sprintf("%s %s %d", WaitsForSlot, j.Slot.Class, j.Slot.Count))
	bhEnter := fmt.Sprintf(enter, reason, take, model.ShellQuote(j.Unit), model.ShellQuote(path.Join(slots, TurnLock)), model.ShellQuote(path.Join(slots, WholeLock)), waitsFor)

	return head + define + bhEnter + fmt.Sprintf(hostWait, marker, slotRetrySeconds, model.ShellQuote(cmp.Or(j.Key, noKey))) + j.Command
}

// take returns the shell command that takes the slot, and the function that the command needs. A job with no slot takes none.
func (j GuardedJob) take(folder string) (define, command string) {
	if !j.Slot.Limited() {
		return "", ":"
	}

	loop := fmt.Sprintf(slotLoop, folder, "", j.Slot.Count)
	if j.Admission.On() {
		return j.Admission.function(folder, loop), "bh_try"
	}

	return "", loop
}

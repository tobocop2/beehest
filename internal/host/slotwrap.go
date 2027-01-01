package host

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// slotRetrySeconds is the wait between two tries to take a slot.
const slotRetrySeconds = 2

// admitSettleSeconds is the time after an admitted start in which no other job is admitted. The pressure figure lags a start, so a second job that read it at once would pass on a stale reading.
const admitSettleSeconds = 10

const (
	// kernelLoadFile and kernelPressureFile are the kernel files that the admission reads when the caller names no other file.
	kernelLoadFile     = "/proc/loadavg"
	kernelPressureFile = "/proc/pressure/memory"
)

// slotHead starts the job script: folder (index 1), marker (index 2), stop trap and bh_lock, which returns 1 for a held lock and ends the job on any other failure of flock (class at index 4).
const slotHead = `mkdir -p %[1]s || exit 1; bh_m=%[2]s; bh_w=0
trap 'rm -f "$bh_m"; exit 143' HUP INT TERM
bh_lock() {
flock -n "$1"; bh_rc=$?
case $bh_rc in 0 | 1) return "$bh_rc" ;; 126 | 127) echo "cannot run flock, which the limit of slot class %[4]s needs. Install util-linux (flock) on the host" >&2 ;; *) echo "cannot take a slot of class %[4]s: flock ended with exit $bh_rc" >&2 ;; esac
rm -f "$bh_m"; exit "$bh_rc"
}
`

// slotLoop tries every lock file without waiting and succeeds when one is taken. The lock lives on file descriptor 9, which the command and its children
// inherit, so the kernel frees the slot when the last of them ends. The arguments are the folder at index 1 and the count at index 3.
// The job that takes a slot writes the uptime of the host into its lock file: the time of the take, on a clock that no clock step moves. A host with
// no /proc/uptime leaves an empty line. A try opens the file for append, which writes nothing.
// A redirect names its file as a literal word, because dash can change a letter such as "ü" of a variable there.
const slotLoop = `bh_i=1; while [ "$bh_i" -le %[3]d ]; do exec 9>>%[1]s/"$bh_i".lock; bh_lock 9 && { bh_up=; read -r bh_up _ 2>/dev/null </proc/uptime; echo "$bh_up" >%[1]s/"$bh_i".lock; break; }; exec 9>&-; bh_i=$((bh_i+1)); done; [ "$bh_i" -le %[3]d ]`

// slotWait is the wait of a job that found no slot: it says so once, writes the marker and sleeps. A stop signal removes the marker. The arguments are the marker at index 2, the class at index 4 and the wait in seconds at index 5.
const slotWait = `; do
[ "$bh_w" = 1 ] || { echo "waiting for a slot of class %[4]s on this host"; bh_w=1; }; : > %[2]s; sleep %[5]d; done
trap - HUP INT TERM; rm -f "$bh_m"
`

// leaveBusy leaves the admission function with a failure, and frees the admit lock, when the command before it failed.
const leaveBusy = `|| { exec 8>&-; return 1; }`

// admitOpen starts the admission function of a job. The admit lock on file descriptor 8 lets one job at a time read the figures and take a slot, and the stamp
// file holds the second of the last admitted start. The function closes the lock on every way out, so the lock is held only for the check. The arguments are the settle time and the folder.
const admitOpen = `bh_try() {
exec 8>%[2]s/../.admit.lock; bh_lock 8 ` + leaveBusy + `
bh_t=0; read -r bh_t 2>/dev/null < %[2]s/../.admit.at; [ $(( $(date +%%s) - ${bh_t:-0} )) -ge %[1]d ] ` + leaveBusy + `
`

// admitClose ends the admission function: the stamp of the start, and the release of the admit lock. The argument is the folder.
const admitClose = ` ` + leaveBusy + `
date +%%s > %s/../.admit.at; exec 8>&-; return 0
}
`

// Admission limits the start of a job by the load and the memory pressure of the host. A zero value limits nothing. A job waits with no slot lock and holds the admit lock only inside each check.
// It starts only when each figure is readable and at most its limit, and no other job started in the last admitSettleSeconds seconds. The admit files sit beside the class folders, so every class shares them.
type Admission struct {
	// MaxPressure is the highest memory pressure in percent, the avg10 of the some line, at which a job starts. Zero turns it off.
	MaxPressure int
	// TargetLoad is the highest load average per core at which a job starts. Zero turns it off.
	TargetLoad float64
	// LoadFile and PressureFile name the kernel files to read. An empty name means the kernel file.
	LoadFile, PressureFile string
}

// On reports whether the admission limits anything.
func (a Admission) On() bool { return a.MaxPressure > 0 || a.TargetLoad > 0 }

// function returns the shell function that tests the figures and takes a slot. The slot loop is the one of a job with no admission.
func (a Admission) function(folder, loop string) string {
	var sb strings.Builder

	fmt.Fprintf(&sb, admitOpen, admitSettleSeconds, folder)

	if a.MaxPressure > 0 {
		fmt.Fprintf(&sb, `awk -v m=%d '$1=="some" && $2 ~ /^avg10=[0-9.]+$/ { sub(/avg10=/,"",$2); ok = ($2+0 <= m) } END { exit !ok }' %s %s`+"\n", a.MaxPressure, model.ShellQuote(orDefault(a.PressureFile, kernelPressureFile)), leaveBusy)
	}

	if a.TargetLoad > 0 {
		fmt.Fprintf(&sb, `awk -v t=%s -v n="$(nproc --all)" 'NR == 1 && $1 ~ /^[0-9.]+$/ { ok = ($1 / n <= t) } END { exit !ok }' %s %s`+"\n", strconv.FormatFloat(a.TargetLoad, 'f', -1, 64), model.ShellQuote(orDefault(a.LoadFile, kernelLoadFile)), leaveBusy)
	}

	sb.WriteString(loop + fmt.Sprintf(admitClose, folder))

	return sb.String()
}

// orDefault returns name, or fallback when name is empty.
func orDefault(name, fallback string) string {
	if name == "" {
		return fallback
	}

	return name
}

// SlotWrap returns the job script that takes a slot of the class before it runs command. folder and marker are shell words that the caller has quoted:
// the folder that holds the lock files of the class, and the file that exists while the job waits. A job with no slot gets the command as it is.
// The command runs as a child of the script, so the lock stays held until the command and its children end.
func SlotWrap(slot model.Slot, folder, marker, command string) string {
	if !slot.Limited() {
		return command
	}

	args := []any{folder, marker, slot.Count, slot.Class, slotRetrySeconds}

	return fmt.Sprintf(slotHead, args...) + "until " + fmt.Sprintf(slotLoop, args...) + fmt.Sprintf(slotWait, args...) + command
}

package ssh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
)

var (
	// ErrNoAnswer is returned by ReadLoad for a host that did not answer within the read timeout or within the deadline of the caller, whichever ends first.
	ErrNoAnswer = errors.New("no answer")
	// ErrLoadText is returned by ReadLoad for an answer that beehest does not read. A reading is never half read.
	ErrLoadText = errors.New("the host gave a load reading that beehest does not read")
)

const (
	defaultReadTimeout = 10 * time.Second
	// waitGrain is the step to which the error rounds a caller deadline, which the clock reads a little after the caller set it.
	waitGrain = 50 * time.Millisecond
	// hostReadSeconds is the limit that the host puts on the read script, below the timeout of the caller.
	hostReadSeconds = "8"
	serviceSuffix   = ".service"
	pressurePrefix  = "avg10="
	// loadAverageFields is the count of figures on the load line: the averages of one, five and fifteen minutes.
	loadAverageFields = 3
	// heldFieldsNoUnit is the count of words of a held slot whose holder has no unit: the class, the lock number and the pid.
	heldFieldsNoUnit = 3
	// heldFieldsCanceled is the count of words of a held slot with the last part of the cgroup of a canceled holder and canceledWord after the pid.
	heldFieldsCanceled = 5
	// heldUnitField is the index of the cgroup word of a held slot.
	heldUnitField = 3
)

// The tags of the lines that the read script prints. The df text follows the last tag line.
const (
	loadTag     = "beehest-load"
	coresTag    = "beehest-cores"
	pressureTag = "beehest-pressure"
	waitingTag  = "beehest-waiting-count"
	heldTag     = "beehest-held"
	diskTag     = "beehest-df"
	// drainingTag is printed only when the drain marker is there. The text of the marker follows it as base64.
	drainingTag = "beehest-draining"
	// wholeTag is printed only when a job has the whole host or waits for it: the word for which, then the name of its unit.
	wholeTag     = "beehest-whole"
	wholeHeld    = "held"
	wholeWaiting = "waiting"
	// wholeFieldsWithUnit is the count of words of a whole line that names a unit, and maxWholeFields that of one with canceledWord too.
	wholeFieldsWithUnit = 2
	maxWholeFields      = 3
	// canceledWord ends the line of a job that beehest canceled.
	canceledWord = "canceled"
	// sharedTag is printed for each job that shares the lock of the whole host: the name of its unit.
	sharedTag = "beehest-shared"
	// waitsTag is printed for each job that waits: the name of its unit, then the words of its marker.
	waitsTag = "beehest-waits"
	// minWaitFields is the count of words of a waits line with what the job waits for: the unit, the key and one word.
	minWaitFields = 3
	// unitBytes is the most bytes that the read takes of the unit name in a lock file.
	unitBytes = "200"
	// cleanupTag is printed only when a cleanup wrote its record. The word for its age and the figures of the record follow it.
	cleanupTag       = "beehest-cleanup-record"
	cleanupTagRecent = "recent"
	cleanupTagAhead  = "ahead"
	cleanupTagOld    = "old"
	// cleanupTagUnreadable is the word for a record that is there and that beehest cannot read.
	cleanupTagUnreadable = "unreadable"
)

// loadScript reads the state, the load, the waiting jobs, the held slots and the disk of the host, and changes nothing. Its argument is the work root as the config names it: an absolute path, a path under the login folder, or empty for the login folder.
// A slot is held when a flock probe of its file fails. /proc/locks only names the holder, and a holder that it does not name has pid 0.
// /proc/locks names the process that took a lock. For a job of beehest that is the flock program, which ended at once, so openers names each process of a job that has the lock through a descriptor. A job that waits opens the file too, and has no lock.
// A program that holds the lock has the file open. So a process of the table whose descriptors can be read and do not open it is not named: the holder
// ended, and another program got its number.
// A process that started after the last take of the slot is not named either: it got the number of the holder. The lock file holds the uptime of the
// host at the take, and /proc/<pid>/stat holds the start of a process since the boot, so a step of the host clock changes neither. A lock file with no uptime,
// as a job of an older build or a failed write leaves it, names a running process only when a descriptor of it on the slot file has the lock.
// A job writes its marker again at each try, so a marker that is old is left by a job that no signal could end with its trap, and it names no wait.
// The script changes into the work root and names each path from there, in ASCII. So no variable holds the work root and no redirect names it: dash 0.5.13
// in the C locale can change a letter such as "ü" in the value of a variable that it sets from an argument, and in the target of a redirect.
// A slot file that cannot be probed stops the read with a line that names flock.
// The record of the cleanup is read before the probe of the whole host, because a run takes the lock first and writes its start second: a read after
// a free probe can see the start of a run that holds the lock by then. It is read again when the lock is held, and when it held only a start, which
// a run that ended during the probe has completed by then.
const loadScript = host.ThereScript + `proc=/proc
die() { echo "beehest-load: $1: $2" >&2; exit 3; }
case $1 in /*) ;; *)
pwd -P >/dev/null || die login "exit $?"
case $1 in '') set -- . ;; *) set -- "./${1#\~/}" ;; esac ;;
esac
test -d "$1" && cd "$1" || die root "$1 is not a folder"
d=./` + stateFolder + `
canceled() {
if test -e "$d/$1` + canceledSuffix + `"; then echo ` + canceledWord + `; fi
}
openers() {
for fd in $(find -L "$proc"/[0-9]*/fd -maxdepth 1 -samefile "$1" 2>/dev/null); do
p=${fd#"$proc"/}; p=${p%%/*}
grep -qs '^lock:.* FLOCK ' "$proc/$p/fdinfo/${fd##*/}" || continue
unit=$(sed -n '1s#.*/##p' "$proc/$p/cgroup" 2>/dev/null)
case $unit in beehest-*) echo "$p $unit" ;; esac
done
}
refuted() {
case $1 in ''|*[!0-9]*|0*) return 1 ;; esac
fds=$(ls "$proc/$1/fd" 2>/dev/null) || return 1
for fd in $fds; do test "$proc/$1/fd/$fd" -ef "$2" && return 1; done
return 0
}
num_of() { case $1 in '' | *[!0-9]*) return 1 ;; esac; }
locked() {
for fd in $(ls "$proc/$1/fd" 2>/dev/null); do
test "$proc/$1/fd/$fd" -ef "$2" && grep -qs '^lock:.* FLOCK ' "$proc/$1/fdinfo/$fd" && return 0
done
return 1
}
younger() {
took=$(head -c 32 "$2" 2>/dev/null)
took=${took%%.*}
if ! num_of "$took"; then test -d "$proc/$1" && ! locked "$1" "$2"; return; fi
ticks=$(sed -n '1s/.*) //p' "$proc/$1/stat" 2>/dev/null | awk '{ print $20 }')
hz=$(getconf CLK_TCK 2>/dev/null)
num_of "$ticks" && num_of "$hz" || return 1
test $((ticks / hz)) -gt $((took + 1))
}
holder() {
dev=$(findmnt -nr -o MAJ:MIN -T "$1" 2>/dev/null) || return 0
case $dev in [0-9]*:[0-9]*) ;; *) return 0 ;; esac
case $dev in *[!0-9:]*|*:*:*) return 0 ;; esac
ino=$(stat -c %i "$1" 2>/dev/null) || return 0
case $ino in ''|*[!0-9]*) return 0 ;; esac
key=$(printf '%02x:%02x:%s' "${dev%:*}" "${dev#*:}" "$ino")
for p in $(printf '%s\n' "$locks" | awk -v k="$key" '$2 == "FLOCK" && $6 == k { print $5 }'); do
refuted "$p" "$1" && continue
younger "$p" "$1" && continue
echo "$p $(sed -n '1s#.*/##p' "$proc/$p/cgroup" 2>/dev/null)"
return 0
done
}
awk 'NR == 1 { print "` + loadTag + `", $1, $2, $3 }' /proc/loadavg || exit 3
echo "` + coresTag + ` $(nproc --all)"
if there "$d/` + host.DrainMarker + `"; then
head -c ` + drainNoteBytes + ` "$d/` + host.DrainMarker + `" >/dev/null || ! there "$d/` + host.DrainMarker + `" || die drain "the marker cannot be read"
echo "` + drainingTag + ` $(head -c ` + drainNoteBytes + ` "$d/` + host.DrainMarker + `" 2>/dev/null | base64 | tr -d '\n')"; fi
taken() {
test -e "$1" || return 1
{ flock -s -n -E 200 7; } 7<"$1"; rc=$?
test $rc -eq 0 && return 1
test $rc -eq 200 || die flock "exit $rc"
by=$(head -c ` + unitBytes + ` "$1" | tr -cd 'A-Za-z0-9._-')
echo "` + wholeTag + ` $2 $by $(canceled "$by")"
}
` + cleanupFolder + cleanupRecent + `last() {
now=$(date +%s); record=
if recent; then record="` + cleanupTag + ` ` + cleanupTagRecent + ` $s $e $rc"; elif plain; then
if test "$now" -lt "${e:-$s}"; then record="` + cleanupTag + ` ` + cleanupTagAhead + ` $s $e $rc"; else record="` + cleanupTag + ` ` + cleanupTagOld + ` $s $e $rc"; fi
elif test -e "$r" || test -L "$r"; then record="` + cleanupTag + ` ` + cleanupTagUnreadable + `"
fi
}
last
if taken "$d/` + host.SlotsFolder + `/` + host.WholeLock + `" ` + wholeHeld + `; then last; else taken "$d/` + host.SlotsFolder + `/` + host.TurnLock + `" ` + wholeWaiting + `; test -z "$s" || test -n "$e" || last; fi
test -z "$record" || echo "$record"
awk '$1 == "some" { print "` + pressureTag + `", $2 }' /proc/pressure/memory 2>/dev/null
n=0; for f in "$d"/*.waiting; do if test -e "$f"; then n=$((n+1)); fi; done; echo "` + waitingTag + ` $n"
locks=$(cat /proc/locks 2>/dev/null)
for dir in "$d"/slots/*/; do
test -d "$dir" || continue
class=$(basename "$dir")
for f in "$dir"*.lock; do
test -e "$f" || continue
{ flock -n -E 200 7; } 7<"$f"; rc=$?
test $rc -eq 0 && continue
test $rc -eq 200 || die flock "exit $rc"
who=$(holder "$f")
by=${who#* }
test -n "$by" || { by=$(openers "$f" | head -n 1); test -z "$by" || who=$by; by=${who#* }; }
echo "` + heldTag + ` $class $(basename "$f" .lock) ${who:-0} $(canceled "${by%.service}")"
done
done
whole="$d/` + host.SlotsFolder + `/` + host.WholeLock + `"
test ! -e "$whole" || for unit in $(openers "$whole" | awk '{ print $2 }' | sort -u); do
echo "` + sharedTag + ` $unit $(canceled "${unit%.service}")"
done
for f in $(cd "$d" 2>/dev/null && find . -maxdepth 1 -name '*` + host.WaitingSuffix + `' -mmin -5); do
unit=${f#./}
echo "` + waitsTag + ` ${unit%` + host.WaitingSuffix + `} $(head -c ` + unitBytes + ` "$d/$f" 2>/dev/null | tr -cd '[:alnum:][:punct:] ')"
done
echo ` + diskTag + `
` + host.DiskCall + `. ` + host.UnitTempExpr + `
`

// ReadLoad reads the load, the cores, the memory pressure, the disk, the waiting jobs and the held slots in one read-only call that ends within the read timeout.
func (h *Host) ReadLoad(ctx context.Context) (model.HostLoad, error) {
	readCtx, cancel := context.WithTimeout(ctx, h.readTimeout)
	defer cancel()

	wait := readWait(readCtx)

	out, err := h.readLoadText(readCtx)
	if err != nil {
		if errors.Is(readCtx.Err(), context.DeadlineExceeded) {
			return model.HostLoad{}, fmt.Errorf("%w in %s", ErrNoAnswer, wait)
		}

		return model.HostLoad{}, err
	}

	return parseLoad(out)
}

// readWait returns the wait that ends the read: the time left when the read starts on the deadline of the read context, which is the shorter of the caller deadline and the read timeout. A wait from the grain up is rounded to the grain, and a shorter wait to whole milliseconds.
func readWait(readCtx context.Context) time.Duration {
	deadline, _ := readCtx.Deadline()

	left := max(time.Until(deadline), 0)
	if left >= waitGrain {
		return left.Round(waitGrain)
	}

	return left.Round(time.Millisecond)
}

// readLoadText runs the read script once. The script resolves the work root on the host, so the read needs no other call.
func (h *Host) readLoadText(ctx context.Context) (string, error) {
	return h.run(ctx, "load read", "timeout", hostReadSeconds, "sh", "-c", loadScript, "sh", h.values.workRoot)
}

// ReadHost reads the state, the disk and the load of the host in one call of ssh. A host that the link cannot reach is absent, with no load.
// The state is draining when the drain marker is there, and up otherwise. It is the whole read of beehest status, so each host costs one call.
func (h *Host) ReadHost(ctx context.Context) (model.HostStatus, model.HostLoad, error) {
	load, err := h.ReadLoad(ctx)
	if errors.Is(err, link.ErrDropped) {
		return model.HostStatus{State: model.HostAbsent}, model.HostLoad{}, nil
	}

	if err != nil {
		return model.HostStatus{}, model.HostLoad{}, err
	}

	state := model.HostUp
	if load.Draining {
		state = model.HostDraining
	}

	return model.HostStatus{State: state, Disk: load.Disk}, load, nil
}

// parseLoad reads the text of loadScript. The load, cores, waiting and df parts must be there once, and every line must parse.
func parseLoad(out string) (model.HostLoad, error) {
	head, df, found := strings.Cut(out, diskTag+"\n")
	if !found {
		return model.HostLoad{}, fmt.Errorf("%w: no disk part", ErrLoadText)
	}

	disk, err := host.ParseDisk(df)
	if err != nil {
		return model.HostLoad{}, fmt.Errorf("%w: %w", ErrLoadText, err)
	}

	load := model.HostLoad{Disk: disk}

	if err = parseLines(&load, head); err != nil {
		return model.HostLoad{}, err
	}

	load.Cleanup = cleanupOf(load)

	return load, nil
}

// cleanupOf is the last cleanup of the host. It runs while its unit has the whole host, and its record then has only the start.
// On a disk with no free block the lock file has no name, so a recent run with no end is then the one that has the host.
func cleanupOf(load model.HostLoad) model.Cleanup {
	unnamed := load.Whole.Unit == "" && load.Cleanup.Recent && load.Cleanup.State == model.CleanupStopped
	if load.Whole.Held && (unnamed || load.Whole.Unit == cleanupUnit) {
		run := model.Cleanup{State: model.CleanupRunning}
		// A run that holds the lock and has not written its start yet leaves the record of the run before it, which gives no start.
		if load.Cleanup.Recent && load.Cleanup.State == model.CleanupStopped {
			run.Started = load.Cleanup.Started
		}

		return run
	}

	return load.Cleanup
}

// parseLines reads the tag lines of the text into load and checks that the lines that every host prints are there once.
func parseLines(load *model.HostLoad, text string) error {
	seen := map[string]bool{}

	for _, line := range model.NonEmptyLines(text) {
		tag, rest, _ := strings.Cut(line, " ")
		if seen[tag] && !slices.Contains([]string{heldTag, sharedTag, waitsTag}, tag) {
			return fmt.Errorf("%w: %q twice", ErrLoadText, tag)
		}

		seen[tag] = true

		if err := parseLine(load, tag, strings.Fields(rest)); err != nil {
			return fmt.Errorf("%w: %q", err, line)
		}
	}

	return requireTags(seen)
}

// requireTags refuses a reading that lacks a line that every host prints.
func requireTags(seen map[string]bool) error {
	for _, tag := range []string{loadTag, coresTag, waitingTag} {
		if !seen[tag] {
			return fmt.Errorf("%w: no %q line", ErrLoadText, tag)
		}
	}

	return nil
}

func parseLine(load *model.HostLoad, tag string, fields []string) error {
	switch tag {
	case loadTag:
		return parseAverages(load, fields)
	case coresTag:
		return parseCount(&load.Cores, 1, fields)
	case pressureTag:
		return parsePressure(load, fields)
	case waitingTag:
		return parseCount(&load.Waiting, 0, fields)
	}

	return parseJobLine(load, tag, fields)
}

// parseJobLine reads a line about one job, and hands every other line on.
func parseJobLine(load *model.HostLoad, tag string, fields []string) error {
	switch tag {
	case heldTag:
		return parseHeld(load, fields)
	case sharedTag:
		return parseShared(load, fields)
	case waitsTag:
		parseWaits(load, fields)

		return nil
	}

	return parseClosed(load, tag, fields)
}

// parseClosed reads a line that says who keeps jobs off the host.
func parseClosed(load *model.HostLoad, tag string, fields []string) error {
	switch tag {
	case drainingTag:
		return parseDraining(load, fields)
	case wholeTag:
		return parseWhole(load, fields)
	case cleanupTag:
		load.Cleanup = readRecord(fields)

		return nil
	}

	return ErrLoadText
}

// readRecord reads the line of the last cleanup. The file is data of the host, so a record that beehest does not read never closes the host.
func readRecord(fields []string) model.Cleanup {
	if len(fields) == 0 {
		return model.Cleanup{}
	}

	if fields[0] == cleanupTagUnreadable {
		return model.Cleanup{State: model.CleanupUnreadable}
	}

	run, err := parseRecord(fields[1:])
	if err != nil {
		return model.Cleanup{}
	}

	run.Recent, run.Ahead = fields[0] == cleanupTagRecent, fields[0] == cleanupTagAhead

	return run
}

// parseDraining reads the line that says the drain marker is there. Its one word is the text of the marker, and a marker with no text has none.
func parseDraining(load *model.HostLoad, fields []string) error {
	if len(fields) > 1 {
		return ErrLoadText
	}

	text, err := base64.StdEncoding.DecodeString(strings.Join(fields, ""))
	if err != nil {
		return ErrLoadText
	}

	load.Draining, load.Drain = true, model.ParseDrainNote(string(text))

	return nil
}

// parseWhole reads the line of the job that has the whole host or waits for it. A name that is no job unit is left out.
func parseWhole(load *model.HostLoad, fields []string) error {
	if len(fields) == 0 || len(fields) > maxWholeFields || (fields[0] != wholeHeld && fields[0] != wholeWaiting) {
		return ErrLoadText
	}

	load.Whole = model.WholeHostUse{Held: fields[0] == wholeHeld, Waiting: fields[0] == wholeWaiting}
	if len(fields) >= wholeFieldsWithUnit {
		load.Whole.Unit = unitOfCgroup(fields[1])
	}

	return parseCanceled(&load.Whole.Canceled, fields[min(len(fields), wholeFieldsWithUnit):])
}

// parseShared reads one job that shares the lock of the whole host. A name that is no job unit is left out.
func parseShared(load *model.HostLoad, fields []string) error {
	if len(fields) == 0 {
		return ErrLoadText
	}

	job := model.HostUnit{Unit: unitOfCgroup(fields[0])}
	if job.Unit == "" {
		return nil
	}

	if err := parseCanceled(&job.Canceled, fields[1:]); err != nil {
		return err
	}

	load.Shared = append(load.Shared, job)

	return nil
}

// parseWaits reads one job that waits. A marker with no words yet, which the job is writing, and a file that names no job unit are left out.
func parseWaits(load *model.HostLoad, fields []string) {
	if len(fields) < minWaitFields {
		return
	}

	wait := model.HostWait{Unit: unitOfCgroup(fields[0] + serviceSuffix), Key: fields[1], For: fields[2:]}
	if wait.Unit != "" {
		load.Waits = append(load.Waits, wait)
	}
}

// parseCanceled reads the word that can end the line of a job.
func parseCanceled(target *bool, words []string) error {
	if len(words) == 0 {
		return nil
	}

	if len(words) > 1 || words[0] != canceledWord {
		return ErrLoadText
	}

	*target = true

	return nil
}

func parseAverages(load *model.HostLoad, fields []string) error {
	if len(fields) != loadAverageFields {
		return ErrLoadText
	}

	for i, target := range []*float64{&load.One, &load.Five, &load.Fifteen} {
		value, err := parseFigure(fields[i])
		if err != nil {
			return err
		}

		*target = value
	}

	return nil
}

// parseFigure reads a number that is not negative, not infinite and not NaN.
func parseFigure(text string) (float64, error) {
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, ErrLoadText
	}

	return value, nil
}

// parseCount reads one whole number of at least least into target.
func parseCount(target *int, least int, fields []string) error {
	if len(fields) != 1 {
		return ErrLoadText
	}

	value, err := strconv.Atoi(fields[0])
	if err != nil || value < least {
		return ErrLoadText
	}

	*target = value

	return nil
}

// parsePressure reads the avg10 figure of the some line of the memory pressure file.
func parsePressure(load *model.HostLoad, fields []string) error {
	if len(fields) != 1 {
		return ErrLoadText
	}

	text, found := strings.CutPrefix(fields[0], pressurePrefix)
	if !found {
		return ErrLoadText
	}

	value, err := parseFigure(text)
	if err != nil {
		return err
	}

	load.Pressure, load.PressureKnown = value, true

	return nil
}

// parseHeld reads one held slot: the class, the lock number, the pid of the holder and the unit, which is missing when the holder ended.
// A pid that is 0, negative or not a number means the kernel names no holder: the slot is held and the holder pid stays 0.
func parseHeld(load *model.HostLoad, fields []string) error {
	if len(fields) < heldFieldsNoUnit || len(fields) > heldFieldsCanceled || !model.SlotClassPattern.MatchString(fields[0]) {
		return ErrLoadText
	}

	holder := model.SlotHolder{Class: fields[0]}

	if err := parseCount(&holder.Lock, 1, fields[1:2]); err != nil {
		return err
	}

	holder.PID = holderPID(fields[2])

	if err := nameHolder(&holder, fields[heldUnitField:]); err != nil {
		return err
	}

	load.Held = append(load.Held, holder)

	return nil
}

// nameHolder reads the words after the pid of a held slot: the unit, and canceledWord for a canceled one. Both can be missing.
func nameHolder(holder *model.SlotHolder, words []string) error {
	if len(words) == 0 {
		return nil
	}

	holder.Unit = unitOfCgroup(words[0])

	return parseCanceled(&holder.Canceled, words[1:])
}

// holderPID returns the pid that the text names, or 0 when the text is not a pid above 0.
func holderPID(text string) int {
	pid, err := strconv.Atoi(text)
	if err != nil || pid < 1 {
		return 0
	}

	return pid
}

// unitOfCgroup returns the job unit that the last part of a cgroup path names, or empty for a holder that no job unit runs.
func unitOfCgroup(last string) string {
	unit := strings.TrimSuffix(last, serviceSuffix)
	if !unitPattern.MatchString(unit) {
		return ""
	}

	return unit
}

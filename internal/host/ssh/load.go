package ssh

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/host"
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
	// heldFieldsWithUnit is the count of words of a held slot with the last part of the cgroup of the holder after the pid.
	heldFieldsWithUnit = 4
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
)

// loadScript reads the load, the waiting jobs and the held slots of the host with the state folder and the work root as arguments, and changes nothing.
// A slot is keyed by the device of its mount and its inode, as /proc/locks prints them, and a read that cannot decide fails with a line that names the tool.
const loadScript = `d=$1
proc=/proc
die() { echo "beehest-load: $1: $2" >&2; exit 3; }
refuted() {
case $1 in ''|*[!0-9]*|0*) return 1 ;; esac
fds=$(ls "$proc/$1/fd" 2>/dev/null) || return 1
mine=$(awk -v k="$2" '$1 == "lock:" && $3 == "FLOCK" && $7 == k { n++ } END { print n + 0 }' "$proc"/"$1"/fdinfo/* 2>/dev/null)
test "$mine" -ge "$4" || return 1
for fd in $fds; do test "$proc/$1/fd/$fd" -ef "$3" && return 1; done
return 0
}
awk 'NR == 1 { print "` + loadTag + `", $1, $2, $3 }' /proc/loadavg || exit 3
echo "` + coresTag + ` $(nproc --all)"
awk '$1 == "some" { print "` + pressureTag + `", $2 }' /proc/pressure/memory 2>/dev/null
n=0; for f in "$d"/*.waiting; do if test -e "$f"; then n=$((n+1)); fi; done; echo "` + waitingTag + ` $n"
locks=$(cat /proc/locks) || die proc-locks "cannot be read"
for dir in "$d"/slots/*/; do
test -d "$dir" || continue
class=$(basename "$dir")
for f in "$dir"*.lock; do
test -e "$f" || continue
dev=$(findmnt -nr -o MAJ:MIN -T "$f"); rc=$?
test $rc -eq 0 || die findmnt "exit $rc"
case $dev in [0-9]*:[0-9]*) ;; *) die findmnt "no MAJ:MIN" ;; esac
case $dev in *[!0-9:]*|*:*:*) die findmnt "no MAJ:MIN" ;; esac
awk -v d="$dev" '$3 == d { f = 1 } END { exit !f }' /proc/self/mountinfo || die findmnt "device $dev matches no mount"
ino=$(stat -c %i "$f"); rc=$?
test $rc -eq 0 || die stat "exit $rc"
case $ino in ''|*[!0-9]*) die stat "no number" ;; esac
key=$(printf '%02x:%02x:%s' "${dev%:*}" "${dev#*:}" "$ino")
lock=$(basename "$f" .lock)
printf '%s\n' "$locks" | awk -v k="$key" '$2 == "FLOCK" && $6 == k && !dup[$0]++ { n[$5]++ } END { for (p in n) print p, n[p] }' | while read -r p n; do
refuted "$p" "$key" "$f" "$n" && continue
unit=$(sed -n '1s#.*/##p' "$proc/$p/cgroup" 2>/dev/null)
echo "` + heldTag + ` $class $lock $p $unit"
done
done
done
echo ` + diskTag + `
df -P -k "$2"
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

func (h *Host) readLoadText(ctx context.Context) (string, error) {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return "", err
	}

	return h.run(ctx, "load read", "timeout", hostReadSeconds, "sh", "-c", loadScript, "sh", path.Join(root, stateFolder), root)
}

// parseLoad reads the text of loadScript. The load, cores, waiting and df parts must be there once, and every line must parse.
func parseLoad(out string) (model.HostLoad, error) {
	head, df, found := strings.Cut(out, diskTag+"\n")
	if !found {
		return model.HostLoad{}, fmt.Errorf("%w: no disk part", ErrLoadText)
	}

	free, err := host.ParseFreeBytes(df)
	if err != nil {
		return model.HostLoad{}, fmt.Errorf("%w: %w", ErrLoadText, err)
	}

	load := model.HostLoad{Disk: model.DiskReading{FreeBytes: free, Readable: true}}

	if err = parseLines(&load, head); err != nil {
		return model.HostLoad{}, err
	}

	return load, nil
}

// parseLines reads the tag lines of the text into load and checks that the lines that every host prints are there once.
func parseLines(load *model.HostLoad, text string) error {
	seen := map[string]bool{}

	for _, line := range model.NonEmptyLines(text) {
		tag, rest, _ := strings.Cut(line, " ")
		if seen[tag] && tag != heldTag {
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
	case heldTag:
		return parseHeld(load, fields)
	}

	return ErrLoadText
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
	if len(fields) < heldFieldsNoUnit || len(fields) > heldFieldsWithUnit || !model.SlotClassPattern.MatchString(fields[0]) {
		return ErrLoadText
	}

	holder := model.SlotHolder{Class: fields[0]}

	if err := parseCount(&holder.Lock, 1, fields[1:2]); err != nil {
		return err
	}

	holder.PID = holderPID(fields[2])

	if len(fields) == heldFieldsWithUnit {
		holder.Unit = unitOfCgroup(fields[heldUnitField])
	}

	load.Held = append(load.Held, holder)

	return nil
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

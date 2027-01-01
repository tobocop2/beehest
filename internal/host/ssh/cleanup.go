package ssh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// ErrCleanupText is returned for an answer about the cleanup that beehest does not read.
var ErrCleanupText = errors.New("the host gave a cleanup answer that beehest does not read")

const (
	// cleanupUnit is the one name of the cleanup on a host, so systemd refuses a second one, also from another engine.
	cleanupUnit = "beehest-cleanup"
	// cleanupFolder is the runtime folder of the job user in $run. It is in memory, so a full disk does not lose the record of a run. A restart of the host empties it.
	cleanupFolder = `run=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
r=$run/` + cleanupUnit + `
`
	// cleanupSeconds is the limit of one run, and also the time after a run in which no other one starts.
	cleanupSeconds = "600"
	// cleanupWait is the longest wait for the unit: its limit, the time that systemd needs to stop it, and one minute more.
	cleanupWait = 10*time.Minute + stopTimeout*time.Second + time.Minute
	// cleanupLogBytes is the size of the end of the output that stays on the host.
	cleanupLogBytes = "65536"

	// The modes and the answers of cleanupAsk.
	cleanupStart   = "start"
	cleanupRead    = "read"
	cleanupActive  = "active"
	cleanupRecord  = "record"
	cleanupDrained = "drained"
	cleanupHeld    = "held"
	cleanupNone    = "none"

	// recordEnded is the count of the figures of a run that ended by itself. A run with only its start did not.
	recordEnded = 3
)

// cleanupRecent is a part of the two formats below and of loadScript. It defines plain, which says whether the record is plain numbers, and recent, which reads the record in the file $r into s, e and rc, and succeeds when the last run is less than the quiet time before $now.
// The record is the start of the run, then its end and its exit status, in seconds since 1970. A run with no end counts to its limit. A record that is not three plain numbers, or whose start has under ten digits, which a cut write leaves, or that is from the future, counts as none.
const cleanupRecent = `num() { case $1 in '' | 0?* | *[!0-9]* | ????????????*) return 1 ;; esac; }
plain() { num "$s" && test "$s" -ge 1000000000 && { test -z "$e" || { num "$e" && num "$rc"; }; }; }
recent() {
s=; e=; rc=
test -f "$r" || return 1
read -r s e rc < "$r"
plain || return 1
test "$now" -ge "${e:-$s}" && test $((now - ${e:-$((s + ` + cleanupSeconds + `))})) -lt ` + cleanupSeconds + `
}
`

// cleanupJob is the script of the unit. It runs the command only while it alone holds the lock of the whole host. A reader of the status shares that lock for an instant, so the script tries for two seconds.
// A script that does not get the lock says so in the file $r.held, which it empties first, so no mark of an earlier run stays. That write uses true,
// because dash ends a script at a redirect of : that fails. A script that cannot keep the start of the run does not run the command, because nothing would hold back the next run.
// The end goes behind the start in the same file, so a write that fails keeps the start.
// The command gets no lock file, and its output goes only to the log. tail ignores the stop of the unit, so the log also has the end of a command that was stopped.
// The verbs of the format are the state folder, the command, the lock of the whole host and the log, each as one shell word. The two files are literal
// words, because dash can change a letter of a variable in the target of a redirect. The argument of the script is the runtime folder.
const cleanupJob = `d=%[1]s
r=$1/` + cleanupUnit + `
` + cleanupRecent + `true > "$r.held"
mkdir -p "$d/` + host.SlotsFolder + `" || exit 1
exec 7>>%[3]s
flock -w 2 7 || { echo held > "$r.held"; exit 0; }
now=$(date +%%s)
if test -e "$d/` + host.DrainMarker + `" || test -L "$d/` + host.DrainMarker + `" || recent; then exit 0; fi
echo ` + cleanupUnit + ` > %[3]s
printf %%s "$now" > "$r"
test "$(cat "$r")" = "$now" || exit 0
rc=$({ { sh -c -- %[2]s 2>&1 3>&- 7>&-; echo $? >&3; } | { trap '' TERM; exec tail -c ` + cleanupLogBytes + ` > %[4]s 3>&- 7>&-; }; } 3>&1)
echo " $(date +%%s) $rc" >> "$r"
`

// cleanupLog is the file in the state folder that keeps the end of the output. beehest never reads it.
const cleanupLog = "cleanup.log"

// cleanupAsk prints what the cleanup does now. In the mode start it first starts the unit when none runs, none ran a short time ago and the host is not drained.
// Its arguments are the state folder, the mode, the work root and the script of the unit as base64. The state folder goes to answer as an argument,
// because dash 0.5.13 in the C locale can change a letter such as "ü" in the value of a variable that it sets from an argument.
const cleanupAsk = cleanupFolder + cleanupRecent + `answer() {
state=$(systemctl --user show -p ActiveState --value ` + cleanupUnit + `) || exit 1
case $state in active | activating | deactivating | reloading) echo ` + cleanupActive + `; return ;; esac
now=$(date +%%s)
if recent; then echo "` + cleanupRecord + ` $s $e $rc"; return; fi
there "$1/` + host.DrainMarker + `" && echo ` + cleanupDrained + `
}
answer "$1" && exit 0
if test "$2" = ` + cleanupRead + `; then
if test -s "$r.held" && test -w "$r.held"; then echo ` + cleanupHeld + `; else echo ` + cleanupNone + `; fi
exit 0
fi
systemd-run --user --quiet --collect --unit=` + cleanupUnit + ` -p RuntimeMaxSec=` + cleanupSeconds + ` -p TimeoutStopSec=%d -p "WorkingDirectory=$3" -- sh -c "eval \"\$(printf %%s $4 | base64 -d)\"" sh "$run"
rc=$?
test $rc -eq 0 && { echo ` + cleanupActive + `; exit 0; }
answer "$1" || exit $rc
`

// Cleanup runs `host.cleanup_command` as a unit of the job user while no job of beehest runs on the host, and waits for its end. It gives the empty state when the project sets no command.
// A command that runs already is waited for, and one that ran a short time ago is not run again: its result is the answer. An end of the wait does not stop the command.
func (h *Host) Cleanup(ctx context.Context) (model.Cleanup, error) {
	run, err := h.askCleanup(ctx, cleanupStart)

	for deadline := h.clock.Now().Add(cleanupWait); err == nil && run.State == model.CleanupRunning; {
		if !h.clock.Now().Before(deadline) {
			return model.Cleanup{State: model.CleanupStopped}, nil
		}

		if err = h.clock.Sleep(ctx, h.clock.Poll); err == nil {
			run, err = h.askCleanup(ctx, cleanupRead)
		}
	}

	return run, err
}

// StartCleanup is Cleanup with no wait for the end of the command.
func (h *Host) StartCleanup(ctx context.Context) error {
	_, err := h.askCleanup(ctx, cleanupStart)

	return err
}

// askCleanup runs cleanupAsk in the mode and reads its answer. A host with no command is not called.
func (h *Host) askCleanup(ctx context.Context, mode string) (model.Cleanup, error) {
	if h.config.CleanupCommand == "" {
		return model.Cleanup{}, nil
	}

	root, err := h.WorkRoot(ctx)
	if err != nil {
		return model.Cleanup{}, err
	}

	dir := path.Join(root, stateFolder)
	lock := path.Join(dir, host.SlotsFolder, host.WholeLock)
	job := fmt.Sprintf(cleanupJob, model.ShellQuote(dir), model.ShellQuote(h.config.CleanupCommand), model.ShellQuote(lock), model.ShellQuote(path.Join(dir, cleanupLog)))

	out, err := h.run(ctx, "cleanup", "sh", "-c", host.ThereScript+fmt.Sprintf(cleanupAsk, stopTimeout), "sh", dir, mode, root, base64.StdEncoding.EncodeToString([]byte(job)))
	if err != nil {
		return model.Cleanup{}, err
	}

	return parseCleanup(out)
}

// parseCleanup reads the answer of cleanupAsk.
func parseCleanup(out string) (model.Cleanup, error) {
	word, rest, _ := strings.Cut(strings.TrimSpace(out), " ")

	switch word {
	case cleanupActive:
		return model.Cleanup{State: model.CleanupRunning}, nil
	case cleanupHeld:
		return model.Cleanup{State: model.CleanupBusy}, nil
	case cleanupNone:
		return model.Cleanup{State: model.CleanupUnrecorded}, nil
	case cleanupDrained:
		return model.Cleanup{State: model.CleanupDrained}, nil
	case cleanupRecord:
		return parseRecord(strings.Fields(rest))
	}

	return model.Cleanup{}, ErrCleanupText
}

// parseRecord reads the figures of the record of a recent run: the start alone, for a run that did not end by itself, or the start, the end and the exit status.
func parseRecord(fields []string) (model.Cleanup, error) {
	figures := make([]int64, len(fields))

	for i, field := range fields {
		value, err := strconv.ParseInt(field, 10, 64)
		if err != nil {
			return model.Cleanup{}, ErrCleanupText
		}

		figures[i] = value
	}

	switch len(figures) {
	case 1:
		return model.Cleanup{State: model.CleanupStopped, Recent: true, Started: time.Unix(figures[0], 0).UTC()}, nil
	case recordEnded:
		return model.Cleanup{State: model.CleanupEnded, Recent: true, Started: time.Unix(figures[0], 0).UTC(), Ended: time.Unix(figures[1], 0).UTC(), Exit: int(figures[2])}, nil
	}

	return model.Cleanup{}, ErrCleanupText
}

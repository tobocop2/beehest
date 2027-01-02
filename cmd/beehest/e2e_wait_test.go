package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

// e2eWaiting is a fact that a script waits for. runs is the folder where the run and serve processes of the script record their pids.
// ended, when set, closes when the run that the wait is inside of ends. bound is the guard against a real hang. state, when set, says where the run stands.
// end, when set, is the time at which the wait gives up: no window reaches past it.
// steps, when set, counts the steps that the run made. The guard then fails only when a window of bound adds no step, or at the end of window e2eWindows.
type e2eWaiting struct {
	what  string
	found func() bool
	runs  string
	ended <-chan struct{}
	bound time.Duration
	end   time.Time
	state func() string
	steps func() int
}

// e2eWindows is the most windows of its bound that a wait with a count of steps lasts, so a run that makes steps without end still fails.
const e2eWindows = 5

// waitOn is the one wait of the e2e scripts and of the fake forge. It returns when the fact is recorded.
// When every run or serve process of the script is gone, and one of them began after the wait began, or when ended closes, and the fact is still absent, it fails at once and gives the state of the run.
func waitOn(fail func(format string, args ...any), w e2eWaiting) {
	before, _ := runRecords(w.runs)

	ticker := time.NewTicker(e2ePoll)
	defer ticker.Stop()

	waited := w.window()

	guard := time.NewTimer(waited)
	defer guard.Stop()

	made, windows := w.stepCount(), 1

	for {
		if w.found() {
			return
		}

		// The fact is read again after the end is seen, so a fact written by the last act of the run is not missed.
		if runsEndedSince(w.runs, before) {
			w.failAbsent(fail, waitEndedText+w.what+" is not there")

			return
		}

		select {
		case <-ticker.C:
		case <-w.ended:
			w.failAbsent(fail, "the run ended and "+w.what+" is not there")

			return
		case <-guard.C:
			now, next := w.stepCount(), w.window()
			if now > made && windows < e2eWindows && next > 0 {
				made, windows, waited = now, windows+1, waited+next
				guard.Reset(next)

				continue
			}

			fail("waited %s for %s%s", waited, w.what, w.stepText(now)+w.stateText())

			return
		}
	}
}

// waitEndedText starts the failure of a wait that sees every run of the script end.
const waitEndedText = "every run of the script ended and "

// e2eRunWait runs the wait of a script command. With "!" before the command, the script expects the wait to fail on the end of the run, with the status in the text; a wait that runs to its guard fails the script.
func e2eRunWait(ts *testscript.TestScript, neg bool, w e2eWaiting) {
	if !neg {
		waitOn(ts.Fatalf, w)

		return
	}

	var text string

	waitOn(func(format string, args ...any) { text = fmt.Sprintf(format, args...) }, w)

	if !strings.HasPrefix(text, waitEndedText) || !strings.Contains(text, "; beehest status: ") {
		ts.Fatalf("the wait for %s did not fail on the end of the run: %q", w.what, text)
	}

	ts.Logf("%s", text)
}

// window is the length of the next window of the guard: the bound, or less when the end of the wait is nearer.
func (w e2eWaiting) window() time.Duration {
	if w.end.IsZero() {
		return w.bound
	}

	return min(w.bound, time.Until(w.end))
}

// failAbsent fails the wait with the text and the state of the run, unless the fact is recorded by now.
func (w e2eWaiting) failAbsent(fail func(format string, args ...any), text string) {
	if !w.found() {
		fail("%s%s", text, w.stateText())
	}
}

func (w e2eWaiting) stepCount() int {
	if w.steps == nil {
		return 0
	}

	return w.steps()
}

func (w e2eWaiting) stepText(made int) string {
	if w.steps == nil {
		return ""
	}

	return fmt.Sprintf("; the run made %d steps", made)
}

func (w e2eWaiting) stateText() string {
	if w.state == nil {
		return ""
	}

	return "; " + w.state()
}

// e2eEndKey is the key of the script value that holds the time at which the script gives up its waits.
type e2eEndKey struct{}

// e2eEndShare is the share of the remaining time of the test that a script leaves. testscript stops a script when a tenth is left, so this leaves more.
const e2eEndShare = 5

// e2eStart is a time before each testscript.Run of the package.
var e2eStart = time.Now()

// e2eStopShare is the share of the time of the test that each wait leaves. testscript stops all scripts when a tenth of the time from its own start is left.
const e2eStopShare = 8

// e2eScriptEnd is the time at which a script that starts at now gives up its waits, in a test that started no sooner than start and ends at deadline.
// The share of the script alone ends after the stop of testscript for a script that starts late.
func e2eScriptEnd(start, now, deadline time.Time) time.Time {
	own := deadline.Add(-deadline.Sub(now) / e2eEndShare)
	latest := deadline.Add(-deadline.Sub(start) / e2eStopShare)

	if latest.Before(own) {
		return latest
	}

	return own
}

// e2eSetEnd keeps, for the waits of a script, a time before the end of the test, so a wait that hangs fails with its state.
func e2eSetEnd(env *testscript.Env, start time.Time) {
	// The T of a script of testscript.Run is its *testing.T in a wrapper, which has the deadline of the test.
	test, ok := env.T().(interface{ Deadline() (time.Time, bool) })
	if !ok {
		return
	}

	if end, limited := test.Deadline(); limited {
		env.Values[e2eEndKey{}] = e2eScriptEnd(start, time.Now(), end)
	}
}

// e2eEnd is the time at which the script gives up: near the end of the test, or after e2eWait when the test has no limit.
func e2eEnd(ts *testscript.TestScript) time.Time {
	if end, ok := ts.Value(e2eEndKey{}).(time.Time); ok {
		return end
	}

	return time.Now().Add(e2eWait)
}

// e2eWaitingFor is the wait of a script for a fact, which lasts until the script gives up: a slow host does not end it.
func e2eWaitingFor(ts *testscript.TestScript, what string, found func() bool) e2eWaiting {
	return e2eWaiting{what: what, found: found, runs: e2eRunsFolder(ts.Getenv("TMPDIR")), bound: time.Until(e2eEnd(ts)), state: func() string { return e2eStatusText(ts) }}
}

// e2eRunsFolder is the folder, below the temporary folder of a script, where a run or serve process records its pid.
func e2eRunsFolder(tmp string) string {
	return filepath.Join(tmp, "beehest-e2e-runs")
}

// e2eRecordRun records the pid of a run or serve process of a script, and ends the process when it cannot.
func e2eRecordRun(args []string) {
	if err := recordRun(os.TempDir(), args); err != nil {
		fmt.Fprintln(os.Stderr, "harness fault:", err)
		os.Exit(1)
	}
}

func recordRun(tmp string, args []string) error {
	if len(args) == 0 || (args[0] != "run" && args[0] != "serve") {
		return nil
	}

	folder := e2eRunsFolder(tmp)
	if err := os.MkdirAll(folder, e2eFolderMode); err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(folder, strconv.Itoa(os.Getpid())), nil, e2eFileMode)
}

// runRecords reads the records of the folder. It returns the names of the records whose process is gone, and whether a process of a record is left.
// A record that is no pid counts as a process that is left.
func runRecords(folder string) (gone map[string]bool, live bool) {
	gone = map[string]bool{}

	entries, err := os.ReadDir(folder)
	if err != nil {
		return gone, false
	}

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			live = true

			continue
		}

		gone[entry.Name()] = true
	}

	return gone, live
}

// runsEndedSince reports whether a process recorded after the records of before is gone and no process is left.
// A process that ended before the wait began is not the run that the wait is for, and a process that did not record yet is not seen.
func runsEndedSince(folder string, before map[string]bool) bool {
	gone, live := runRecords(folder)
	if live {
		return false
	}

	for name := range gone {
		if !before[name] {
			return true
		}
	}

	return false
}

// e2eStatus runs beehest status in the environment of the script and returns its output.
func e2eStatus(ts *testscript.TestScript) (string, error) {
	var binary string

	for _, folder := range filepath.SplitList(ts.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(folder, "beehest")); err == nil {
			binary = filepath.Join(folder, "beehest")

			break
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), e2eWait)
	defer cancel()

	command := exec.CommandContext(ctx, binary, "status") //nolint:gosec // a test runs the beehest of its own PATH
	command.Env = []string{
		"BEEHEST_CONFIG=" + ts.Getenv("BEEHEST_CONFIG"), "BEEHEST_STATE_DIR=" + ts.Getenv("BEEHEST_STATE_DIR"), e2eDirVariable + "=" + ts.Getenv(e2eDirVariable),
		"PATH=" + ts.Getenv("PATH"), "HOME=" + ts.Getenv("HOME"),
	}

	if database := ts.Getenv(e2eDatabaseVariable); database != "" {
		command.Env = append(command.Env, e2eDatabaseVariable+"="+database)
	}

	out, err := command.Output()

	return string(out), err
}

// e2eStatusText is the status of the run for a failure text.
func e2eStatusText(ts *testscript.TestScript) string {
	out, err := e2eStatus(ts)
	if err != nil {
		return "beehest status failed: " + err.Error()
	}

	return "beehest status: " + out
}

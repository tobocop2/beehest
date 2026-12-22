package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/tobocop2/beehest/internal/proc"
)

// fakeHoldArg makes the test binary act as a process of a step that does not end: "<fakeHoldArg> <folder>" waits until it is killed. The folder is the
// work folder of the script, so that cmdOldRun finds the process by its command line.
const fakeHoldArg = "--fake-opencode-hold"

// fakeHold never returns.
func fakeHold() {
	for {
		time.Sleep(time.Hour)
	}
}

// oldProcess is a process that a killed engine left: its id with its start time, and the loopback port that its arguments name, "" for none.
type oldProcess struct{ pid, started, port string }

// oldRunFile holds one line for each process that "oldrun live" found.
const oldRunFile = "oldrun.tsv"

// cmdOldRun is "oldrun recorded <n>", "oldrun live <servers> <n>" and "oldrun gone". "recorded" waits until the process file of the engine holds n rows, because
// the engine writes the row of a process just after its start, and a kill between the two leaves a process that no record names.
// It also kills what is left of the script when the script ends. "live" fails unless that many fake servers and n held processes of the script run, and records
// every process whose command line names the work folder. "gone" waits until no recorded process runs, no recorded port takes a connection and no other
// fake process of the script is left.
func cmdOldRun(ts *testscript.TestScript, neg bool, args []string) {
	switch {
	case neg:
		ts.Fatalf("oldrun takes no !")
	case len(args) == 2 && args[0] == "recorded":
		oldRunRecorded(ts, args[1])
	case len(args) == 3 && args[0] == "live":
		oldRunLive(ts, args[1], args[2])
	case len(args) == 1 && args[0] == "gone":
		oldRunGone(ts)
	default:
		ts.Fatalf("usage: oldrun recorded <n> | oldrun live <servers> <n> | oldrun gone")
	}
}

func oldRunRecorded(ts *testscript.TestScript, rows string) {
	ts.Defer(func() { killLeft(ts) })

	path := filepath.Join(ts.Getenv("BEEHEST_STATE_DIR"), "agents.pgid")

	e2eRunWait(ts, false, e2eWaitingFor(ts, rows+" recorded processes", func() bool {
		text, err := os.ReadFile(path) //nolint:gosec // G304: a test reads a file of the folder of its own script

		return err == nil && strconv.Itoa(strings.Count(string(text), "\n")) == rows
	}))
}

func oldRunLive(ts *testscript.TestScript, serving, held string) {
	lines := scriptProcesses(ts)
	if servers, holds := strconv.Itoa(countOf(lines, fakeServeArg)), strconv.Itoa(countOf(lines, fakeHoldArg)); servers != serving || holds != held {
		ts.Fatalf("oldrun: %s servers and %s held processes run, want %s and %s:\n%s", servers, holds, serving, held, strings.Join(lines, "\n"))
	}

	var text strings.Builder

	for _, line := range lines {
		old, found := oldProcessOf(line)
		if !found {
			continue
		}

		fmt.Fprintf(&text, "%s\t%s\t%s\n", old.pid, old.started, old.port)
	}

	ts.Logf("the killed engine left:\n%s", strings.Join(lines, "\n"))
	ts.Check(os.WriteFile(filepath.Join(ts.Getenv("WORK"), oldRunFile), []byte(text.String()), e2eFileMode))
}

func oldRunGone(ts *testscript.TestScript) {
	var olds []oldProcess

	for line := range strings.Lines(ts.ReadFile(oldRunFile)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		olds = append(olds, oldProcess{pid: fields[0], started: fields[1], port: fields[2]})
	}

	if len(olds) == 0 {
		ts.Fatalf("oldrun: no old process is recorded")
	}

	wait := e2eWaitingFor(ts, "the end of every old process", func() bool {
		lines := scriptProcesses(ts)

		return !slices.ContainsFunc(olds, oldProcess.left) && countOf(lines, fakeServeArg)+countOf(lines, fakeHoldArg) == 0
	})
	wait.state = func() string { return leftText(olds, scriptProcesses(ts)) }

	e2eRunWait(ts, false, wait)
}

// leftText names each old process that is left and each process of the script that runs.
func leftText(olds []oldProcess, lines []string) string {
	left := slices.DeleteFunc(slices.Clone(olds), func(old oldProcess) bool { return !old.left() })

	return fmt.Sprintf("old processes left (pid, start time, port): %q; processes of the script:\n%s", left, strings.Join(lines, "\n"))
}

// scriptProcesses returns "<pid> <command line>" of each process whose command line names the work folder of the script.
func scriptProcesses(ts *testscript.TestScript) []string {
	out, err := exec.CommandContext(context.Background(), "ps", "-axwwo", "pid=,command=").Output()
	ts.Check(err)

	return slices.DeleteFunc(strings.Split(string(out), "\n"), func(line string) bool { return !namesFolder(line, ts.Getenv("WORK")) })
}

// namesFolder reports whether the command line names the folder or a path in it. The folder of one script can be the start of the name of the folder of another
// script that runs beside it, which does not count.
func namesFolder(line, folder string) bool {
	return strings.Contains(line+" ", folder+" ") || strings.Contains(line, folder+"/")
}

// countOf counts the lines whose program is the test binary with the argument arg first. A wrapper of a sandbox that carries the argument further on does not count.
func countOf(lines []string, arg string) int {
	count := 0

	for _, line := range lines {
		if fields := strings.Fields(line); len(fields) > 2 && fields[2] == arg {
			count++
		}
	}

	return count
}

// oldProcessOf reads a line of scriptProcesses, and reports false for a process that has ended since.
func oldProcessOf(line string) (oldProcess, bool) {
	fields := strings.Fields(line)
	old := oldProcess{pid: fields[0], started: startedAt(fields[0])}

	if at := slices.Index(fields, "--port"); at >= 0 && at+1 < len(fields) {
		old.port = fields[at+1]
	}

	return old, old.started != ""
}

// startedAt returns the start time of the process, or "" when it does not run.
func startedAt(pid string) string {
	id, err := strconv.Atoi(pid)
	if err != nil {
		return ""
	}

	started, err := proc.StartTime(context.Background(), id)
	if err != nil {
		return ""
	}

	return started
}

// left reports whether the process still runs or its port still takes a connection.
func (o oldProcess) left() bool {
	if startedAt(o.pid) == o.started {
		return true
	}

	if o.port == "" {
		return false
	}

	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "tcp", "127.0.0.1:"+o.port)
	if err != nil {
		return false
	}

	_ = conn.Close()

	return true
}

// killLeft kills every process of the script that still runs, so a script that fails at any later line leaves nothing on the machine.
func killLeft(ts *testscript.TestScript) {
	for _, line := range scriptProcesses(ts) {
		if old, found := oldProcessOf(line); found {
			killOld(old)
		}
	}
}

// killOld kills the process when it is still the recorded one.
func killOld(old oldProcess) {
	if id, err := strconv.Atoi(old.pid); err == nil && startedAt(old.pid) == old.started {
		_ = syscall.Kill(id, syscall.SIGKILL) //nolint:errcheck // ESRCH means the process ended by itself
	}
}

//go:build linux

package proc_test

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// scopeFakes holds a fake systemd-run that logs its arguments and runs the command after "--", and a fake systemctl that logs its arguments.
type scopeFakes struct {
	run, ctl, runLog, ctlLog, dir string
}

func newScopeFakes(t *testing.T) scopeFakes {
	t.Helper()

	dir := t.TempDir()
	fakes := scopeFakes{dir: dir, run: filepath.Join(dir, "systemd-run"), ctl: filepath.Join(dir, "systemctl"), runLog: filepath.Join(dir, "run.log"), ctlLog: filepath.Join(dir, "ctl.log")}

	runScript := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n", fakes.runLog)
	require.NoError(t, exectest.Write(fakes.run, runScript))
	require.NoError(t, exectest.Write(fakes.ctl, fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\n", fakes.ctlLog)))

	return fakes
}

// runner returns r with the fake tools of f and a unit prefix that only this test uses.
func (f scopeFakes) runner(r proc.ExecRunner) proc.ExecRunner {
	r.Dir = f.dir

	return proc.WithScopeTools(r, f.run, f.ctl, "p2b-fake-")
}

// lines returns the lines of a log, or none when the fake never ran.
func lines(t *testing.T, path string) []string {
	t.Helper()

	data, err := os.ReadFile(path) //nolint:gosec // a path the test made
	if os.IsNotExist(err) {
		return nil
	}

	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// scopeUnit returns the unit name that the fake systemd-run got for the step.
func (f scopeFakes) scopeUnit(t *testing.T) string {
	t.Helper()

	found := regexp.MustCompile(`--unit=(\S+)`).FindStringSubmatch(strings.Join(lines(t, f.runLog), "\n"))
	require.Len(t, found, 2, "the step did not start in a scope")

	return found[1]
}

// cancelWhenStepRuns calls cancel once the fake systemd-run logs the run of the step. The probe line holds no unit, so the cancel never lands in the probe.
func (f scopeFakes) cancelWhenStepRuns(cancel context.CancelFunc) {
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(f.runLog); err == nil && strings.Contains(string(data), "--unit=") {
				break
			}

			time.Sleep(20 * time.Millisecond)
		}

		cancel()
	}()
}

// killLine is the call that stops the scope of a unit.
func killLine(unit string) string {
	return "--user kill --kill-whom=all --signal=SIGKILL " + unit + ".scope"
}

func TestExecRunner_AReapedStepWithNoCapStartsItsScopeWithNoTaskLimit(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(t.Context(), []string{"-c", "echo ran"})

	require.NoError(t, done.SetupErr)
	assert.Equal(t, "ran\n", done.Stdout)

	calls := strings.Join(lines(t, fakes.runLog), "\n")
	assert.Contains(t, calls, "--user --scope --collect --quiet --unit=p2b-fake-")
	assert.NotContains(t, calls, "TasksMax", "a step with no cap sets no task limit, also not in the probe")
}

func TestExecRunner_AReapedStepStopsItsScopeWhenItExits(t *testing.T) {
	t.Parallel()

	for name, limit := range map[string]int{"capped": 5, "uncapped": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fakes := newScopeFakes(t)
			done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true, MaxNewProcesses: limit}).Run(t.Context(), []string{"-c", "exit 3"})

			require.NoError(t, done.SetupErr)
			assert.Equal(t, 3, done.ExitCode)
			assert.Equal(t, []string{killLine(fakes.scopeUnit(t))}, lines(t, fakes.ctlLog))
		})
	}
}

func TestExecRunner_TheStartOfAReapedJobIsNotedWithTheNameOfItsScope(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)

	var noted []string

	ctx := proc.WithStarted(t.Context(), func(_ int, scope string) { noted = append(noted, scope) })
	done := fakes.runner(proc.ExecRunner{Binary: "true", Reap: true, Job: true}).Run(ctx, nil)

	require.NoError(t, done.SetupErr)
	require.Zero(t, done.ExitCode, done.Stderr)
	assert.Equal(t, []string{fakes.scopeUnit(t)}, noted)
}

// lateDeadline is a context that reports an exceeded deadline once its parent is canceled, so a test picks the moment of the deadline.
type lateDeadline struct{ context.Context }

func (d lateDeadline) Err() error {
	if d.Context.Err() != nil {
		return context.DeadlineExceeded
	}

	return nil
}

func TestExecRunner_AReapedStepStopsItsScopeAfterATimeout(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	running, cancel := context.WithCancel(t.Context())
	fakes.cancelWhenStepRuns(cancel)

	done := fakes.runner(proc.ExecRunner{Binary: "sleep", Reap: true}).Run(lateDeadline{running}, []string{"30"})

	assert.Equal(t, 124, done.ExitCode)
	assert.True(t, done.TimedOut)
	assert.Contains(t, lines(t, fakes.ctlLog), killLine(fakes.scopeUnit(t)))
}

func TestExecRunner_AReapedStepStopsItsScopeAfterACancel(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	running, cancel := context.WithCancel(t.Context())
	fakes.cancelWhenStepRuns(cancel)

	done := fakes.runner(proc.ExecRunner{Binary: "sleep", Reap: true}).Run(running, []string{"5"})

	assert.Equal(t, 130, done.ExitCode)
	assert.Contains(t, lines(t, fakes.ctlLog), killLine(fakes.scopeUnit(t)))
}

func TestExecRunner_ACappedStepWithReapOffDoesNotStopItsScopeAfterAnExit(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	done := fakes.runner(proc.ExecRunner{Binary: "sh", MaxNewProcesses: 5}).Run(t.Context(), []string{"-c", "exit 3"})

	require.NoError(t, done.SetupErr)
	assert.Equal(t, 3, done.ExitCode)
	assert.Contains(t, strings.Join(lines(t, fakes.runLog), "\n"), "-p TasksMax=6 --", "the step keeps its scope for the cap")
	assert.Empty(t, lines(t, fakes.ctlLog), "no stop of the scope after a normal exit")
}

func TestExecRunner_AStepWithReapOffAndNoCapRunsOutsideAScope(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	done := fakes.runner(proc.ExecRunner{Binary: "sh"}).Run(t.Context(), []string{"-c", "echo plain"})

	assert.Equal(t, "plain\n", done.Stdout)
	assert.Empty(t, lines(t, fakes.runLog), "systemd-run is not called")
	assert.Empty(t, lines(t, fakes.ctlLog))
}

func TestExecRunner_AReapedStepThatCannotStartItsScopeFailsAndNamesTheFixes(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/4242")

	marker := filepath.Join(t.TempDir(), "ran")
	broken := brokenScope(t)
	broken.MaxNewProcesses = 0
	broken.Reap = true
	done := broken.Run(t.Context(), []string{"-c", "touch " + marker})

	assert.Equal(t, proc.ExitCapFailed, done.ExitCode)
	require.ErrorContains(t, done.SetupErr, "to stop the processes that it leaves behind")
	require.ErrorContains(t, done.SetupErr, "loginctl enable-linger")
	require.ErrorContains(t, done.SetupErr, "set agents.reap_leftovers = False")
	assert.NotContains(t, done.SetupErr.Error(), "max_new_processes")
	assert.NoFileExists(t, marker, "a step whose scope cannot start does not run")
}

func TestExecRunner_AReapedStepWithNoRuntimeDirNamesTheDirAndTheSetting(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")

	broken := brokenScope(t)
	broken.MaxNewProcesses = 0
	broken.Reap = true
	done := broken.Run(t.Context(), []string{"-c", "true"})

	require.ErrorContains(t, done.SetupErr, "XDG_RUNTIME_DIR is not set")
	require.ErrorContains(t, done.SetupErr, "set agents.reap_leftovers = False")
}

func TestExecRunner_AReapedStepWhoseBinaryIsMissingReadsAsNotFound(t *testing.T) {
	t.Parallel()

	done := proc.ExecRunner{Binary: "beehest-no-such-binary", Reap: true}.Run(t.Context(), nil)

	assert.Equal(t, 127, done.ExitCode)
	assert.Contains(t, done.Stderr, "command not found")
}

// leaveChildScript starts a child in a new session that holds mark, waits until the child has written its file, prints "up" and exits.
func leaveChildScript(file, mark string) string {
	return fmt.Sprintf("setsid sh -c 'echo started > %s; sleep 60; : %s' </dev/null >/dev/null 2>&1 &\nwhile [ ! -s %s ]; do sleep 0.05; done\necho up", file, mark, file)
}

func TestExecRunner_AReapedStepThatLeavesAChildInANewSessionLeavesNoProcess(t *testing.T) {
	t.Parallel()
	requireCap(t)

	for name, limit := range map[string]int{"capped": 10, "uncapped": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			mark := uniqueMark(t)
			t.Cleanup(func() { stopMarked(t, mark) })

			runner := proc.ExecRunner{Binary: "sh", Dir: t.TempDir(), Timeout: time.Minute, MaxNewProcesses: limit, Reap: true}
			done := runner.Run(t.Context(), []string{"-c", leaveChildScript(filepath.Join(t.TempDir(), "child"), mark)})

			require.NoError(t, done.SetupErr)
			require.Equal(t, "up\n", done.Stdout, "the child started before the step ended")
			require.Eventually(t, func() bool { return len(markedPids(t.Context(), mark)) == 0 }, 10*time.Second, 100*time.Millisecond,
				"a child in its own session is still alive after the step")
		})
	}
}

func TestExecRunner_ACappedStepWithReapOffLeavesAChildInANewSessionAlive(t *testing.T) {
	t.Parallel()
	requireCap(t)

	mark := uniqueMark(t)
	t.Cleanup(func() { stopMarked(t, mark) })

	runner := proc.ExecRunner{Binary: "sh", Dir: t.TempDir(), Timeout: time.Minute, MaxNewProcesses: 10}
	done := runner.Run(t.Context(), []string{"-c", leaveChildScript(filepath.Join(t.TempDir(), "child"), mark)})

	require.NoError(t, done.SetupErr)
	require.Equal(t, "up\n", done.Stdout)
	assert.NotEmpty(t, markedPids(t.Context(), mark), "with Reap off the step keeps today's behavior: the child lives")
}

func TestExecRunner_AReapedStepWhoseScopeStopFailsReportsTheFailure(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	require.NoError(t, exectest.Write(fakes.ctl, "#!/bin/sh\necho 'Failed to kill: Access denied' >&2\nexit 1\n"))

	done := proc.WithCgroupDir(fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}), t.TempDir()).Run(t.Context(), []string{"-c", "echo ran"})

	assert.Equal(t, 0, done.ExitCode, "the exit code is the one of the command")
	assert.Equal(t, "ran\n", done.Stdout)
	require.ErrorIs(t, done.SetupErr, proc.ErrScopeNotStopped)
	require.ErrorContains(t, done.SetupErr, "could not stop the systemd scope p2b-fake-")
	require.ErrorContains(t, done.SetupErr, "Access denied")
	require.ErrorContains(t, done.SetupErr, "the hard kill of the cgroup failed too")
}

func TestExecRunner_AReapedStepWhoseScopeIsAlreadyGoneReportsNoFailure(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	require.NoError(t, exectest.Write(fakes.ctl, "#!/bin/sh\necho 'Failed to kill unit x.scope: Unit x.scope not loaded.' >&2\nexit 1\n"))

	done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(t.Context(), []string{"-c", "echo ran"})

	require.NoError(t, done.SetupErr)
	assert.Equal(t, "ran\n", done.Stdout)
}

func TestExecRunner_AReapedStepWhoseScopeStopHangsIsBoundedReportedAndHardKilled(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	cgroups := t.TempDir()
	hang := fmt.Sprintf("#!/bin/sh\nfor unit; do :; done\nmkdir -p %[1]s/$unit\n: > %[1]s/$unit/cgroup.kill\nsleep 60\n", cgroups)
	require.NoError(t, exectest.Write(fakes.ctl, hang))

	start := time.Now()
	done := proc.WithCgroupDir(fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}), cgroups).Run(t.Context(), []string{"-c", "echo ran"})
	elapsed := time.Since(start)

	assert.Greater(t, elapsed, 9*time.Second, "the stop waits for the kill")
	assert.Less(t, elapsed, 15*time.Second, "the wait has a bound")
	require.ErrorContains(t, done.SetupErr, "no answer after 10s")
	require.ErrorContains(t, done.SetupErr, "the cgroup got a hard kill")

	assert.Equal(t, "1", cgroupKill(t, cgroups, fakes.scopeUnit(t)), "the hard kill wrote to cgroup.kill of the scope")
}

// cgroupKill returns the text in cgroup.kill of the scope of unit under dir.
func cgroupKill(t *testing.T, dir, unit string) string {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(dir, unit+".scope", "cgroup.kill")) //nolint:gosec // a path the test made
	require.NoError(t, err)

	return string(text)
}

// panicsAfter is a context whose Err panics once the marker file exists. The command writes the marker, so the run panics after the command started.
type panicsAfter struct {
	context.Context

	marker string
}

func (c panicsAfter) Err() error {
	if _, err := os.Stat(c.marker); err == nil {
		panic("the run of the step panics") //nolint:forbidigo // the test needs a step whose run panics; same reasoned nolint:forbidigo as guardnode_test.go
	}

	return c.Context.Err()
}

func TestExecRunner_AReapedStepStopsItsScopeWhenTheRunPanics(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	marker := filepath.Join(t.TempDir(), "ran")
	running := panicsAfter{Context: t.Context(), marker: marker}

	assert.Panics(t, func() {
		fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(running, []string{"-c", "touch " + marker + "; exit 1"})
	})

	assert.Equal(t, []string{killLine(fakes.scopeUnit(t))}, lines(t, fakes.ctlLog), "the scope is stopped although the run panicked")
}

func TestExecRunner_AReapedStepThatLeavesNothingBehindReportsNoStopFailure(t *testing.T) {
	t.Parallel()
	requireCap(t)

	done := proc.ExecRunner{Binary: "sh", Dir: t.TempDir(), Timeout: time.Minute, Reap: true}.Run(t.Context(), []string{"-c", "echo up"})

	require.NoError(t, done.SetupErr, "a scope that ended with its last process is no stop failure")
	assert.Equal(t, "up\n", done.Stdout)
}

func TestExecRunner_ACanceledStepWhoseScopeStopFailsStillKillsItsProcessGroup(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	require.NoError(t, exectest.Write(fakes.ctl, "#!/bin/sh\necho 'Failed to kill: Access denied' >&2\nexit 1\n"))

	running, cancel := context.WithCancel(t.Context())
	fakes.cancelWhenStepRuns(cancel)

	start := time.Now()
	done := proc.WithCgroupDir(fakes.runner(proc.ExecRunner{Binary: "sleep", MaxNewProcesses: 5}), t.TempDir()).Run(running, []string{"30"})

	assert.Equal(t, 130, done.ExitCode)
	assert.Less(t, time.Since(start), 10*time.Second, "the kill of the process group follows the failed stop")
}

func TestExecRunner_ACanceledStepWhoseScopeStopFailsKillsAGrandchildInItsProcessGroup(t *testing.T) {
	t.Parallel()

	mark := uniqueMark(t)
	t.Cleanup(func() { stopMarked(t, mark) })

	fakes := newScopeFakes(t)
	require.NoError(t, exectest.Write(fakes.ctl, "#!/bin/sh\necho 'Failed to kill: Access denied' >&2\nexit 1\n"))

	running, cancel := context.WithCancel(t.Context())

	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for len(markedPids(running, mark)) < 2 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}

		cancel()
	}()

	script := "sh -c 'sleep 60; : " + mark + "' & wait"
	done := proc.WithCgroupDir(fakes.runner(proc.ExecRunner{Binary: "sh", MaxNewProcesses: 5}), t.TempDir()).Run(running, []string{"-c", script})

	assert.Equal(t, 130, done.ExitCode)
	assert.Eventually(t, func() bool { return len(markedPids(t.Context(), mark)) == 0 }, 5*time.Second, 100*time.Millisecond,
		"a grandchild in the process group of the step is still alive: the group kill did not run after the failed stop")
}

func TestExecRunner_AReapedStepWithNoEnvironmentOfItsOwnPutsNoValueInTheArguments(t *testing.T) {
	t.Setenv("P2B_SECRET", "s3cr3t-of-the-engine")

	fakes := newScopeFakes(t)
	done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(t.Context(), []string{"-c", "echo \"$P2B_SECRET\""})

	require.NoError(t, done.SetupErr)
	assert.Equal(t, "s3cr3t-of-the-engine\n", done.Stdout, "the step inherits the environment")
	assert.NotContains(t, strings.Join(lines(t, fakes.runLog), "\n"), "s3cr3t-of-the-engine")
}

func TestExecRunner_AReapedStepGetsTheVariablesThatItAdds(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true, Env: []string{"P2B_ADDED=of-the-step"}}).Run(t.Context(), []string{"-c", "echo \"$P2B_ADDED\""})

	require.NoError(t, done.SetupErr)
	assert.Equal(t, "of-the-step\n", done.Stdout)
}

func TestExecRunner_AReapedStepKeepsTheInvocationIDOfTheEngine(t *testing.T) {
	for name, caller := range map[string]string{"one": "of-the-engine", "none": ""} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("INVOCATION_ID", caller)

			if caller == "" {
				require.NoError(t, os.Unsetenv("INVOCATION_ID"))
			}

			fakes := newScopeFakes(t)
			// systemd-run gives each scope an invocation ID of its own.
			require.NoError(t, exectest.Write(fakes.run, "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nINVOCATION_ID=of-the-scope exec \"$@\"\n"))

			done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(t.Context(), []string{"-c", "echo \"${INVOCATION_ID-unset}\""})

			require.NoError(t, done.SetupErr)
			assert.Equal(t, cmp.Or(caller, "unset")+"\n", done.Stdout)
		})
	}
}

// failingCtl makes the fake systemctl of f fail with no useful answer, after the shell lines in first. The last argument of the call is in $unit.
func (f scopeFakes) failingCtl(t *testing.T, first string) {
	t.Helper()

	script := "#!/bin/sh\nfor unit; do :; done\n" + first + "\necho 'Failed to kill unit: Connection timed out' >&2\nexit 1\n"
	require.NoError(t, exectest.Write(f.ctl, script))
}

// stoppedBy runs a reaped step under the fakes, with the folder of the user manager, and returns the failure of the stop of its scope.
func stoppedBy(t *testing.T, fakes scopeFakes, manager string) error {
	t.Helper()

	done := proc.WithCgroupDir(fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}), manager).Run(t.Context(), []string{"-c", "echo ran"})
	require.Equal(t, "ran\n", done.Stdout)

	return done.SetupErr
}

// managerFolder makes a folder that reads as the cgroup of a user manager.
func managerFolder(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup.procs"), nil, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "app.slice"), 0o700))

	return dir
}

func TestStopScope_AScopeThatIsGoneIsStopped(t *testing.T) {
	t.Parallel()
	requireCap(t)

	fakes := newScopeFakes(t)
	fakes.failingCtl(t, "")

	done := fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(t.Context(), []string{"-c", "echo ran"})

	require.NoError(t, done.SetupErr, "the cgroup of the real user manager holds no folder of the scope")
}

func TestStopScope_AScopeWithNoFolderBelowTheUserManagerIsStopped(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	fakes.failingCtl(t, "")

	require.NoError(t, stoppedBy(t, fakes, managerFolder(t)))
}

func TestStopScope_AFolderThatIsNoUserManagerStaysAFailure(t *testing.T) {
	t.Parallel()

	for name, manager := range map[string]string{"not there": filepath.Join(t.TempDir(), "no-such"), "not a cgroup": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fakes := newScopeFakes(t)
			fakes.failingCtl(t, "")

			err := stoppedBy(t, fakes, manager)

			require.ErrorContains(t, err, "Connection timed out")
			require.ErrorContains(t, err, "the hard kill of the cgroup failed too: stat "+filepath.Join(manager, "cgroup.procs"))
		})
	}
}

func TestStopScope_AScopeInAnotherSliceGetsTheHardKill(t *testing.T) {
	t.Parallel()

	manager := managerFolder(t)
	fakes := newScopeFakes(t)
	fakes.failingCtl(t, fmt.Sprintf("mkdir -p %[1]s/other.slice/$unit\n: > %[1]s/other.slice/$unit/cgroup.kill", manager))

	require.ErrorContains(t, stoppedBy(t, fakes, manager), "the cgroup got a hard kill")
	assert.Equal(t, "1", cgroupKill(t, filepath.Join(manager, "other.slice"), fakes.scopeUnit(t)))
}

func TestStopScope_AScopeThatTakesNoHardKillStaysAFailure(t *testing.T) {
	t.Parallel()

	manager := managerFolder(t)
	fakes := newScopeFakes(t)
	fakes.failingCtl(t, fmt.Sprintf("mkdir -p %s/app.slice/$unit", manager))

	require.ErrorContains(t, stoppedBy(t, fakes, manager), "the hard kill of the cgroup failed too: open ")
}

func TestStopScope_AFolderThatCannotBeReadStaysAFailure(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}

	manager := managerFolder(t)
	closed := filepath.Join(manager, "closed.slice")
	require.NoError(t, os.Mkdir(closed, 0o000))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(closed, 0o700)) })

	fakes := newScopeFakes(t)
	fakes.failingCtl(t, "")

	require.ErrorContains(t, stoppedBy(t, fakes, manager), "permission denied")
}

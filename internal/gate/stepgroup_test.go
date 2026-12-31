package gate_test

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// leaderPrelude makes a fake `timeout` the leader of its own group, as `timeout` is. The script removes its marker variable at once, so a second fake that this one starts (the step limit under the run limit)
// leads its own group too. The perl line is the setpgid(0, 0) call that a shell script cannot make.
const leaderPrelude = `#!/bin/sh
if [ -z "$FAKE_TIMEOUT_LEADER" ]; then
	FAKE_TIMEOUT_LEADER=1 exec perl -e 'setpgrp(0, 0); exec @ARGV' "$0" "$@"
fi
unset FAKE_TIMEOUT_LEADER
`

// exit124Timeout models a `timeout` that sends TERM to its child only, does not wait for the child, and exits 124. A child that ignores TERM survives it.
const exit124Timeout = leaderPrelude + `case "$1" in
--kill-after=*) shift ;;
esac
limit=$1
shift
"$@" &
c=$!
sleep "$limit"
kill -s TERM "$c" 2>/dev/null
exit 124
`

// childOnlyTimeout models a `timeout` that sends TERM and then KILL to its child only, never to the group, and gives the status of the child.
const childOnlyTimeout = leaderPrelude + `grace=0
case "$1" in
--kill-after=*) grace=${1#--kill-after=}; shift ;;
esac
limit=$1
shift
"$@" &
c=$!
( sleep "$limit"; kill -s TERM "$c" 2>/dev/null; if [ "$grace" -gt 0 ]; then sleep "$grace"; kill -s KILL "$c" 2>/dev/null; fi ) >/dev/null 2>&1 &
w=$!
wait "$c"
rc=$?
kill "$w" 2>/dev/null
exit "$rc"
`

// passThroughTimeout models a `timeout` that leaves the signal handling of its parent alone and then execs the command, as uutils `timeout` 0.10 and later does
// for INT and QUIT. GNU `timeout` and uutils `timeout` before 0.10 install handlers, so their child gets the default handling again.
const passThroughTimeout = leaderPrelude + `case "$1" in
--kill-after=*) shift ;;
esac
shift
exec "$@"
`

// resettingTimeout models a `timeout` that gives its child the default handling of INT and QUIT, as GNU `timeout` and uutils `timeout` before 0.10 do.
const resettingTimeout = leaderPrelude + `case "$1" in
--kill-after=*) shift ;;
esac
shift
exec perl -e '$SIG{INT} = "DEFAULT"; $SIG{QUIT} = "DEFAULT"; exec @ARGV' "$@"
`

// oldEnv models an `env` that does not know --default-signal (GNU before 8.31, uutils before 0.6, busybox, BSD, macOS): it refuses the option with status 125.
const oldEnv = `#!/bin/sh
case "$1" in
--default-signal*) echo "env: unrecognized option '$1'" >&2; exit 125 ;;
esac
exec /usr/bin/env "$@"
`

// noPerl models a host with no perl: it starts nothing.
const noPerl = `#!/bin/sh
exit 127
`

// siteChildOfKilledStep is the base sleep argument of one test that counts sleepers.
const siteChildOfKilledStep = "4301.01"

// siteGrandchildOfKilledStep is the base sleep argument of one test that counts sleepers.
const siteGrandchildOfKilledStep = "4302.01"

// siteChildWithGrandchild is the base sleep argument of one test that counts sleepers.
const siteChildWithGrandchild = "4303.01"

// siteBackgroundChildInTime is the base sleep argument of one test that counts sleepers.
const siteBackgroundChildInTime = "4304.01"

// siteChildAfterStatus124 is the base sleep argument of one test that counts sleepers.
const siteChildAfterStatus124 = "4305.01"

// siteChildUnderRunLimit is the base sleep argument of one test that counts sleepers.
const siteChildUnderRunLimit = "4306.01"

// siteKilledStepLog is the base sleep argument of one test that counts sleepers.
const siteKilledStepLog = "4307.01"

// outsideSleepers makes one `sleep` command for the base argument of each site. It is the one list of bases: TestMain starts each command, and the guard test reads the argument of each.
func outsideSleepers(ctx context.Context) []*exec.Cmd {
	return []*exec.Cmd{
		exec.CommandContext(ctx, "sleep", siteChildOfKilledStep),
		exec.CommandContext(ctx, "sleep", siteGrandchildOfKilledStep),
		exec.CommandContext(ctx, "sleep", siteChildWithGrandchild),
		exec.CommandContext(ctx, "sleep", siteBackgroundChildInTime),
		exec.CommandContext(ctx, "sleep", siteChildAfterStatus124),
		exec.CommandContext(ctx, "sleep", siteChildUnderRunLimit),
		exec.CommandContext(ctx, "sleep", siteKilledStepLog),
	}
}

// uniqueArg is a sleep argument that no other test run on the host uses: the base and the digits of a random number. The counter matches the command line
// of every process on the host, so a fixed argument also counts the sleeper of a gate that runs at the same time.
func uniqueArg(t *testing.T, base string) string {
	t.Helper()

	n, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)

	return base + n.String()
}

// TestMain keeps an outside sleeper alive on the base argument of each site for the whole run. A test that sleeps on a bare base counts that sleeper and fails.
// Each sleeper ends before TestMain returns.
func TestMain(m *testing.M) {
	ctx, stop := context.WithCancel(context.Background())
	sleepers := outsideSleepers(ctx)

	for _, sleeper := range sleepers {
		if err := sleeper.Start(); err != nil {
			break
		}
	}

	m.Run()
	stop()

	for _, sleeper := range sleepers {
		// The stop killed each one that started. One that did not start returns at once.
		_ = sleeper.Wait() //nolint:errcheck // a killed sleeper gives an error, and that is the wanted end
	}
}

// sleepersOf lists the pids of the processes whose command line is exactly `sleep <arg>`.
func sleepersOf(t *testing.T, arg string) []int {
	t.Helper()

	out, err := exec.CommandContext(context.Background(), "ps", "-axo", "pid=,command=").Output()
	require.NoError(t, err)

	var pids []int

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[1] == "sleep" && fields[2] == arg {
			pid, convErr := strconv.Atoi(fields[0])
			require.NoError(t, convErr)

			pids = append(pids, pid)
		}
	}

	return pids
}

// killSleepers stops each process of `sleep <arg>` when the test ends, so a failed test leaves no sleeper behind.
func killSleepers(t *testing.T, arg string) {
	t.Helper()

	t.Cleanup(func() {
		for _, pid := range sleepersOf(t, arg) {
			if proc, err := os.FindProcess(pid); err == nil {
				if killErr := proc.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
					t.Errorf("stop sleeper %d: %v", pid, killErr)
				}
			}
		}
	})
}

// requireCounterSeesASleeper is the positive control: the counter finds a sleeper that the test starts itself.
// The test context stops the sleeper when the test ends. Tests that run in parallel start the same sleeper, so the control wants at least one.
func requireCounterSeesASleeper(t *testing.T) {
	t.Helper()

	sleeper := exec.CommandContext(t.Context(), "sleep", "4399.01")
	require.NoError(t, sleeper.Start())
	// The end of the test context kills it before this wait.
	t.Cleanup(func() { _ = sleeper.Wait() }) //nolint:errcheck // a killed sleeper gives an error, and that is the wanted end

	require.Eventually(t, func() bool { return len(sleepersOf(t, "4399.01")) >= 1 }, 5*time.Second, 50*time.Millisecond, "the counter must see a sleeper that runs")
}

// timedStepProject is a host gate with a step that has a one second timeout, then a step that records that it ran.
func timedStepProject(step string) model.Project {
	project := hostProject()
	project.Gate = ""
	project.GateSteps = []model.GateSpec{{Name: "one", Command: step, Timeout: time.Second}, {Name: "two", Command: `touch "$HOME/gate-ran"`}}

	return project
}

// fakeTimeoutDir is a folder with the script as the program `timeout`.
func fakeTimeoutDir(t *testing.T, script string) string {
	t.Helper()

	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl on this machine")
	}

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "timeout"), script))

	return dir
}

// childOnlyTimeoutDir is a folder with the child-only model timeout under the name `timeout`.
func childOnlyTimeoutDir(t *testing.T) string {
	t.Helper()

	return fakeTimeoutDir(t, childOnlyTimeout)
}

// requireTimeout skips the test on a machine with no `timeout` program.
func requireTimeout(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("no timeout binary on this machine")
	}
}

func TestHostCommand_AKilledStepLeavesNoChildAliveWhenTimeoutOnlyKillsTheChild(t *testing.T) {
	t.Parallel()

	arg := uniqueArg(t, siteChildOfKilledStep)

	requireCounterSeesASleeper(t)
	killSleepers(t, arg)

	code, _, ran, out := runProjectCommandOn(t, timedStepProject("trap '' TERM; sleep "+arg), []string{childOnlyTimeoutDir(t)}, "SHIM_HEAD="+headA)

	assert.Equal(t, 1, code, "the failed step fails the job")
	assert.True(t, ran, "the later step still runs")
	assert.Contains(t, out, "beehest-gate-step one rc=137\n")
	assert.Empty(t, sleepersOf(t, arg), "the child of the killed step is gone")
}

func TestHostCommand_EverySleeperSiteHasAnOutsideSleeperAlive(t *testing.T) {
	t.Parallel()

	for _, sleeper := range outsideSleepers(t.Context()) {
		base := sleeper.Args[1]

		assert.NotEmpty(t, sleepersOf(t, base), "an outside sleeper runs on %s", base)
		assert.NotEqual(t, base, uniqueArg(t, base), "the argument of a test is not the bare base")
	}
}

func TestHostCommand_AKilledStepLeavesNoGrandchildAliveWhenTimeoutOnlyKillsTheChild(t *testing.T) {
	t.Parallel()

	grandchild, child := uniqueArg(t, siteGrandchildOfKilledStep), uniqueArg(t, siteChildWithGrandchild)

	requireCounterSeesASleeper(t)
	killSleepers(t, grandchild)
	killSleepers(t, child)

	code, _, ran, out := runProjectCommandOn(t, timedStepProject("trap '' TERM; ("+"sleep "+grandchild+" &); sleep "+child), []string{childOnlyTimeoutDir(t)}, "SHIM_HEAD="+headA)

	assert.Equal(t, 1, code, "the failed step fails the job")
	assert.True(t, ran, "the later step still runs")
	assert.Contains(t, out, "beehest-gate-step one rc=137\n")
	assert.Empty(t, sleepersOf(t, grandchild), "the grandchild of the killed step is gone")
	assert.Empty(t, sleepersOf(t, child), "the child of the killed step is gone")
}

func TestHostCommand_AStepThatEndsInTimeKeepsItsBackgroundChild(t *testing.T) {
	t.Parallel()

	requireTimeout(t)

	arg := uniqueArg(t, siteBackgroundChildInTime)

	killSleepers(t, arg)

	code, _, ran, out := runProjectCommandOn(t, timedStepProject("sleep "+arg+" & echo started"), nil, "SHIM_HEAD="+headA)

	assert.Equal(t, 0, code)
	assert.True(t, ran)
	assert.Contains(t, out, "beehest-gate-step one rc=0\n")
	assert.Len(t, sleepersOf(t, arg), 1, "a step that ends in time is not killed, so its background child stays")
}

func TestHostCommand_AStepThatTimeoutEndedWithStatus124LeavesNoChildAlive(t *testing.T) {
	t.Parallel()

	arg := uniqueArg(t, siteChildAfterStatus124)

	requireCounterSeesASleeper(t)
	killSleepers(t, arg)

	code, _, ran, out := runProjectCommandOn(t, timedStepProject("trap '' TERM; sleep "+arg), []string{fakeTimeoutDir(t, exit124Timeout)}, "SHIM_HEAD="+headA)

	assert.Equal(t, 1, code, "the failed step fails the job")
	assert.True(t, ran, "the later step still runs")
	assert.Contains(t, out, "beehest-gate-step one rc=124\n")
	assert.Empty(t, sleepersOf(t, arg), "the child that survived the TERM of timeout is gone")
}

func TestHostCommand_TheRunLimitOfTheHostStopsTheStepWhenTimeoutOnlySignalsItsChild(t *testing.T) {
	t.Parallel()

	arg := uniqueArg(t, siteChildUnderRunLimit)

	requireCounterSeesASleeper(t)
	killSleepers(t, arg)

	project := timedStepProject("sleep " + arg)
	project.GateSteps[0].Timeout = 30 * time.Second
	project.Host = &model.HostConfig{MaxRun: time.Second}

	_, _, ran, _ := runProjectCommandOn(t, project, []string{childOnlyTimeoutDir(t)}, "SHIM_HEAD="+headA)

	assert.True(t, ran, "the later step still runs")
	assert.Empty(t, sleepersOf(t, arg), "the run limit stopped the step, which has 30 seconds left")
}

func TestHostCommand_AKilledStepLogsNoErrorWhenTimeoutAlreadyKilledTheGroup(t *testing.T) {
	t.Parallel()

	requireTimeout(t)

	arg := uniqueArg(t, siteKilledStepLog)

	killSleepers(t, arg)

	_, _, _, out := runProjectCommandOn(t, timedStepProject("trap '' TERM; sleep "+arg), nil, "SHIM_HEAD="+headA)

	assert.Contains(t, out, "beehest-gate-step one rc=137\n")
	assert.NotContains(t, out, "No such process")
	assert.Empty(t, sleepersOf(t, arg), "the group of the killed step is gone")
}

func TestHostCommand_AStepWithATimeoutReadsTheStdinOfTheJob(t *testing.T) {
	t.Parallel()

	requireTimeout(t)

	_, _, _, out := runProjectCommandWithInput(t, timedStepProject("cat"), nil, "from the job\n", "SHIM_HEAD="+headA)

	assert.Contains(t, out, "from the job\n")
	assert.Contains(t, out, "beehest-gate-step one rc=0\n")
}

// stepStatusOfSignal is the status that a step gets when a signal ends it: 128 plus the number of the signal.
func stepStatusOfSignal(signal string) string {
	if signal == "INT" {
		return "130"
	}

	return "131"
}

// livedOn is what the step of signaledStepProject prints when the signal did not end it. The command holds it in two parts, because bash prints the command
// that a signal ended.
const livedOn = "lived-on"

// signaledStepProject is a host gate with a step that sends itself the signal, and prints livedOn when it lives on. Perl gets the signal, because bash
// ignores QUIT whatever handling it inherits. The step has a timeout that a slow machine does not reach.
func signaledStepProject(t *testing.T, signal string) model.Project {
	t.Helper()

	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl on this machine")
	}

	project := timedStepProject("perl -e 'kill shift, $$; print \"lived\", \"-on\"' " + signal)
	project.GateSteps[0].Timeout = time.Minute

	return project
}

// stepShells gives a folder for dash and for bash, in which the shell has the name sh, and "system" for the sh of this machine. A step runs under the first
// sh on the PATH.
func stepShells(t *testing.T) map[string]string {
	t.Helper()

	shells := map[string]string{"system": t.TempDir()}

	for _, name := range []string{"dash", "bash"} {
		if path, err := exec.LookPath(name); err == nil {
			shells[name] = t.TempDir()
			require.NoError(t, os.Symlink(path, filepath.Join(shells[name], "sh")))
		}
	}

	return shells
}

// assertEachSignalEndsTheStep runs a timed step that signals itself, for each signal and shell, with the folders of dirs on the PATH and the words of caller
// before the shell of the job.
func assertEachSignalEndsTheStep(t *testing.T, caller, dirs []string) {
	t.Helper()
	gate.RequireFlock(t)

	for _, signal := range []string{"INT", "QUIT"} {
		for shell, shellDir := range stepShells(t) {
			t.Run(signal+"/"+shell, func(t *testing.T) {
				t.Parallel()

				_, _, _, out := runProjectCommandAs(t, caller, signaledStepProject(t, signal), append([]string{shellDir}, dirs...), "", "SHIM_HEAD="+headA)

				assert.NotContains(t, out, livedOn, "the step dies of the signal, as it does with no timeout")
				assert.Contains(t, out, "beehest-gate-step one rc="+stepStatusOfSignal(signal)+"\n", "the step ran and the signal ended it")
			})
		}
	}
}

func TestHostCommand_AStepWithATimeoutKeepsTheDefaultHandlingOfInterruptAndQuit(t *testing.T) {
	t.Parallel()

	requireTimeout(t)

	lacking := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(lacking, "env"), oldEnv))

	keeps := fakeTimeoutDir(t, passThroughTimeout)
	folders := map[string][]string{
		"system env/system timeout":                                    nil,
		"system env/timeout that keeps ignored signals":                {keeps},
		"env that lacks the option/system timeout":                     {lacking},
		"env that lacks the option/timeout that keeps ignored signals": {lacking, keeps},
	}
	// The second caller ignores INT and QUIT, as a program that runs in the background of a shell does.
	callers := map[string][]string{"default caller": nil, "caller that ignores the signals": {"perl", "-e", `$SIG{INT} = $SIG{QUIT} = "IGNORE"; exec @ARGV`}}

	for name, dirs := range folders {
		for callerName, caller := range callers {
			t.Run(name+"/"+callerName, func(t *testing.T) {
				t.Parallel()

				assertEachSignalEndsTheStep(t, caller, dirs)
			})
		}
	}
}

func TestHostCommand_AStepWithATimeoutNeedsNoPerlWhereEnvHasTheOption(t *testing.T) {
	t.Parallel()

	if exec.CommandContext(t.Context(), "env", "--default-signal=INT,QUIT", "true").Run() != nil {
		t.Skip("the env of this machine has no --default-signal option")
	}

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "perl"), noPerl))
	// passThroughTimeout itself starts with perl, so this timeout is a plain shell script that keeps ignored signals.
	require.NoError(t, exectest.Write(filepath.Join(dir, "timeout"), "#!/bin/sh\nshift 2\nexec \"$@\"\n"))

	for shell, shellDir := range stepShells(t) {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			// The signal goes to the step's own shell, with no perl. bash ignores QUIT whatever it inherits, so the signal is INT.
			project := timedStepProject(`kill -s INT $$; echo lived""-on`)
			project.GateSteps[0].Timeout = time.Minute

			_, _, _, out := runProjectCommandOn(t, project, []string{shellDir, dir}, "SHIM_HEAD="+headA)

			assert.NotContains(t, out, livedOn)
			assert.Contains(t, out, "beehest-gate-step one rc=130\n")
		})
	}
}

func TestHostCommand_AStepWithATimeoutStillRunsOnAHostWithNeitherTheEnvOptionNorPerl(t *testing.T) {
	t.Parallel()

	requireTimeout(t)

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "env"), oldEnv))
	require.NoError(t, exectest.Write(filepath.Join(dir, "perl"), noPerl))

	for shell, shellDir := range stepShells(t) {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			_, _, _, out := runProjectCommandOn(t, timedStepProject("echo step-ran"), []string{shellDir, dir}, "SHIM_HEAD="+headA)

			assert.Contains(t, out, "step-ran\n")
			assert.Contains(t, out, "beehest-gate-step one rc=0\n")
		})
	}
}

// The timeout here resets the signals itself, so the step dies of them on an old env whatever starts the timeout.
func TestHostCommand_AStepWithATimeoutStillRunsOnAHostWhoseEnvLacksTheDefaultSignalOption(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "env"), oldEnv))

	first := []string{dir, fakeTimeoutDir(t, resettingTimeout)}

	for _, signal := range []string{"INT", "QUIT"} {
		for shell, shellDir := range stepShells(t) {
			t.Run(signal+"/"+shell, func(t *testing.T) {
				t.Parallel()

				_, _, _, out := runProjectCommandOn(t, signaledStepProject(t, signal), append([]string{shellDir}, first...), "SHIM_HEAD="+headA)

				assert.Contains(t, out, "beehest-gate-step one rc="+stepStatusOfSignal(signal)+"\n", "the step ran, and the signal ended it, with no env option to reset it")
				assert.NotContains(t, out, livedOn)
			})
		}
	}
}

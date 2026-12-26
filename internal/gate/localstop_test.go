package gate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// writerLoop writes to the file $f until something ends it.
const writerLoop = `while :; do echo x >> "$f"; sleep 0.05; done`

// stoppedSteps are the step commands of a gate that ends early. Each one writes to the file that $f names.
var stoppedSteps = map[string]string{
	"the_step_has_no_trap":      writerLoop,
	"the_step_ignores_TERM":     `trap '' TERM; ` + writerLoop,
	"a_child_ignores_TERM":      `sh -c 'trap "" TERM; f=$1; ` + writerLoop + `' sh "$f" & wait`,
	"a_child_writes_on_TERM":    `sh -c 'f=$1; trap "sleep 0.2; echo late >> \"$f\"; exit 0" TERM; ` + writerLoop + `' sh "$f" & wait`,
	"a_grandchild_ignores_TERM": `sh -c 'sh -c "trap \"\" TERM; f=\$1; while :; do echo x >> \"\$f\"; sleep 0.05; done" sh "$1" & wait' sh "$f" & wait`,
	// The process left behind is in a group of its own, which no kill of the step reaches. It must not hold the pipe of the wrap open.
	"a_process_left_in_another_group": `perl -e 'setpgrp(0, 0); sleep 20' </dev/null >/dev/null 2>&1 & ` + writerLoop,
}

// killShell runs a job as the engine does: in a process group of its own that gets KILL when the job ends early. It puts the id of the group in group.
func killShell(env []string, group *int) ProgramShell {
	return func(ctx context.Context, _, root, command string) (string, int) {
		cmd := exec.CommandContext(ctx, "sh", "-c", command) //nolint:gosec // the job text under test
		cmd.Dir, cmd.Env = root, env
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.WaitDelay = time.Second
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

		var out strings.Builder

		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Start()
		if err == nil {
			*group = cmd.Process.Pid
			err = cmd.Wait()
		}

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if exit.ExitCode() < 0 {
				return out.String(), 128 + int(syscall.SIGKILL)
			}

			return out.String(), exit.ExitCode()
		}

		return out.String(), 0
	}
}

// runStopped runs a gate with a gate_program whose one step runs command with a timeout, with the programs of path first on the PATH. It ends the gate
// as the context of end says, and returns the file that the step writes. It wants an empty folder for temporary files after the gate.
func runStopped(t *testing.T, command, path string, end func(context.Context, func() bool) (context.Context, context.CancelFunc)) string {
	t.Helper()

	item, request := localItem(t, programCase{files: map[string]string{"tests_new.txt": "x\n"}})
	file := filepath.Join(t.TempDir(), "written")
	killWriters(t, file) // before any check can fail, so a failed test leaves no process
	request.Project.Gate = ""
	request.Project.GateSteps = []model.GateSpec{{Name: "slow", Command: "f=" + model.ShellQuote(file) + "; " + command, Timeout: time.Minute}}

	wrote := func() bool {
		_, err := os.Stat(file)

		return err == nil
	}
	ctx, stop := end(t.Context(), wrote)
	defer stop()

	tmp := t.TempDir()
	env := []string{"PATH=" + path + localCleanPath, "HOME=" + t.TempDir(), "TMPDIR=" + tmp, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

	var group int

	_, err := localProgramGate(t, item).WithProgramShell(killShell(env, &group)).Run(ctx, request)
	if err != nil {
		require.ErrorIs(t, err, ctx.Err())
	}

	require.True(t, wrote(), "the step did not start")

	left, err := filepath.Glob(filepath.Join(tmp, "beehest-step.*"))
	require.NoError(t, err)
	assert.Empty(t, left, "the gate leaves no pipe")

	return file
}

// cancelAfterWrite cancels the gate when the step wrote.
func cancelAfterWrite(parent context.Context, wrote func() bool) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)

	go func() {
		for ctx.Err() == nil {
			if wrote() {
				cancel()
			}

			time.Sleep(20 * time.Millisecond)
		}
	}()

	return ctx, cancel
}

// timeLimit ends the gate at its own time limit, long enough for the clone and the start of the step on a busy host.
func timeLimit(parent context.Context, _ func() bool) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, 10*time.Second)
}

// assertNothingWrites wants no process that names the file and no change of the file over a pause.
func assertNothingWrites(t *testing.T, file string) {
	t.Helper()

	// The guard of a step ends it right after the job, not in the same instant.
	time.Sleep(300 * time.Millisecond)

	before, err := os.ReadFile(file) //nolint:gosec // the file that the step of this test writes
	require.NoError(t, err)
	time.Sleep(700 * time.Millisecond)

	after, err := os.ReadFile(file) //nolint:gosec // the same file
	require.NoError(t, err)
	assert.Len(t, after, len(before), "a process of the step wrote after the gate ended")
	assert.Empty(t, processesNaming(t, file))
}

// killWriters stops what a failed test leaves behind: each process whose command line names the file.
func killWriters(t *testing.T, file string) {
	t.Helper()
	t.Cleanup(func() {
		for _, pid := range processesNaming(t, file) {
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				t.Errorf("stop the process %d: %v", pid, err)
			}
		}
	})
}

// processesNaming lists the ids of the processes whose command line holds text.
func processesNaming(t *testing.T, text string) []int {
	t.Helper()

	out, err := exec.CommandContext(context.Background(), "ps", "-axww", "-o", "pid=,command=").Output()
	require.NoError(t, err)

	var pids []int

	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, text) {
			pids = append(pids, atoiOr(strings.Fields(line)[0], 0))
		}
	}

	return pids
}

func TestRun_ACanceledGateWithAGateProgramEndsEachProcessOfATimedStep(t *testing.T) {
	t.Parallel()

	for shell, dir := range jobShells(t) {
		for name, command := range stoppedSteps {
			t.Run(shell+"/"+name, func(t *testing.T) {
				t.Parallel()

				assertNothingWrites(t, runStopped(t, command, dir+":", cancelAfterWrite))
			})
		}
	}
}

func TestRun_AGateWithAGateProgramPastItsTimeLimitEndsEachProcessOfATimedStep(t *testing.T) {
	t.Parallel()

	for name, command := range stoppedSteps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertNothingWrites(t, runStopped(t, command, "", timeLimit))
		})
	}
}

// jobShells gives a folder for dash and for bash, in which the shell has the name sh, and "system" for the sh of this machine.
func jobShells(t *testing.T) map[string]string {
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

// soleChildTimeout is a `timeout` that leads a process group of its own, passes a TERM to its child only, and sends no KILL after it.
const soleChildTimeout = `#!/bin/sh
if [ -z "$FAKE_TIMEOUT_LEADER" ]; then
	FAKE_TIMEOUT_LEADER=1 exec perl -e 'setpgrp(0, 0); exec @ARGV' "$0" "$@"
fi
unset FAKE_TIMEOUT_LEADER
case "$1" in --kill-after=*) shift ;; esac
shift
"$@" &
c=$!
trap 'kill -s TERM "$c" 2>/dev/null' TERM
wait "$c"
wait "$c"
`

// Some versions of `timeout` signal only their child and send no KILL after a TERM.
func TestRun_ACanceledGateEndsATimedStepWhenTimeoutOnlySignalsItsChild(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl on this machine")
	}

	for _, name := range []string{"the_step_ignores_TERM", "a_child_ignores_TERM"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, exectest.Write(filepath.Join(dir, "timeout"), soleChildTimeout))

			assertNothingWrites(t, runStopped(t, stoppedSteps[name], dir+":", cancelAfterWrite))
		})
	}
}

// The guard is in the group of the step and not in the group of the job, so its kill ends the step and nothing else.
func TestRun_TheGuardOfATimedStepIsInTheGroupOfTheStep(t *testing.T) {
	t.Parallel()

	for shell, dir := range jobShells(t) {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			seen := filepath.Join(t.TempDir(), "seen")
			item, request := localItem(t, programCase{files: map[string]string{"tests_new.txt": "x\n"}})
			request.Project.Gate = ""
			request.Project.GateSteps = []model.GateSpec{{Name: "one", Timeout: time.Minute, Command: "f=" + model.ShellQuote(seen) +
				`; ps -o pgid= -p $$ > "$f.step"; ps -axww -o pgid=,command= > "$f"`}}

			env := []string{"PATH=" + dir + ":" + localCleanPath, "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

			var job int

			_, err := localProgramGate(t, item).WithProgramShell(killShell(env, &job)).Run(t.Context(), request)
			require.NoError(t, err)

			step, err := os.ReadFile(seen + ".step") //nolint:gosec // the file that the step of this test writes
			require.NoError(t, err)

			all, err := os.ReadFile(seen) //nolint:gosec // the same step wrote it
			require.NoError(t, err)

			var guards []string

			for _, line := range strings.Split(string(all), "\n") {
				if strings.Contains(line, "read -r _ <&5") && strings.Contains(line, seen) && !strings.Contains(line, "timeout") {
					guards = append(guards, strings.Fields(line)[0])
				}
			}

			assert.Contains(t, guards, strings.TrimSpace(string(step)), "a shell of the guard is in the group of the step")
			assert.NotContains(t, guards, strconv.Itoa(job), "no shell of the guard is in the group of the job")
		})
	}
}

// A gate with many timed steps that end in time leaves no guard and no pipe.
func TestRun_AGateWithManyTimedStepsLeavesNoGuardAndNoPipe(t *testing.T) {
	t.Parallel()

	mark := filepath.Join(t.TempDir(), "mark")
	killWriters(t, mark)

	item, request := localItem(t, programCase{files: map[string]string{"tests_new.txt": "x\n"}})
	request.Project.Gate = ""

	for _, name := range []string{"a", "b", "c", "d", "e"} {
		request.Project.GateSteps = append(request.Project.GateSteps, model.GateSpec{Name: name, Timeout: time.Minute, Command: "echo " + model.ShellQuote(mark)})
	}

	tmp := t.TempDir()
	env := []string{"PATH=" + localCleanPath, "HOME=" + t.TempDir(), "TMPDIR=" + tmp, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

	var group int

	_, err := localProgramGate(t, item).WithProgramShell(killShell(env, &group)).Run(t.Context(), request)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return len(processesNaming(t, mark)) == 0 }, 10*time.Second, 50*time.Millisecond, "a guard is left")

	left, err := filepath.Glob(filepath.Join(tmp, "*"))
	require.NoError(t, err)
	assert.Empty(t, left)
}

// A step that cannot get its pipe does not start, because nothing would end it with its job.
func TestRun_ATimedStepThatCannotGetItsPipeDoesNotStart(t *testing.T) {
	t.Parallel()

	started := filepath.Join(t.TempDir(), "started")
	item, request := localItem(t, programCase{files: map[string]string{"tests_new.txt": "x\n"}})
	request.Project.Gate = ""
	request.Project.GateSteps = []model.GateSpec{{Name: "one", Timeout: time.Minute, Command: "touch " + model.ShellQuote(started)}}

	failing := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(failing, "mkfifo"), "#!/bin/sh\nexit 1\n"))

	env := []string{"PATH=" + failing + ":" + localCleanPath, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

	var (
		group int
		out   string
		code  int
	)

	shell := func(ctx context.Context, name, root, command string) (string, int) {
		out, code = killShell(env, &group)(ctx, name, root, command)

		return out, code
	}

	_, err := localProgramGate(t, item).WithProgramShell(shell).Run(t.Context(), request)
	require.NoError(t, err)

	assert.NotEqual(t, 0, code)
	assert.Contains(t, out, "beehest-gate-step one rc=125\n")
	assert.Contains(t, out, "cannot make the pipe that ends this step with its job")
	assert.NoFileExists(t, started)
}

// The run limit of a host signals the group of the job only. The wrap gives its TERM to the step, so the step can still clean up.
func TestRun_ATimedStepGetsTheTERMOfTheRunLimitOfTheHost(t *testing.T) {
	t.Parallel()

	for shell, dir := range jobShells(t) {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "written")
			killWriters(t, file)

			command := "f=" + model.ShellQuote(file) + `; trap 'echo term > "$f.term"; exit 0' TERM; ` + writerLoop
			step := stepLimited(model.GateSpec{Name: "slow", Timeout: time.Minute}, "sh -c "+model.ShellQuote(command))
			cmd := exec.CommandContext(t.Context(), "sh", "-c", "timeout 3 "+step) //nolint:gosec // the job text under test
			cmd.Env = []string{"PATH=" + dir + ":" + localCleanPath, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir()}

			var exit *exec.ExitError

			started := time.Now()

			require.ErrorAs(t, cmd.Run(), &exit)
			assert.Less(t, time.Since(started), 30*time.Second, "the run limit ended the step, and not its own timeout of one minute")
			assert.Equal(t, 124, exit.ExitCode(), "the run limit ended the job")
			assert.FileExists(t, file+".term", "the step got TERM")
			assertNothingWrites(t, file)
		})
	}
}

// A signal that ends the shells of the job ends the step too, though it does not reach the group of the step.
func TestRun_ATimedStepEndsWithASignalThatEndsItsWrap(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl on this machine")
	}

	signals := map[string]syscall.Signal{"interrupt": syscall.SIGINT, "hangup": syscall.SIGHUP, "terminate": syscall.SIGTERM}

	for shell, dir := range jobShells(t) {
		for name, signal := range signals {
			t.Run(shell+"/"+name, func(t *testing.T) {
				t.Parallel()

				file := filepath.Join(t.TempDir(), "written")
				killWriters(t, file)

				step := stepLimited(model.GateSpec{Name: "slow", Timeout: time.Minute}, "sh -c "+model.ShellQuote("f="+model.ShellQuote(file)+"; "+writerLoop))
				// The caller of this test can ignore a signal, so perl gives the job its default handling.
				cmd := exec.CommandContext(t.Context(), "perl", "-e", `$SIG{INT} = $SIG{HUP} = $SIG{TERM} = "DEFAULT"; exec @ARGV`, "sh", "-c", step) //nolint:gosec // the job text under test
				cmd.Env = []string{"PATH=" + dir + ":" + localCleanPath, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
				cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				require.NoError(t, cmd.Start())
				require.Eventually(t, func() bool {
					_, err := os.Stat(file)

					return err == nil
				}, time.Minute, 20*time.Millisecond, "the step did not start")

				require.NoError(t, syscall.Kill(-cmd.Process.Pid, signal))
				require.Error(t, cmd.Wait(), "the signal ended the job")

				assertNothingWrites(t, file)
			})
		}
	}
}

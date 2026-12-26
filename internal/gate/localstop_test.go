package gate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	"the_step_ends_on_TERM":     writerLoop,
	"the_step_ignores_TERM":     `trap '' TERM; ` + writerLoop,
	"a_child_ignores_TERM":      `sh -c 'trap "" TERM; f=$1; ` + writerLoop + `' sh "$f" & wait`,
	"a_child_writes_on_TERM":    `sh -c 'f=$1; trap "sleep 0.2; echo late >> \"$f\"; exit 0" TERM; ` + writerLoop + `' sh "$f" & wait`,
	"a_grandchild_ignores_TERM": `sh -c 'sh -c "trap \"\" TERM; f=\$1; while :; do echo x >> \"\$f\"; sleep 0.05; done" sh "$1" & wait' sh "$f" & wait`,
}

// termShell runs a job as the engine does when it stops one softly: in a process group of its own that gets TERM, and KILL after ten seconds.
func termShell(env []string) ProgramShell {
	return func(ctx context.Context, _, root, command string) (string, int) {
		cmd := exec.CommandContext(ctx, "sh", "-c", command) //nolint:gosec // the job text under test
		cmd.Dir, cmd.Env = root, env
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.WaitDelay = time.Second
		cmd.Cancel = func() error {
			err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)

			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if errors.Is(syscall.Kill(-cmd.Process.Pid, 0), syscall.ESRCH) {
					return err
				}
			}

			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		out, err := cmd.CombinedOutput()

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return string(out), exit.ExitCode()
		}

		return string(out), 0
	}
}

// runStopped runs a gate with a gate_program whose one step runs command with a timeout, with the programs of path first on the PATH. It ends the gate
// as the context of end says, after the step wrote, and returns the file that the step writes.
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

	env := []string{"PATH=" + path + localCleanPath, "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	_, err := localProgramGate(t, item).WithProgramShell(termShell(env)).Run(ctx, request)
	if err != nil {
		require.ErrorIs(t, err, ctx.Err())
	}

	require.True(t, wrote(), "the step did not start")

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

	for name, command := range stoppedSteps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertNothingWrites(t, runStopped(t, command, "", cancelAfterWrite))
		})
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

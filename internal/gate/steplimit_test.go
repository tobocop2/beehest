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

// missingKill is the `kill` of the wrap whose first KILL to a group with a member reaches nothing, as one KILL on macOS can miss a program. It writes
// each KILL that it is asked for to the file of KILLS.
const missingKill = `kill() { case "$1 $2 $3" in "-s KILL --") echo "$4" >> "$KILLS"; ` +
	`if [ ! -e "$KILLS.missed" ] && command kill -s 0 -- "$4" 2>/dev/null; then : > "$KILLS.missed"; return 0; fi ;; esac; command kill "$@"; }; `

// noProgram is the `kill` of a wrap whose each KILL to a group finds no program. It writes each KILL that it is asked for to the file of KILLS.
const noProgram = `kill() { case "$1 $2 $3" in "-s KILL --") echo "$4" >> "$KILLS"; return 1 ;; esac; command kill "$@"; }; `

// wrapShell is the `sh` of the job: the shell of the wrap gets missingKill before its text, and each other shell is /bin/sh.
const wrapShell = `#!/bin/sh
case "$2" in
'p=; '*) exec /bin/sh -c "$MISSING_KILL$2" ;;
esac
exec /bin/sh "$@"
`

// leftProgram starts a program that ignores TERM, and writes its id to the file of LEFT. The program gets the ignored TERM at its fork, so no TERM can
// reach it before it ignores the signal.
const leftProgram = `trap "" TERM; sleep 60 >/dev/null 2>&1 & c=$!; trap - TERM; echo "$c" > "$LEFT"`

// wrappedStep starts the command of a step with a time limit under wrapShell, with the scripts of tools first on the PATH.
type wrappedStep struct {
	cmd         *exec.Cmd
	left, kills string
}

func newWrappedStep(t *testing.T, limit time.Duration, step string, tools map[string]string) wrappedStep {
	t.Helper()

	bin, dir := t.TempDir(), t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "sh"), wrapShell))

	for name, script := range tools {
		require.NoError(t, exectest.Write(filepath.Join(bin, name), script))
	}

	found, err := exec.LookPath("timeout")
	require.NoError(t, err)

	w := wrappedStep{left: filepath.Join(dir, "left"), kills: filepath.Join(dir, "kills")}
	command := stepLimited(model.GateSpec{Timeout: limit}, "sh -c "+model.ShellQuote(step))

	ctx, cancel := context.WithTimeout(t.Context(), resetProbeWait)
	t.Cleanup(cancel)

	w.cmd = exec.CommandContext(ctx, "/bin/sh", "-c", "exec "+command) //nolint:gosec // the command under test
	w.cmd.WaitDelay = time.Second
	w.cmd.Env = []string{
		"PATH=" + strings.Join([]string{bin, filepath.Dir(found), "/usr/bin", "/bin"}, ":"),
		"MISSING_KILL=" + missingKill, "KILLS=" + w.kills, "LEFT=" + w.left,
	}

	t.Cleanup(func() {
		if pid := w.leftPID(); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // what a failed test leaves
		}
	})

	return w
}

// leftPID is the id that the step wrote, or 0.
func (w wrappedStep) leftPID() int {
	data, err := os.ReadFile(w.left)
	if err != nil {
		return 0
	}

	pid, _ := strconv.Atoi(strings.TrimSpace(string(data))) //nolint:errcheck // a partial line reads as 0

	return pid
}

// requireLeftEnds waits until the program that the step left is gone.
func (w wrappedStep) requireLeftEnds(t *testing.T) {
	t.Helper()

	pid := w.leftPID()
	require.Positive(t, pid, "the step did not start its program")
	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }, 5*time.Second, 10*time.Millisecond, "the program of the step lives on")
	require.FileExists(t, w.kills+".missed", "no KILL was missed, so the test proves nothing")
}

func TestStepLimited_ASecondKillEndsAProgramThatTheKillAfterTheTimeLimitMissed(t *testing.T) {
	t.Parallel()

	w := newWrappedStep(t, time.Second, leftProgram+"; wait", nil)

	var exit *exec.ExitError

	require.ErrorAs(t, w.cmd.Run(), &exit)
	assert.Equal(t, 124, exit.ExitCode())
	w.requireLeftEnds(t)
}

func TestStepLimited_ASecondKillEndsAProgramThatTheKillAtTheStopMissed(t *testing.T) {
	t.Parallel()

	w := newWrappedStep(t, time.Minute, leftProgram+"; sleep 60", nil)
	require.NoError(t, w.cmd.Start())
	require.Eventually(t, func() bool { return w.leftPID() > 0 }, 20*time.Second, 10*time.Millisecond)
	require.NoError(t, w.cmd.Process.Signal(syscall.SIGTERM))

	var exit *exec.ExitError

	require.ErrorAs(t, w.cmd.Wait(), &exit)
	assert.Equal(t, 143, exit.ExitCode())
	w.requireLeftEnds(t)
}

func TestStepLimited_ASecondKillEndsAProgramThatTheKillOfTheCheckMissed(t *testing.T) {
	t.Parallel()

	perl := "#!/bin/sh\n" + leftProgram + "\nexit 0\n"
	w := newWrappedStep(t, time.Minute, "true", map[string]string{"env": envWithoutTheOption, "perl": perl})

	require.NoError(t, w.cmd.Run())
	w.requireLeftEnds(t)
}

// A number can be used again by another program once its group is empty, so the wrap sends no KILL after one that found no member.
func TestStepLimited_NoKillFollowsAKillThatFoundNoProgram(t *testing.T) {
	t.Parallel()

	w := newWrappedStep(t, time.Second, "sleep 60", nil)
	w.cmd.Env = append(w.cmd.Env, "MISSING_KILL="+noProgram)

	var exit *exec.ExitError

	require.ErrorAs(t, w.cmd.Run(), &exit)
	require.Equal(t, 124, exit.ExitCode())

	kills, err := os.ReadFile(w.kills)
	require.NoError(t, err)

	groups := strings.Fields(string(kills))
	require.NotEmpty(t, groups, "the wrap sent no KILL")
	assert.Len(t, groups, len(uniq(groups)), "a group whose KILL found no program got one more")
}

// uniq is the words of words, each once.
func uniq(words []string) map[string]bool {
	seen := map[string]bool{}
	for _, word := range words {
		seen[word] = true
	}

	return seen
}

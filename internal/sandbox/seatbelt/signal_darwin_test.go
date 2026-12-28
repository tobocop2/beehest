//go:build darwin

package seatbelt

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// signalPlan is one plan for every sandbox of a test, so two commands under it get the same profile and the same parameters.
func signalPlan(t *testing.T) sandbox.Plan {
	t.Helper()

	return sandbox.Plan{Read: sandbox.SystemRead(), Write: append([]string{t.TempDir()}, sandbox.SystemWrite()...)}
}

// shellUnder runs a shell line under the plan with args as its parameters, and returns the exit code and what it printed.
func shellUnder(t *testing.T, plan sandbox.Plan, line string, args ...string) (int, string) {
	t.Helper()

	var out bytes.Buffer

	cmd := command(systemPath, append([]string{"/bin/sh", "-c", line, "sh"}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &out

	code, err := New().Run(t.Context(), plan, 0, cmd)
	require.NoError(t, err)

	return code, out.String()
}

// waitingProcess returns the process id of a started child, and ends the group of the child at the end of the test.
func waitingProcess(t *testing.T, child *exec.Cmd) int {
	t.Helper()

	t.Cleanup(func() {
		_ = proc.KillGroup(child) //nolint:errcheck // the group is gone when the test ended it
		_ = child.Wait()          //nolint:errcheck // the kill is the end that the test asks for
	})

	return child.Process.Pid
}

// TestEnforcer_ACommandEndsTheProcessesThatItStarted needs the signal to reach a child, a child that leads its own group, and the whole group, as a time limit sends it.
func TestEnforcer_ACommandEndsTheProcessesThatItStarted(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		"a child":                    `sleep 60 & kill -s TERM $! || exit 9; wait $!; test $? -eq 143`,
		"a child that leads a group": `set -m; sleep 60 & kill -s TERM $! || exit 9; wait $!; test $? -eq 143`,
		// The mark says that the sleep is in the group: a kill that comes while the subshell forks can miss it.
		"the group of a child":          `set -m; (sleep 60 & : >"$1"; wait) & n=0; until [ -e "$1" ]; do n=$((n+1)); [ $n -le 6000 ] || exit 7; sleep 0.01; done; kill -s KILL -- -$! || exit 9; wait $!; test $? -eq 137`,
		"a process with another parent": `p=$(sleep 60 >/dev/null 2>&1 & echo $!); kill -s TERM "$p" || exit 9; for i in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$p" 2>/dev/null || exit 0; sleep 0.2; done; exit 8`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plan := signalPlan(t)

			code, out := shellUnder(t, plan, line, filepath.Join(plan.Write[0], "started"))
			assert.Zero(t, code, out)
		})
	}
}

// joinThenSignal is a perl program that joins the process group of its first argument and then sends CONT to the process of its second argument. It exits 9 when it
// cannot join, 0 when the signal arrived, and 1 with the reason when it did not.
const joinThenSignal = `setpgrp(0, $ARGV[0]) or exit 9; kill("CONT", $ARGV[1]) and exit 0; print "$!\n"; exit 1`

// TestEnforcer_ACommandThatJoinsAGroupOutsideItsSandboxSignalsNoMemberOfIt covers a way around a rule by group: beehest and its commands are in one session, so a
// command can move into the group of beehest or of another step.
func TestEnforcer_ACommandThatJoinsAGroupOutsideItsSandboxSignalsNoMemberOfIt(t *testing.T) {
	t.Parallel()

	plan := signalPlan(t)

	step, err := New().Start(context.WithoutCancel(t.Context()), plan, 0, command(systemPath, "/bin/sleep", "60"))
	require.NoError(t, err)

	other := waitingProcess(t, step)

	for name, target := range map[string]struct{ group, pid int }{"beehest": {syscall.Getpgrp(), os.Getpid()}, "another step": {other, other}} {
		code, out := shellUnder(t, plan, `exec /usr/bin/perl -e "$1" "$2" "$3"`, joinThenSignal, strconv.Itoa(target.group), strconv.Itoa(target.pid))
		assert.Equal(t, 1, code, "%s: the command joined the group and its signal did not arrive: %s", name, out)
		assert.Contains(t, out, "not permitted", name)
	}
}

// TestEnforcer_ACommandSignalsNoProcessOutsideItsSandbox sends real signals to real processes. The other step has the same plan, so only the sandbox itself, and
// not the text of its profile, tells the two apart.
func TestEnforcer_ACommandSignalsNoProcessOutsideItsSandbox(t *testing.T) {
	t.Parallel()

	plan := signalPlan(t)

	step, err := New().Start(context.WithoutCancel(t.Context()), plan, 0, command(systemPath, "/bin/sleep", "60"))
	require.NoError(t, err)

	user := proc.GroupCommand(context.WithoutCancel(t.Context()), "/bin/sleep", []string{"60"}, "/")
	require.NoError(t, user.Start())

	outside := map[string]int{"another step that runs at the same time": waitingProcess(t, step), "a process of the user": waitingProcess(t, user)}

	for name, pid := range outside {
		for _, target := range []string{strconv.Itoa(pid), "-" + strconv.Itoa(pid)} {
			for _, signal := range []string{"0", "CONT", "TERM", "KILL"} {
				code, out := shellUnder(t, plan, `kill -s "$1" -- "$2"`, signal, target)
				assert.NotZero(t, code, "%s got signal %s at %s", name, signal, target)
				assert.Contains(t, out, "not permitted", "%s: the sandbox refuses signal %s at %s", name, signal, target)
			}
		}

		assert.True(t, proc.GroupLives(pid), "%s still runs", name)
		require.NoError(t, exec.CommandContext(t.Context(), "/bin/kill", "-s", "TERM", strconv.Itoa(pid)).Run(), "control: with no sandbox the signal reaches %s", name) //nolint:gosec // the id of a process of this test
	}

	// The test process stands for beehest: it is the parent of the command. It gets only signals that end nothing if the sandbox lets them through.
	for _, signal := range []string{"0", "CONT", "URG"} {
		code, out := shellUnder(t, plan, `kill -s "$1" "$2"`, signal, strconv.Itoa(os.Getpid()))
		assert.NotZero(t, code, "beehest got signal %s", signal)
		assert.Contains(t, out, "not permitted")
	}

	code, out := shellUnder(t, plan, `kill -s 0 "$PPID"`)
	assert.NotZero(t, code, "the parent of the command got a signal: %s", out)
}

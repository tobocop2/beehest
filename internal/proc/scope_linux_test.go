//go:build linux

package proc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// onPath puts the fake systemd-run and systemctl of f first on PATH for the test, so the seam finds them as it finds the system programs.
func (f scopeFakes) onPath(t *testing.T) {
	t.Helper()

	t.Setenv("PATH", f.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestScope_RunsTheCommandInAScopeWithTheEnvironmentOfTheCommand(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH and the bus variables for the process
	fakes := newScopeFakes(t)
	fakes.onPath(t)
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/4242")
	t.Setenv("HOME", "/home/of/the/test")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	require.NoError(t, os.Unsetenv("DBUS_SESSION_BUS_ADDRESS")) // the first Setenv restores the value of the host at the end of the test

	dir := t.TempDir()
	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", `echo "$SECRET:${HOME-unset}"`}, dir)
	cmd.Env = []string{"SECRET=s3cr3t"}
	program := cmd.Path

	require.NoError(t, proc.Scope(t.Context(), cmd, "p2e-unit"))

	assert.Equal(t, []string{"XDG_RUNTIME_DIR=/run/user/4242"}, cmd.Env, "systemd-run gets the two bus variables that exist, and nothing else of the environment of the command")
	assert.Equal(t, dir, cmd.Dir, "the folder stays")
	require.NotNil(t, cmd.SysProcAttr)
	assert.True(t, cmd.SysProcAttr.Setpgid, "the process group stays")
	assert.NotNil(t, cmd.Cancel, "the cancel stays")

	out, err := cmd.Output()

	require.NoError(t, err)
	assert.Equal(t, "s3cr3t:unset\n", string(out), "the command gets its own environment and no variable of this process")

	calls := lines(t, fakes.runLog)
	require.Len(t, calls, 2, "a probe, then the scope of the command")
	assert.Equal(t, "--user --scope --collect --quiet -- true", calls[0])
	assert.Equal(t, "--user --scope --collect --quiet --unit=p2e-unit --description=a step of beehest -- /usr/bin/env -i SECRET=s3cr3t "+program+" -c echo \"$SECRET:${HOME-unset}\"", calls[1])
}

func TestScope_AnEmptyEnvironmentOfTheCommandStaysEmpty(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakes := newScopeFakes(t)
	fakes.onPath(t)

	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", "echo ${HOME-unset}"}, t.TempDir())
	cmd.Env = []string{}
	program := cmd.Path

	require.NoError(t, proc.Scope(t.Context(), cmd, "p2e-empty"))

	assert.Contains(t, lines(t, fakes.runLog)[1], "-- /usr/bin/env -i "+program+" -c ", "the command gets no variable, also none of this process")
}

func TestScope_TheEnvironmentOfThisProcessIsTheEnvironmentOfACommandThatSetsNone(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH and the environment for the process
	fakes := newScopeFakes(t)
	fakes.onPath(t)
	t.Setenv("P2E_MARK", "present")

	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", `echo "$P2E_MARK"`}, t.TempDir())

	require.NoError(t, proc.Scope(t.Context(), cmd, "p2e-inherit"))

	out, err := cmd.Output()

	require.NoError(t, err)
	assert.Equal(t, "present\n", string(out))
}

func TestScope_ARefusedProbeFailsTheCall(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakes := newScopeFakes(t)
	require.NoError(t, exectest.Write(fakes.run, "#!/bin/sh\necho 'Failed to connect to bus: No medium found' >&2\nexit 1\n"))
	fakes.onPath(t)
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/4242")

	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", "true"}, t.TempDir())
	cmd.Env = []string{"A=b"}
	before := append([]string{cmd.Path}, cmd.Args...)

	err := proc.Scope(t.Context(), cmd, "p2e-refused")

	require.ErrorContains(t, err, "the step needs a systemd user scope")
	require.ErrorContains(t, err, "No medium found")
	require.ErrorContains(t, err, "loginctl enable-linger")
	require.ErrorContains(t, err, "agents.reap_leftovers = False")
	assert.Equal(t, before, append([]string{cmd.Path}, cmd.Args...), "the command is not rewritten, so it does not run outside the scope")
	assert.Equal(t, []string{"A=b"}, cmd.Env)
}

func TestScope_AnEmptyUnitLeavesTheCommandAsItIs(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakes := newScopeFakes(t)
	fakes.onPath(t)

	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", "true"}, t.TempDir())
	before := append([]string{cmd.Path}, cmd.Args...)

	require.NoError(t, proc.Scope(t.Context(), cmd, ""))

	assert.Equal(t, before, append([]string{cmd.Path}, cmd.Args...))
	assert.NoFileExists(t, fakes.runLog, "no probe runs for a command that gets no scope")
}

func TestScope_AProgramThatIsNotFoundKeepsItsErrorAndGetsNoScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakes := newScopeFakes(t)
	fakes.onPath(t)

	cmd := proc.GroupCommand(t.Context(), "p2e-no-such-program", nil, t.TempDir())
	require.Error(t, cmd.Err, "the control: the command does not find its program")

	require.NoError(t, proc.Scope(t.Context(), cmd, "p2e-missing"))

	require.ErrorIs(t, cmd.Err, exec.ErrNotFound)
	assert.Equal(t, "p2e-no-such-program", cmd.Path)
	assert.NoFileExists(t, fakes.runLog)
}

func TestScope_ASystemdRunThatIsNotThereFailsTheCall(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", "true"}, t.TempDir())
	require.NoError(t, cmd.Err, "the control: the command finds its program")

	t.Setenv("PATH", t.TempDir())

	require.ErrorContains(t, proc.Scope(t.Context(), cmd, "p2e-nothing"), "the step needs a systemd user scope")
}

func TestStopScope_KillsEveryProcessOfTheUnit(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakes := newScopeFakes(t)
	fakes.onPath(t)

	require.NoError(t, proc.StopScope(t.Context(), "p2e-stop"))

	assert.Equal(t, []string{killLine("p2e-stop")}, lines(t, fakes.ctlLog))
}

func TestScope_ARealSetsidChildIsGoneAfterStopScope(t *testing.T) {
	t.Parallel()
	requireCap(t)

	mark := uniqueMark(t)
	t.Cleanup(func() { stopMarked(t, mark) })

	unit := proc.NewUnit()
	cmd := proc.GroupCommand(t.Context(), "sh", []string{"-c", leaveChildScript(filepath.Join(t.TempDir(), "child"), mark)}, t.TempDir())

	require.NoError(t, proc.Scope(t.Context(), cmd, unit))

	out, err := cmd.Output()

	require.NoError(t, err)
	require.Equal(t, "up\n", string(out), "the child started before the command ended")
	require.NotEmpty(t, markedPids(t.Context(), mark), "the control: a child in its own session outlives the command")

	require.NoError(t, proc.StopScope(t.Context(), unit))

	require.Eventually(t, func() bool { return len(markedPids(t.Context(), mark)) == 0 }, 10*time.Second, 100*time.Millisecond, "the child is still alive after the stop of the scope")
}

func TestNewUnit_NamesEachScopeOnceAndWithTheBeehestPrefix(t *testing.T) {
	t.Parallel()

	first, second := proc.NewUnit(), proc.NewUnit()

	assert.NotEqual(t, first, second)
	assert.True(t, strings.HasPrefix(first, "beehest-"), first)
}

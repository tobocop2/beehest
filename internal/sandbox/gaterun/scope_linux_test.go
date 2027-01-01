//go:build linux

package gaterun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/proctest"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// logSystemctl appends its words to the file ctl.log beside it.
const logSystemctl = "#!/bin/sh\necho \"$@\" >> \"$(dirname \"$0\")/ctl.log\"\n"

// fakeSystemctl puts a systemctl first on PATH that runs script, and returns the function that gives the calls that the script logged.
func fakeSystemctl(t *testing.T, script string) func() []string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "systemctl"), script))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")) //nolint:forbidigo // the test puts its own systemctl first

	return func() []string {
		text, err := os.ReadFile(filepath.Join(dir, "ctl.log")) //nolint:gosec // a path inside the test folder
		if os.IsNotExist(err) {
			return nil
		}

		require.NoError(t, err)

		return strings.Split(strings.TrimSpace(string(text)), "\n")
	}
}

// scopedBox is a sandbox over the recorder whose commands run in a scope.
func scopedBox(t *testing.T, e sandbox.Enforcer) Sandbox {
	t.Helper()

	box := boxOver(t, e)
	box.Scoped = func() bool { return true }

	return box
}

func TestSandbox_EachCommandGetsAScopeOfItsOwnThatStopsWhenItEnds(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeSystemctl(t, logSystemctl)
	enforcer := &recorder{}
	box := scopedBox(t, enforcer)

	_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	first := enforcer.cmd.Scope
	_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	require.NotEmpty(t, first)
	assert.NotEqual(t, first, enforcer.cmd.Scope)
	assert.Equal(t, []string{
		"--user kill --kill-whom=all --signal=SIGKILL " + first + ".scope",
		"--user kill --kill-whom=all --signal=SIGKILL " + enforcer.cmd.Scope + ".scope",
	}, calls())
}

func TestSandbox_ACommandThatItsLimitOrACancelEndsStillStopsItsScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeSystemctl(t, logSystemctl)
	enforcer := &recorder{block: true}
	box := scopedBox(t, enforcer)

	_, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 20*time.Millisecond)
	require.Equal(t, model.ExitTimedOut, code)

	require.Len(t, calls(), 1)
	assert.Contains(t, calls()[0], enforcer.cmd.Scope+".scope")

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, _ = box.Run(ctx, "p", t.TempDir(), []string{"true"}, nil, 0)

	require.Len(t, calls(), 2)
	assert.Contains(t, calls()[1], enforcer.cmd.Scope+".scope")
}

func TestSandbox_ACommandOfAnEngineWithNoScopesGetsNoneAndStopsNone(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeSystemctl(t, logSystemctl)

	for name, scoped := range map[string]func() bool{"no function": nil, "no scope starts": func() bool { return false }} {
		enforcer := &recorder{}
		box := boxOver(t, enforcer)
		box.Scoped = scoped

		_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

		assert.True(t, enforcer.ran, name)
		assert.Empty(t, enforcer.cmd.Scope, name)
	}

	assert.Empty(t, calls())
}

func TestSandbox_AScopeThatDoesNotStopIsNamedAfterTheOutputAndKeepsTheCode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSystemctl(t, "#!/bin/sh\necho 'Access denied' >&2\nexit 1\n")
	fakeSystemdRun(t, false)

	out, code := scopedBox(t, starter{}).Run(t.Context(), "p", t.TempDir(), []string{"sh", "-c", "echo ran; exit 3"}, nil, 0)

	_, after, _ := strings.Cut(out, "ran\n")

	assert.Equal(t, 3, code)
	assert.Contains(t, after, "beehest: the systemd scope of the command did not stop, so a process of the command may still run: could not stop the systemd scope beehest-")
}

// starter is an enforcer that starts the command itself, in the scope of the command, as the Linux enforcers do.
type starter struct{}

func (starter) Name() string { return "starter" }
func (starter) Check() error { return nil }

func (starter) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, errors.New("a gate command is run, not started")
}

func (starter) Run(ctx context.Context, _ sandbox.Plan, _ int, cmd sandbox.Command) (int, error) {
	child := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...) //nolint:gosec // the words of the test
	child.Dir, child.Env, child.Stdout, child.Stderr = cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr

	if err := proc.Scope(ctx, child, cmd.Scope); err != nil {
		return 0, err
	}

	err := child.Run()

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}

	return 0, err
}

// lateSystemdRun passes the check of the run, which names no unit, and runs the command of a unit, unless the file "refuse" lies beside it. Then the unit does not start.
const lateSystemdRun = `case "$*" in *--unit=*)
	if [ -e "$(dirname "$0")/refuse" ]; then echo 'Failed to start transient scope unit: Connection timed out' >&2; exit 1; fi ;;
esac
while [ "$1" != -- ]; do shift; done
shift
exec "$@"
`

// fakeSystemdRun puts lateSystemdRun first on PATH. With refuse true, no unit starts.
func fakeSystemdRun(t *testing.T, refuse bool) {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "systemd-run"), "#!/bin/sh\n"+proctest.StandingScopes(t, dir)+lateSystemdRun))

	if refuse {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "refuse"), nil, 0o600))
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")) //nolint:forbidigo // the test puts its own systemd-run first
}

func TestSandbox_AScopeThatDoesNotStartIsASandboxThatDidNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSystemctl(t, logSystemctl)
	fakeSystemdRun(t, true)

	ran := filepath.Join(t.TempDir(), "ran")
	out, code := scopedBox(t, starter{}).Run(t.Context(), "p", t.TempDir(), []string{"touch", ran}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.NoFileExists(t, ran)

	_, afterPlan, _ := strings.Cut(out, "\n")
	assert.True(t, strings.HasPrefix(afterPlan, "beehest sandbox: the systemd scope of the command did not start, so the command did not run. "), out)
	assert.Contains(t, out, "set agents.reap_leftovers = False")
	assert.Contains(t, out, "Connection timed out")
}

func TestSandbox_ACommandThatRanKeepsItsResultWhenItPrintsTheLineOfSystemdRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSystemctl(t, logSystemctl)
	fakeSystemdRun(t, false)

	argv := []string{"sh", "-c", "echo 'Failed to start transient scope unit: Connection timed out'; exit 1"}
	out, code := scopedBox(t, starter{}).Run(t.Context(), "p", t.TempDir(), argv, nil, 0)

	assert.Equal(t, 1, code)
	assert.Contains(t, out, "Connection timed out")
	assert.NotContains(t, out, "beehest sandbox: ")
}

func TestSandbox_AStopThatFailsAfterASilentHostJobKeepsItsResult(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSystemctl(t, "#!/bin/sh\necho 'Access denied' >&2\nexit 1\n")

	fakeSystemdRun(t, false)

	box := scopedBox(t, starter{})
	runs := program.Programs{
		Here: func(string, string) (time.Duration, bool, error) { return time.Hour, true, nil },
		Sandbox: program.Sandbox{
			Applies: func(string, bool) bool { return true },
			Asked:   func(string, *model.Sandbox) program.Box { return program.Box{} },
			Job:     func(string) program.Box { return program.Box{Run: box.Run, RunOwn: box.RunOwn} },
		},
	}

	got, err := runs.Run(t.Context(), program.Request{Project: "p", Item: "1", Run: []string{"false"}, Host: "build", EmptyFolder: true})

	require.NoError(t, err)
	assert.Equal(t, 1, got.RC)
	assert.Contains(t, got.Stdout, "did not stop")
}

func TestExecute_AMarkThatCannotBeMadeRunsNoCommand(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone"))

	enforcer := &recorder{}
	out, code := execute(t.Context(), enforcer, sandbox.Plan{}, sandbox.Command{Scope: "beehest-x"}, 0, lines{}, proc.NewTail(model.ReportLimit))

	assert.Equal(t, model.SandboxFailed, code)
	assert.False(t, enforcer.ran)
	assert.Contains(t, out, "beehest sandbox: mark the start of the systemd scope beehest-x")
}

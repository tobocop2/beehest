package agent_test

import (
	"bytes"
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

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// versionQuestion is the question that runs the fake CLI of the fixture with --version in its work folder.
func versionQuestion(f *fixture) agent.Question {
	return agent.Question{Program: filepath.Join(f.records, "claude"), Dir: f.work, Env: []string{"PATH=/usr/bin:/bin"}, Args: []string{"--version"}}
}

// confinedAsker is the asker of the fixture of confined and the enforcer that records its starts.
func confinedAsker(t *testing.T) (*fixture, *startingEnforcer, agent.Asker) {
	t.Helper()

	f, enforcer := confined(t, "")
	printsVersion(t, f, "claude 2.1.316")

	return f, enforcer, agent.AskerOf(f.spec, f.spec.Adapter.Profile())
}

func TestAskerOf_ACallOfAStepWithAnEnforcerRunsUnderItWithAClosedPlanNoWiderThanTheStep(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer, ask := confinedAsker(t)

	got := ask(context.Background(), versionQuestion(f))

	require.Zero(t, got.ExitCode, got.Stderr)
	assert.Equal(t, "claude 2.1.316\n", got.Stdout)
	require.Len(t, enforcer.calls, 1, "the enforcer started the call")
	assert.Equal(t, []string{filepath.Join(f.records, "claude"), "--version"}, enforcer.calls[0].Argv)
	assert.Equal(t, f.work, enforcer.calls[0].Dir)
	assert.Empty(t, enforcer.calls[0].Scope, "a short call of a step starts no scope")

	plan := enforcer.plans[0]
	assert.False(t, plan.Network)
	assert.True(t, plan.CloseNetwork)
	assert.Empty(t, plan.Domains)
	assert.Zero(t, enforcer.ports[0], "no proxy runs for the call")
	assert.Contains(t, plan.Read, f.work, "the call reads the work folder of the step")
	assert.Contains(t, plan.Read, f.records, "and the folder of the program")

	require.Len(t, plan.Write, len(sandbox.SystemWrite())+1, "the system paths and the run folder of the call, no other path: %q", plan.Write)
	assert.Subset(t, plan.Write, sandbox.SystemWrite())
	assert.NotContains(t, plan.Write, f.work, "the call does not write the work folder")

	runDir := plan.Write[len(plan.Write)-1]
	assert.True(t, strings.HasPrefix(filepath.Base(runDir), "beehest-query-"), runDir)
	assert.NoDirExists(t, runDir, "the run folder of the call is gone after it")
}

func TestAskerOf_ACallThatExitsWithACodeGivesTheCodeAndItsOutput(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer, ask := confinedAsker(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "versionfail"), nil, 0o600))

	got := ask(context.Background(), versionQuestion(f))

	assert.Equal(t, 3, got.ExitCode)
	assert.Contains(t, got.Stderr, "no login")
	assert.False(t, got.TimedOut)
	require.NoError(t, got.SetupErr)
	assert.Len(t, enforcer.calls, 1)
}

func TestAskerOf_ACallThatTheEnforcerCannotStartRunsNoCodeAndIsASetupError(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer, ask := confinedAsker(t)
	enforcer.startErr = errors.New("the sandbox helper cannot start")

	got := ask(context.Background(), versionQuestion(f))

	assert.Equal(t, proc.ExitCapFailed, got.ExitCode)
	require.ErrorContains(t, got.SetupErr, "the sandbox helper cannot start")
	assert.NoFileExists(t, filepath.Join(f.records, "versionargs"), "the CLI never ran outside the enforcer")
}

func TestAskerOf_ACallThatRunsPastItsTimeoutIsKilledAndTimedOut(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _, ask := confinedAsker(t)
	slow := filepath.Join(t.TempDir(), "slow")
	require.NoError(t, exectest.Write(slow, "#!/bin/sh\nexec sleep 30\n"))

	question := versionQuestion(f)
	question.Program, question.Timeout = slow, 200*time.Millisecond

	started := time.Now()
	got := ask(context.Background(), question)

	assert.True(t, got.TimedOut)
	assert.Equal(t, model.ExitTimedOut, got.ExitCode)
	assert.Less(t, time.Since(started), 10*time.Second, "the call stopped at its limit")
}

func TestAskerOf_AStepOfACLIWithItsOwnSandboxAndNoOuterEnforcerAsksAsItIs(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer, _ := confinedAsker(t)
	spec := f.spec
	spec.Enforcer = nil

	got := agent.AskerOf(spec, claude.New(nil).Profile())(context.Background(), versionQuestion(f))

	require.Zero(t, got.ExitCode, got.Stderr)
	assert.Equal(t, "claude 2.1.316\n", got.Stdout)
	assert.Empty(t, enforcer.calls, "no enforcer started the call")
	assert.Equal(t, "--version", record(t, f.records, "versionargs"), "the CLI ran as it is")
}

func TestAskerOf_AStepWithNoSandboxAsksAsItIsAlthoughTheSpecNamesAnEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer, _ := confinedAsker(t)
	spec := f.spec
	spec.Sandbox = nil

	got := agent.AskerOf(spec, claude.New(nil).Profile())(context.Background(), versionQuestion(f))

	require.Zero(t, got.ExitCode, got.Stderr)
	assert.Empty(t, enforcer.calls)
}

func TestAskerOf_ARunFolderThatCannotBeMadeEndsTheCallBeforeAnyStart(t *testing.T) {
	f, enforcer, ask := confinedAsker(t)

	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))

	got := ask(context.Background(), versionQuestion(f))

	assert.Equal(t, proc.ExitCapFailed, got.ExitCode)
	require.Error(t, got.SetupErr)
	assert.Empty(t, enforcer.calls)
}

func TestStartConfined_StartsTheCommandUnderTheEnforcerWithTheFolderEnvironmentAndOutputOfTheCommandAndNeverStartsTheCommandItself(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	cmd := exec.CommandContext(t.Context(), "/bin/echo", "hi")
	cmd.Dir, cmd.Env, cmd.Stdout = t.TempDir(), []string{"PATH=/usr/bin:/bin"}, &out

	enforcer := &startingEnforcer{}
	plan := sandbox.Plan{Read: []string{"/usr"}, Write: []string{"/dev/null"}, CloseNetwork: true}

	child, stop, err := agent.StartConfined(t.Context(), enforcer, plan, cmd)
	require.NoError(t, err)

	require.NoError(t, child.Wait())
	stop()

	assert.Equal(t, "hi\n", out.String())
	assert.NotSame(t, cmd, child, "the process that runs is the one of the enforcer")
	assert.Nil(t, cmd.Process, "the command itself never starts")
	require.Len(t, enforcer.calls, 1)
	assert.Equal(t, []string{"/bin/echo", "hi"}, enforcer.calls[0].Argv)
	assert.Equal(t, cmd.Dir, enforcer.calls[0].Dir)
	assert.Equal(t, cmd.Env, enforcer.calls[0].Env)
	assert.Equal(t, plan, enforcer.plans[0])
}

func TestStartConfined_AStartThatFailsGivesTheErrorAndAStopThatDoesNothing(t *testing.T) {
	t.Parallel()

	cmd := exec.CommandContext(t.Context(), "/bin/echo", "hi")
	enforcer := &startingEnforcer{startErr: errors.New("the sandbox helper cannot start")}

	child, stop, err := agent.StartConfined(t.Context(), enforcer, sandbox.Plan{}, cmd)

	require.ErrorContains(t, err, "the sandbox helper cannot start")
	assert.Same(t, cmd, child, "no process of the enforcer runs, so the caller gets its command back")
	assert.NotPanics(t, stop)
	assert.Nil(t, cmd.Process, "the command never ran outside the enforcer")
}

func TestAsker_RunnerAsksTheBaseQuestionWithTheArgumentsOfEachCall(t *testing.T) {
	t.Parallel()

	var seen []agent.Question

	ask := agent.Asker(func(_ context.Context, q agent.Question) model.CommandResult {
		seen = append(seen, q)

		return model.CommandResult{ExitCode: len(seen)}
	})

	run := ask.Runner(agent.Question{Program: "/p", Dir: "/d", Env: []string{"A=1"}, Timeout: time.Second})

	assert.Equal(t, 1, run.Run(context.Background(), []string{"one"}).ExitCode)
	assert.Equal(t, 2, run.Run(context.Background(), []string{"two", "x"}).ExitCode)
	assert.Equal(t, []agent.Question{
		{Program: "/p", Dir: "/d", Env: []string{"A=1"}, Args: []string{"one"}, Timeout: time.Second},
		{Program: "/p", Dir: "/d", Env: []string{"A=1"}, Args: []string{"two", "x"}, Timeout: time.Second},
	}, seen)
}

func TestPlainAsker_RunsTheProgramWithOnlyTheEnvironmentOfTheQuestion(t *testing.T) {
	script := filepath.Join(t.TempDir(), "cli")
	require.NoError(t, exectest.Write(script, "#!/bin/sh\necho \"$MARK|$LEAK|$*\"\n"))
	t.Setenv("LEAK", "engine")

	got := agent.PlainAsker(context.Background(), agent.Question{Program: script, Dir: t.TempDir(), Env: []string{"MARK=m1"}, Args: []string{"a", "b"}})

	assert.Equal(t, "m1||a b\n", got.Stdout)
	assert.Zero(t, got.ExitCode)
}

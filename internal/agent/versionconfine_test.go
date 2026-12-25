package agent_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// versionRanged is an adapter that has a supported version range, as Gemini and OpenCode have, so the run reads the version of its CLI before every step.
type versionRanged struct{ agent.Adapter }

func (a versionRanged) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.SupportedFrom, profile.SupportedBefore = "2.0.0", "3.0.0"

	return profile
}

// printsVersion sets the text that the fake CLI of the fixture prints for --version.
func printsVersion(t *testing.T, f *fixture, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(f.records, "version"), []byte(text+"\n"), 0o600))
}

// writesOnVersion makes the fake CLI of the fixture write a file at path when it runs with --version.
func writesOnVersion(t *testing.T, f *fixture, path string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(f.records, "versionwrite"), []byte(path), 0o600))
}

// confinedRanged is the fixture of confined with an adapter that has a version range.
func confinedRanged(t *testing.T) (*fixture, *startingEnforcer) {
	t.Helper()

	f, enforcer := confined(t, "")
	f.spec.Adapter = versionRanged{f.spec.Adapter}
	printsVersion(t, f, "claude 2.1.316")

	return f, enforcer
}

func TestRunner_TheVersionCallOfAConfinedCliRunsUnderTheEnforcerWithAPlanNoWiderThanTheStep(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confinedRanged(t)
	f.spec.Sandbox.DenyPatterns = []string{filepath.Join(f.work, ".env")}

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, enforcer.calls, 2, "the enforcer started the version call, then the step")

	program := filepath.Join(f.records, "claude")
	probe, step := enforcer.calls[0], enforcer.calls[1]
	assert.Equal(t, []string{program, "--version"}, probe.Argv, "the first start is the CLI with --version")
	assert.Equal(t, program, step.Argv[0])
	assert.NotEqual(t, "--version", step.Argv[len(step.Argv)-1], "the second start is the step")
	assert.Equal(t, f.work, probe.Dir)
	assert.Equal(t, "--version", record(t, f.records, "versionargs"), "the CLI ran and got no argument but --version")

	probePlan, stepPlan := enforcer.plans[0], enforcer.plans[1]
	assert.False(t, probePlan.Network, "the version call has no network")
	assert.True(t, probePlan.CloseNetwork, "and its plan closes the network under an enforcer that leaves it open")
	assert.False(t, stepPlan.CloseNetwork)
	assert.Empty(t, probePlan.Domains)
	assert.Zero(t, enforcer.ports[0], "no proxy runs for the version call")
	assert.True(t, stepPlan.Network, "the step keeps its network")
	assert.Positive(t, enforcer.ports[1])

	assert.NotEmpty(t, probePlan.Read)
	assert.Subset(t, stepPlan.Read, probePlan.Read, "the version call reads no path that the step cannot read")
	assert.Subset(t, stepPlan.Write, probePlan.Write, "the version call writes no path that the step cannot write")
	assert.Contains(t, stepPlan.Write, f.work, "the step writes the work folder")
	assert.NotContains(t, probePlan.Write, f.work, "the version call does not")
	assert.NotEmpty(t, probePlan.DenyRead)
	assert.Equal(t, stepPlan.DenyRead, probePlan.DenyRead, "the deny list is the same")
}

func TestRunner_TheVersionCallOfARunWithAnOuterEnforcerRunsUnderTheEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := outerBoxed(t)
	printsVersion(t, f, "2.1.316 (Claude Code)")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, enforcer.calls, 2, "the enforcer started the version call, then the step")
	assert.Equal(t, []string{filepath.Join(f.records, "claude"), "--version"}, enforcer.calls[0].Argv)
	assert.Equal(t, "--version", record(t, f.records, "versionargs"))

	probePlan, stepPlan := enforcer.plans[0], enforcer.plans[1]
	assert.False(t, probePlan.Network)
	assert.True(t, probePlan.CloseNetwork, "the version call closes the network under the outer layer, which leaves it open for the step")
	assert.False(t, stepPlan.CloseNetwork, "the step keeps the network that its own sandbox limits")
	assert.Empty(t, probePlan.Domains)
	assert.Subset(t, stepPlan.Read, probePlan.Read)
	assert.Subset(t, stepPlan.Write, probePlan.Write)
	assert.Contains(t, stepPlan.Write, planned(t, f.config), "the step writes the config folder of the runner")
	assert.NotContains(t, probePlan.Write, planned(t, f.config), "the version call does not")
	assert.Equal(t, stepPlan.DenyRead, probePlan.DenyRead)
}

func TestRunner_AVersionCallThatTheEnforcerCannotStartEndsNotStartedAndRunsNoCode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confinedRanged(t)
	enforcer.startErr = errors.New("the sandbox helper cannot start")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "cannot read the version of claude ("+filepath.Join(f.records, "claude")+" --version: the sandbox helper cannot start: nothing on stderr)")
	assert.Len(t, enforcer.calls, 1, "the enforcer got the version call and no step")
	assert.NoFileExists(t, filepath.Join(f.records, "versionargs"), "the CLI never ran for the version outside the enforcer")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "and the step never ran")
}

func TestRunner_AVersionCallThatExitsWithAnErrorEndsNotStartedWithItsStderr(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confinedRanged(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "versionfail"), nil, 0o600))

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "cannot read the version of claude (")
	assert.Contains(t, got.Note, "exit status 3: no login")
	assert.Len(t, enforcer.calls, 1, "the step never started")
	assert.NoFileExists(t, filepath.Join(f.records, "args"))
}

func TestRunner_AVersionCallOfARunWithNoSandboxRunsWithNoEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Adapter = versionRanged{f.spec.Adapter}
	enforcer := &startingEnforcer{}
	f.spec.Enforcer = enforcer
	printsVersion(t, f, "claude 2.1.316")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, enforcer.calls, "a run with no sandbox plan starts nothing under the enforcer")
	assert.Equal(t, "--version", record(t, f.records, "versionargs"), "the version call ran as it is")
}

func TestRunner_AVersionCallOfAnOuterRunWithNoEnforcerRunsWithNoEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := outerBoxed(t)
	f.spec.Enforcer = nil
	printsVersion(t, f, "2.1.316 (Claude Code)")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, "--version", record(t, f.records, "versionargs"), "the version call ran as it is")
	assert.Contains(t, record(t, f.records, "args"), "--settings", "and the step ran with the sandbox of the CLI")
}

func TestRunner_AVersionCallOfClaudeUnderBubblewrapCannotWriteTheHomeFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	if runtime.GOOS != "linux" {
		t.Skip("the outer layer of Claude is bubblewrap, which runs on Linux only")
	}

	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Sandbox = &agent.SandboxPlan{Work: f.work}
	f.spec.Sandbox.GitDirs = []string{t.TempDir()}

	enforcer := bubblewrap.New(f.spec.Env["PATH"])
	if err := enforcer.Check(); err != nil {
		t.Skip("bubblewrap cannot run on this machine: " + err.Error())
	}

	printsVersion(t, f, claude.New(nil).Profile().MinVersion)

	home := f.spec.Env["HOME"]

	// The positive control: the fake CLI writes under HOME when nothing confines it.
	control := filepath.Join(home, "written-by-the-control")
	writesOnVersion(t, f, control)
	require.NoError(t, exec.CommandContext(t.Context(), filepath.Join(f.records, "claude"), "--version").Run()) //nolint:gosec // the fake CLI that this test installed
	require.FileExists(t, control, "the fake CLI writes the home folder when it is not confined")

	confinedWrite := filepath.Join(home, "written-by-the-version-call")
	writesOnVersion(t, f, confinedWrite)
	f.spec.Enforcer = enforcer

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, "the version call ran under the enforcer and its output was read: "+got.Note)
	assert.NoFileExists(t, confinedWrite, "the version call under the enforcer cannot write the home folder")
}

// localListener returns the port of a local listener, as text, and the channel that gets one value for each connection that it accepts.
func localListener(t *testing.T) (string, <-chan struct{}) {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	accepted := make(chan struct{}, 8)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			accepted <- struct{}{}

			_ = conn.Close()
		}
	}()

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")

	return strconv.Itoa(addr.Port), accepted
}

func TestRunner_TheVersionCallOfClaudeUnderBubblewrapCannotConnectToALocalListener(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	if runtime.GOOS != "linux" {
		t.Skip("the outer layer of Claude is bubblewrap, which runs on Linux only")
	}

	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Sandbox = &agent.SandboxPlan{Work: f.work}
	f.spec.Sandbox.GitDirs = []string{t.TempDir()}

	enforcer := bubblewrap.New(f.spec.Env["PATH"])
	if err := enforcer.Check(); err != nil {
		t.Skip("bubblewrap cannot run on this machine: " + err.Error())
	}

	printsVersion(t, f, claude.New(nil).Profile().MinVersion)

	port, accepted := localListener(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "versionconnect"), []byte(port), 0o600))

	// The positive control: the fake CLI connects to the listener when nothing confines it.
	require.NoError(t, exec.CommandContext(t.Context(), filepath.Join(f.records, "claude"), "--version").Run()) //nolint:gosec // the fake CLI that this test installed

	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "the fake CLI did not connect when it was not confined")
	}

	f.spec.Enforcer = enforcer

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, "the version call ran under the enforcer and its output was read: "+got.Note)

	select {
	case <-accepted:
		assert.Fail(t, "the version call under the enforcer connected to a local listener")
	default:
	}
}

func TestRunner_TheVersionCallOfAConfinedCliWritesOnlyTheTempFolderAndTheRunFolderBesideTheSystemPaths(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confinedRanged(t)

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, enforcer.plans, 2)

	probe, step := enforcer.plans[0], enforcer.plans[1]
	temp := planned(t, filepath.Dir(enforcer.login))

	require.Len(t, probe.Write, len(sandbox.SystemWrite())+2, "the system paths, the temp folder and the run folder, no other path: %q", probe.Write)
	assert.Subset(t, probe.Write, sandbox.SystemWrite())
	assert.Contains(t, probe.Write, temp, "the temp folder of the run, which holds the login folder, is writable")
	assert.Contains(t, step.Write, temp)

	var runDirs []string

	for _, path := range probe.Write {
		if strings.HasPrefix(filepath.Base(path), "beehest-run-") {
			runDirs = append(runDirs, path)
		}
	}

	require.Len(t, runDirs, 1, "the run folder is writable: %q", probe.Write)
	assert.Contains(t, step.Write, runDirs[0])
}

func TestRunner_TheVersionCallOfAConfinedCliGetsTheEnvironmentOfTheStepAndNothingOfTheEngine(t *testing.T) {
	t.Setenv("BEEHEST_ENGINE_ONLY", "leak")

	f, enforcer := confinedRanged(t)

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, enforcer.calls, 2)

	probe, step := enforcer.calls[0].Env, enforcer.calls[1].Env
	assert.NotEmpty(t, probe, "the version call gets the allow-listed environment, not the one of the engine")
	assert.Subset(t, step, probe, "and every variable of it is one that the step gets")
	assert.NotContains(t, probe, "BEEHEST_ENGINE_ONLY=leak")
	assert.Contains(t, probe, "PATH="+f.spec.Env["PATH"])
}

func TestRunner_AProcessThatTheVersionCallLeavesBehindIsKilledBeforeTheStepStarts(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confinedRanged(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "versionleftover"), nil, 0o600))

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	pid, err := strconv.Atoi(record(t, f.records, "versionpid"))
	require.NoError(t, err)

	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) }) //nolint:errcheck // the process may be gone already

	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }, 10*time.Second, 20*time.Millisecond,
		"the process that the version call started in the background is still alive")
}

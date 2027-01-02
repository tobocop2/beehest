//go:build linux

package agent_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// scopeUnit is the scope name that the tests give to a run. It names a folder of the cgroup tree of the user, so each test process has its own.
var scopeUnit = fmt.Sprintf("p2e-agent-scope-%d", os.Getpid())

// installScope puts a fake systemd-run and a fake systemctl in the folder of the fake agent, which install put first on PATH. systemd-run logs its arguments
// to run.log and runs the command after "--"; systemctl logs its arguments to ctl.log.
func installScope(t *testing.T, records string) {
	t.Helper()

	run := "#!/bin/sh\necho \"$@\" >> \"$(dirname \"$0\")/run.log\"\n" + proctest.StandingScopes(t, records) +
		"while [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	ctl := "#!/bin/sh\necho \"$@\" >> \"$(dirname \"$0\")/ctl.log\"\n"

	require.NoError(t, exectest.Write(filepath.Join(records, "systemd-run"), run))
	require.NoError(t, exectest.Write(filepath.Join(records, "systemctl"), ctl))
}

// standingScope makes the scope of a unit stand, as the systemd-run of installScope does, for an enforcer that starts its command without systemd-run.
func standingScope(t *testing.T, records string) func(unit string) {
	t.Helper()

	text := proctest.StandingScopes(t, records)

	return func(unit string) {
		assert.NoError(t, exec.CommandContext(t.Context(), "sh", "-c", text, "sh", "--unit="+unit).Run()) //nolint:gosec // the text of the test helper
	}
}

// callsOf returns the calls that a fake of installScope logged to the file name, or none when it never ran.
func callsOf(t *testing.T, records, name string) []string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(records, name)) //nolint:gosec // a path inside the test folder
	if os.IsNotExist(err) {
		return nil
	}

	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// stopCall is the call that stops the scope of unit.
func stopCall(unit string) string {
	return "--user kill --kill-whom=all --signal=SIGKILL " + unit + ".scope"
}

// scoped is a fixture whose run has a scope and fake systemd programs.
func scoped(t *testing.T, mode string) *fixture {
	t.Helper()

	f := newFixture(t, "claude", claude.Name, mode)
	installScope(t, f.records)
	f.spec.Scope = scopeUnit

	return f
}

func TestRun_AReapedRunStopsItsScopeAfterTheCliExits(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited}, got)

	started := callsOf(t, f.records, "run.log")
	require.Len(t, started, 2, "a probe, then the scope of the CLI")
	assert.Contains(t, started[1], "--unit="+scopeUnit+" ", "the CLI started in the scope")
	assert.Contains(t, started[1], filepath.Join(f.records, "claude"))
	assert.Equal(t, "do the step", record(t, f.records, "stdin"), "the prompt reached the CLI through the scope")
	assert.Equal(t, []string{stopCall(scopeUnit)}, callsOf(t, f.records, "ctl.log"), "the run stopped the scope after the CLI exited")
}

func TestRun_AReapedRunStopsItsScopeOnCancel(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "holdgrand")
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		for !fileExists(filepath.Join(f.records, "grandchild")) {
			time.Sleep(20 * time.Millisecond)
		}

		cancel()
	}()

	got := agent.Runner{}.Run(ctx, f.spec)

	assert.Equal(t, agent.OutcomeCancelled, got.Outcome)
	assert.Equal(t, []string{stopCall(scopeUnit)}, callsOf(t, f.records, "ctl.log"), "a canceled run still stops its scope")
}

func TestRun_AReapedRunStopsItsScopeOnIdleTimeout(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "silent")
	f.spec.IdleTimeout = 7 * time.Second
	clock := &fakeClock{}

	go func() {
		for !fileExists(filepath.Join(f.records, "args")) { // the agent is running
			time.Sleep(10 * time.Millisecond)
		}

		clock.fireNow()
	}()

	got := agent.Runner{AfterFunc: clock.AfterFunc}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeIdle, got.Outcome)
	assert.Equal(t, []string{stopCall(scopeUnit)}, callsOf(t, f.records, "ctl.log"), "an idle run stops its scope")
}

func TestRun_AScopeThatCannotStartDoesNotStartTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "")
	require.NoError(t, exectest.Write(filepath.Join(f.records, "systemd-run"), "#!/bin/sh\necho 'Failed to connect to bus: No medium found' >&2\nexit 1\n"))

	var pids []int

	f.spec.OnStart = func(pid int, _ string) { pids = append(pids, pid) }

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "the step needs a systemd user scope")
	assert.Contains(t, got.Note, "agents.reap_leftovers = False")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the CLI did not run")
	assert.Empty(t, pids, "no process started")
	assert.NoFileExists(t, filepath.Join(f.records, "ctl.log"), "a scope that never started has nothing to stop")
}

func TestRun_AnEmptyScopeStartsNoScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "")
	f.spec.Scope = ""

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited}, got)
	assert.FileExists(t, filepath.Join(f.records, "args"), "the CLI ran")
	assert.NoFileExists(t, filepath.Join(f.records, "run.log"), "no scope started")
	assert.NoFileExists(t, filepath.Join(f.records, "ctl.log"), "no scope stopped")
}

func TestRun_AFailedScopeStopIsNamedInTheNote(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "fail")
	require.NoError(t, exectest.Write(filepath.Join(f.records, "systemctl"), "#!/bin/sh\necho 'Failed to kill: Access denied' >&2\nexit 1\n"))

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, "a stop that failed does not change the outcome")
	assert.Equal(t, 7, got.ExitCode, "or the exit code of the CLI")
	assert.Contains(t, got.Note, "the scope of the run did not stop, so a process of the run may still run")
	assert.Contains(t, got.Note, "Access denied")
}

func TestRun_AServedRunGivesItsServerAScopeOfItsOwnAndStopsBothScopes(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "")
	withServer(t, f, nil)
	reported := reportsOf(f)

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, got.Note)
	require.Len(t, *reported, 2, "the server, then the step")

	server, step := (*reported)[0], (*reported)[1]
	assert.True(t, strings.HasPrefix(server.scope, "beehest-"), "the server has a scope with a new name: %q", server.scope)
	assert.Equal(t, scopeUnit, step.scope, "the step has the scope of the run")
	assert.Equal(t, []string{stopCall(scopeUnit), stopCall(server.scope)}, callsOf(t, f.records, "ctl.log"), "the end of the run stops the step, then its server")

	started := strings.Join(callsOf(t, f.records, "run.log"), "\n")
	assert.Regexp(t, "--unit="+server.scope+" .* serve [0-9]+", started, "the server started in the scope that the run reported")
}

func TestRun_AServedRunNamesEachScopeThatDoesNotStop(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "")
	withServer(t, f, nil)
	require.NoError(t, exectest.Write(filepath.Join(f.records, "systemctl"), "#!/bin/sh\necho \"denied $5\" >&2\nexit 1\n"))

	reported := reportsOf(f)
	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, *reported, 2)

	for _, process := range *reported {
		assert.Contains(t, got.Note, "denied "+process.scope+".scope")
	}
}

func TestRun_AModelsServerWhoseScopeDoesNotStopKeepsTheStepFromStarting(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	installScope(t, f.records)
	enforcer.onScope = standingScope(t, f.records)
	f.spec.Scope, f.spec.Model = scopeUnit, "p/m"
	withServer(t, f, map[string]string{"models": "p/m http://127.0.0.1:9999/v1\n"})
	require.NoError(t, exectest.Write(filepath.Join(f.records, "systemctl"), "#!/bin/sh\necho 'Access denied' >&2\nexit 1\n"))

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "Access denied")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran beside a server that may still run")
}

func TestRun_AScopeThatIsNotLoadedAfterTheRunIsNoFailure(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := scoped(t, "")
	require.NoError(t, exectest.Write(filepath.Join(f.records, "systemctl"), "#!/bin/sh\necho 'Failed to kill unit: Unit x.scope not loaded.' >&2\nexit 1\n"))

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited}, got, "the scope ended with the CLI, so there is nothing to report")
}

func TestRun_AConfinedRunGivesTheEnforcerItsScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "chatter")
	installScope(t, f.records)
	f.spec.Scope = scopeUnit

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, enforcer.calls, 1, "the step")
	assert.Equal(t, scopeUnit, enforcer.calls[0].Scope, "the enforcer of the step starts its child in the scope of the run")
	assert.Equal(t, []string{stopCall(scopeUnit)}, callsOf(t, f.records, "ctl.log"), "the run stops the scope after the CLI exits")
	assert.NoFileExists(t, filepath.Join(f.records, "run.log"), "the starter of the run did not scope the command itself: the enforcer does")
}

func TestRun_AConfinedRunWithNoScopeHasTheSandboxOfARunWithOne(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "chatter")
	installScope(t, f.records)

	var plans []string

	runFolder := regexp.MustCompile(`beehest-run-\d+`)

	for _, scope := range []string{scopeUnit, ""} {
		f.spec.Scope = scope

		got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

		require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
		require.Equal(t, scope, enforcer.cmd.Scope)

		plan := fmt.Sprintf("a proxy port: %t, %+v", enforcer.port > 0, enforcer.plan)
		require.Contains(t, plan, f.work)

		plan = strings.ReplaceAll(plan, filepath.Dir(enforcer.login), "the login folder of the run")
		plans = append(plans, runFolder.ReplaceAllString(plan, "the folder of the run"))
	}

	assert.Len(t, enforcer.calls, 2, "the enforcer started both runs")
	assert.Equal(t, plans[0], plans[1], "the reads, the writes and the network of the step do not depend on the scope")
}

func TestRun_AServerThatLosesItsPortHasItsScopeStoppedBeforeTheNextServer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	installScope(t, f.records)
	f.spec.Scope = scopeUnit
	withServer(t, f, nil)
	reported, replaced := reportsOf(f), replacedOf(f)
	f.spec.Enforcer = taking(t, enforcer, func(server int) bool { return server == 1 })

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.NotEmpty(t, *replaced)

	lost := (*reported)[0].scope
	require.NotEmpty(t, lost)
	assert.Equal(t, stopCall(lost), callsOf(t, f.records, "ctl.log")[0], "the scope of the replaced server stops first")
}

func TestRun_AReplacedServerWhoseScopeDoesNotStopIsNotReportedAsReplaced(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	installScope(t, f.records)
	enforcer.onScope = standingScope(t, f.records)
	f.spec.Scope = scopeUnit
	withServer(t, f, nil)
	require.NoError(t, exectest.Write(filepath.Join(f.records, "systemctl"), "#!/bin/sh\necho 'Access denied' >&2\nexit 1\n"))
	replaced := replacedOf(f)
	f.spec.Enforcer = taking(t, enforcer, func(server int) bool { return server == 1 })

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Empty(t, *replaced, "a server that may still run keeps its record")
	assert.Contains(t, got.Note, "Access denied")
}

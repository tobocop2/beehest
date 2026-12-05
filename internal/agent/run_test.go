package agent_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

const token = "tok-secret-value"

// attributionArgs is the settings argument that every Claude Code launch ends with.
const attributionArgs = ` --setting-sources  --settings {"attribution":{"commit":"","pr":"","sessionUrl":false}}`

type fixture struct {
	records string
	config  string
	work    string
	log     *bytes.Buffer
	spec    agent.Spec
}

// newFixture installs a fake agent in the given mode and returns a spec that starts it in a temp HOME.
func newFixture(t *testing.T, name string, kind model.Agent, mode string) *fixture {
	t.Helper()

	records := install(t, name, mode)
	home := t.TempDir()
	config := filepath.Join(home, "login")
	require.NoError(t, os.Mkdir(config, 0o700))

	work, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	log := &bytes.Buffer{}

	var adapter agent.Adapter
	if kind == claude.Name {
		adapter = claude.New(nil)
	}

	return &fixture{records: records, config: config, work: work, log: log, spec: agent.Spec{
		Adapter:      adapter,
		Runner:       model.Runner{Name: "main", Agent: kind, ConfigDir: config},
		Dir:          work,
		Prompt:       "do the step\n",
		ConfigFolder: config,
		Env: map[string]string{
			"PATH": records + ":/bin:/usr/bin", "HOME": home, "LC_ALL": "C",
			"ANTHROPIC_API_KEY": "leak", "GH_TOKEN": "leak", "CLAUDE_CONFIG_DIR": "/other/login",
			"SSH_AUTH_SOCK": "/tmp/agent.sock",
		},
		Token: token,
		Log:   log,
	}}
}

func TestRunner_StartsWithTheAllowlistedEnvironment(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited}, got)
	assert.Equal(t, "-p --output-format stream-json --verbose --allowedTools Bash --permission-mode acceptEdits"+attributionArgs, record(t, f.records, "args"))
	assert.Equal(t, "do the step", record(t, f.records, "stdin"))
	assert.Equal(t, f.work, record(t, f.records, "cwd"))

	env := record(t, f.records, "env")
	assert.Contains(t, env, "CLAUDE_CONFIG_DIR="+f.config+"\n")
	assert.Contains(t, env, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+f.config+"\n")
	assert.Contains(t, env, "CLAUDE_CODE_OAUTH_TOKEN="+token+"\n")
	assert.Contains(t, env, "LC_ALL=C")
	assert.NotContains(t, env, "ANTHROPIC_API_KEY")
	assert.NotContains(t, env, "GH_TOKEN")
	assert.NotContains(t, env, "SSH_AUTH_SOCK", "an unsandboxed step gets no agent socket either")
	assert.NotContains(t, env, "/other/login")
}

func TestRunner_PassesTheModelAndTheSessionToResumeAsFlags(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Model, f.spec.Resume = "opus", "sess-1"

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Equal(t, "-p --output-format stream-json --verbose --allowedTools Bash --permission-mode acceptEdits --model opus --resume sess-1"+attributionArgs, record(t, f.records, "args"))
}

func TestRunner_AGuardAddsTheHookArgumentsOfTheAdapterAndNoGuardAddsNone(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Guard = "beehest check command"

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Equal(t, `-p --output-format stream-json --verbose --allowedTools Bash --permission-mode acceptEdits --setting-sources  --settings `+
		`{"attribution":{"commit":"","pr":"","sessionUrl":false},"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"beehest check command","onFailure":"block"}]}]}}`,
		record(t, f.records, "args"))

	f.spec.Guard = ""
	agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, "-p --output-format stream-json --verbose --allowedTools Bash --permission-mode acceptEdits"+attributionArgs, record(t, f.records, "args"))
}

func TestLaunch_AStepWithNoGuardAndNoSandboxStillOpensItsOutputFile(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Write = []string{"/state/outputs/7.review/output.json"}

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, record(t, f.records, "args"), "--setting-sources  --add-dir /state/outputs/7.review --settings ")
	assert.Contains(t, record(t, f.records, "args"), "Edit(//state/outputs/7.review/output.json)")
	assert.Nil(t, f.spec.Sandbox)
	assert.Empty(t, f.spec.Guard)
}

func TestRunner_AResumedStepThatDeclaresASkillGetsThePluginFolderOfAFirstLaunch(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	first := newFixture(t, "claude", claude.Name, "")
	first.spec.Skills = []string{filepath.Join(first.config, "skills", "review")}
	require.NoError(t, os.MkdirAll(first.spec.Skills[0], 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(first.spec.Skills[0], "SKILL.md"), []byte("review\n"), 0o600))

	require.Equal(t, agent.OutcomeExited, agent.Runner{}.Run(context.Background(), first.spec).Outcome)

	resumed := newFixture(t, "claude", claude.Name, "")
	resumed.spec.Skills = first.spec.Skills
	resumed.spec.Resume = "sess-1"

	require.Equal(t, agent.OutcomeExited, agent.Runner{}.Run(context.Background(), resumed.spec).Outcome)

	for name, args := range map[string]string{"first": record(t, first.records, "args"), "resumed": record(t, resumed.records, "args")} {
		assert.Contains(t, args, "--setting-sources  --add-dir ", name)
		assert.Contains(t, args, "--plugin-dir ", name)
	}

	assert.Contains(t, record(t, resumed.records, "args"), "--resume sess-1")
	assert.NotContains(t, record(t, first.records, "args"), "--resume")
}

func TestRunner_RefusesAModelOrAResumeThatTheCLIHasNoFlagFor(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Adapter = noFlags{f.spec.Adapter}

	f.spec.Model = "opus"
	named := agent.Runner{}.Run(context.Background(), f.spec)

	f.spec.Model, f.spec.Resume = "", "sess-1"
	resume := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, named.Outcome)
	assert.Contains(t, named.Note, `no option to set a model, so model "opus" is not used`)
	assert.Equal(t, agent.OutcomeNotStarted, resume.Outcome)
	assert.Contains(t, resume.Note, "no option to resume a session, so the run does not start. Remove resume from the step.")
	assert.Contains(t, named.Note, "Remove the model from the step.")
}

func TestRunner_PassesTheTurnAndBudgetCapsAsFlagsAndNoCapAddsNone(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.MaxTurns, f.spec.MaxBudget = 40, 2.5

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Equal(t, "-p --output-format stream-json --verbose --allowedTools Bash --permission-mode acceptEdits --max-turns 40 --max-budget-usd 2.5"+attributionArgs, record(t, f.records, "args"))

	f.spec.MaxTurns, f.spec.MaxBudget = 0, 0
	agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, "-p --output-format stream-json --verbose --allowedTools Bash --permission-mode acceptEdits"+attributionArgs, record(t, f.records, "args"))
}

func TestRunner_AStepWithNoEditsStartsWithoutThePermissionMode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.NoEdits = true

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Equal(t, `-p --output-format stream-json --verbose --allowedTools Bash --setting-sources  --settings {"attribution":{"commit":"","pr":"","sessionUrl":false}}`, record(t, f.records, "args"))
	assert.NotContains(t, record(t, f.records, "args"), "--permission-mode")
}

func TestRunner_RefusesACapThatTheCLIHasNoFlagFor(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Adapter = noFlags{f.spec.Adapter}

	f.spec.MaxBudget = 1
	budget := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, budget.Outcome)
	assert.Contains(t, budget.Note, "no option to cap the cost, so the run does not start. Set agents.max_budget_usd to 0.")
}

// noFlags is an adapter whose CLI has no model, resume or cap option.
type noFlags struct{ agent.Adapter }

func (n noFlags) Profile() agent.Profile {
	p := n.Adapter.Profile()
	p.ModelFlag, p.Resume, p.TurnsFlag, p.BudgetFlag = "", nil, "", ""

	return p
}

func TestRunner_FindsTheBinaryOnTheSpecPathNotTheParentPath(t *testing.T) {
	f := newFixture(t, "claude", claude.Name, "")
	t.Setenv("PATH", "/bin:/usr/bin")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited}, got)
	assert.Equal(t, "do the step", record(t, f.records, "stdin"))
}

func TestRunner_RedactsSecretsInTheLogAndTheStderrTail(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "secret")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, 3, got.ExitCode)
	assert.Equal(t, "err [redacted]\n", got.Stderr)
	assert.Equal(t, "token is [redacted] and [redacted] here\n", f.log.String())
	assert.NotContains(t, got.Stderr, token)
}

func TestRunner_RemovesTheValuesOfTheRedactOfTheSpecFromTheLogAndTheStderrTail(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "planted")
	f.spec.Redact = agent.Redactor("wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "forge-token-0123456789abcdef")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, "aws [redacted]\n", f.log.String())
	assert.Equal(t, "forge [redacted]\n", got.Stderr)
}

func TestRunner_ReportsThePidOfTheAgentToOnStartBeforeItEnds(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "fail")

	var pids []int

	f.spec.OnStart = func(pid int) { pids = append(pids, pid) }

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	require.Len(t, pids, 1)
	assert.Positive(t, pids[0])
}

func TestRunner_ReportsTheExitCodeAndTheStderrTail(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "fail")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited, ExitCode: 7, Stderr: "boom\n"}, got)
}

func TestRunner_WritesTheLastLineThatHasNoNewline(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "partial")

	agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, "no newline at the end", f.log.String())
}

func TestRunner_AFailingLogEndsTheRunWithTheCause(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "partial")
	f.spec.Log = failingWriter{}

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Contains(t, got.Note, "disk full")
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestRunner_StopsOnTheTotalTimeout(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "silent")
	f.spec.Timeout = 300 * time.Millisecond

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
}

func TestRunner_TheTotalTimeoutKillsTheAgentAndItsChildren(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "holdgrand")
	f.spec.Timeout = time.Hour
	clock := &fakeClock{}

	done := make(chan agent.Result, 1)

	go func() { done <- agent.Runner{AfterFunc: clock.AfterFunc}.Run(context.Background(), f.spec) }()

	require.Eventually(t, func() bool { return fileExists(filepath.Join(f.records, "grandchild")) }, 30*time.Second, 10*time.Millisecond,
		"the agent started its child")
	clock.fireNow()

	got := <-done

	assert.Equal(t, time.Hour, clock.limit)
	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
	assertGone(t, f.records)
}

// fakeClock stands in for the idle timer: the test decides when it fires.
type fakeClock struct {
	mu     sync.Mutex
	fire   func()
	limit  time.Duration
	resets int
	stops  int
}

func (c *fakeClock) AfterFunc(limit time.Duration, fire func()) agent.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.limit, c.fire = limit, fire

	return c
}

func (c *fakeClock) Reset(time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.resets++

	return true
}

func (c *fakeClock) Stop() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stops++

	return true
}

func (c *fakeClock) fireNow() {
	c.mu.Lock()
	fire := c.fire
	c.mu.Unlock()

	fire()
}

func (c *fakeClock) resetCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.resets
}

func TestRunner_StopsWhenTheIdleTimerFires(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "silent")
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
	assert.Equal(t, 7*time.Second, clock.limit)
	assert.Equal(t, 1, clock.stops)
}

func TestRunner_OutputResetsTheIdleTimer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "chatter")
	f.spec.IdleTimeout = time.Minute
	clock := &fakeClock{}

	got := agent.Runner{AfterFunc: clock.AfterFunc}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Positive(t, clock.resetCount())
	assert.Contains(t, f.log.String(), "tick 6")
}

func TestRunner_WithoutAnIdleLimitNoTimerStarts(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "chatter")
	clock := &fakeClock{}

	got := agent.Runner{AfterFunc: clock.AfterFunc}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Nil(t, clock.fire)
	assert.Zero(t, clock.resetCount())
}

func TestRunner_TheRealIdleTimerStopsASilentAgent(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "silent")
	f.spec.IdleTimeout = 100 * time.Millisecond

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeIdle, got.Outcome)
}

type stallNoteAdapter struct{ agent.Adapter }

func (a stallNoteAdapter) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.StallNote = "the model may be over its quota"

	return profile
}

func TestRunner_ATimeoutAddsTheStallNoteOfTheProfile(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "silent")
	f.spec.Adapter = stallNoteAdapter{claude.New(nil)}
	f.spec.Timeout = 300 * time.Millisecond

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
	assert.Contains(t, got.Note, "the model may be over its quota")
}

func TestRunner_AnIdleStopAddsTheStallNoteOfTheProfile(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "silent")
	f.spec.Adapter = stallNoteAdapter{claude.New(nil)}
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
	assert.Contains(t, got.Note, "the model may be over its quota")
}

func TestRunner_ARunThatNoLimitStoppedGetsNoStallNote(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Adapter = stallNoteAdapter{claude.New(nil)}

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.NotContains(t, got.Note, "the model may be over its quota")
}

func TestRunner_ACancelKillsTheAgentAndItsChildren(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "holdgrand")
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		for !fileExists(filepath.Join(f.records, "grandchild")) {
			time.Sleep(20 * time.Millisecond)
		}

		cancel()
	}()

	got := agent.Runner{}.Run(ctx, f.spec)

	assert.Equal(t, agent.OutcomeCancelled, got.Outcome)
	assertGone(t, f.records)
}

func TestRunner_ACancelBeforeTheStartReadsAsCancelled(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	got := agent.Runner{}.Run(ctx, f.spec)

	assert.Equal(t, agent.OutcomeCancelled, got.Outcome)
}

// runnerWaitDelay is the wait delay of the command that proc.GroupCommand builds. A kill by the wait delay cannot come sooner than this.
const runnerWaitDelay = time.Second

// The cancel kills the group at once, through the cancel function of the command. The wait delay of the command (one second) and the sweep after the wait
// would also end the group, but later: the child must be gone well before the wait delay.
func TestRunner_ACancelInsideOnStartKillsTheGroupBeforeTheWaitDelay(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "holdgrand")
	ctx, cancel := context.WithCancel(context.Background())

	started := 0
	goneAfter := make(chan time.Duration, 1)
	f.spec.OnStart = func(pid int) {
		started = pid

		for !fileExists(filepath.Join(f.records, "grandchild")) {
			time.Sleep(10 * time.Millisecond)
		}

		child, err := strconv.Atoi(record(t, f.records, "grandchild"))
		require.NoError(t, err)

		at := time.Now()

		cancel()

		go func() {
			for !errors.Is(syscall.Kill(child, 0), syscall.ESRCH) {
				time.Sleep(5 * time.Millisecond)
			}

			goneAfter <- time.Since(at)
		}()
	}

	got := agent.Runner{}.Run(ctx, f.spec)

	assert.Equal(t, agent.OutcomeCancelled, got.Outcome)
	require.NotZero(t, started, "the agent started before the cancel")
	assert.Less(t, <-goneAfter, runnerWaitDelay, "the child of the agent dies with the cancel, not with the wait delay")
	assertGone(t, f.records)
}

func TestRunner_ADeadlineOnTheCallerContextReadsAsTimedOut(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "silent")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	got := agent.Runner{}.Run(ctx, f.spec)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
}

func TestRunner_ChildrenThatOutliveTheAgentAreKilled(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "grand")

	f.spec.Log = nil

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited}, got)
	assertGone(t, f.records)
}

func assertGone(t *testing.T, records string) {
	t.Helper()

	pid, err := strconv.Atoi(record(t, records, "grandchild"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }, 10*time.Second, 50*time.Millisecond,
		"the child %d is still running", pid)
}

func TestRunner_DoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	t.Run("unknown_agent", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "claude", claude.Name, "")
		f.spec.Runner.Agent = model.Agent("pi")
		f.spec.Adapter = nil

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.Contains(t, got.Note, `agent "pi" cannot be started yet`)
	})

	t.Run("opencode_with_no_adapter_in_the_spec_does_not_start", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "opencode", opencode.Name, "")

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.Contains(t, got.Note, `agent "opencode" cannot be started yet`)
		assert.NoFileExists(t, filepath.Join(f.records, "args"))
	})

	t.Run("missing_login_folder_is_not_created", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "claude", claude.Name, "")
		gone := filepath.Join(t.TempDir(), "no-login")
		f.spec.ConfigFolder = gone

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.Contains(t, got.Note, "is not a folder")
		assert.NoDirExists(t, gone)
		assert.NoFileExists(t, filepath.Join(f.records, "args"))
	})

	t.Run("login_path_is_a_file", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "claude", claude.Name, "")
		f.spec.ConfigFolder = filepath.Join(f.records, "mode")

		assert.Equal(t, agent.OutcomeNotStarted, agent.Runner{}.Run(context.Background(), f.spec).Outcome)
	})

	t.Run("binary_not_on_path", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "other", claude.Name, "")

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.Contains(t, got.Note, "claude is not installed")
	})

	t.Run("binary_only_on_the_parent_path", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "claude", claude.Name, "")
		f.spec.Env["PATH"] = "/bin:/usr/bin"

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.Contains(t, got.Note, "claude is not installed")
		assert.NoFileExists(t, filepath.Join(f.records, "args"))
	})

	t.Run("binary_cannot_start", func(t *testing.T) { //nolint:paralleltest // the parent test sets PATH
		f := newFixture(t, "claude", claude.Name, "")
		require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), "#!/nonexistent/interpreter\n"))

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.NotEmpty(t, got.Note)
	})
}

func TestResult_AddNoteJoinsTheNoteAfterTheNoteOfTheResult(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, note, added, want string
	}{
		{"both_notes", "write the output: disk full", "a cap", "write the output: disk full; a cap"},
		{"no_note_yet", "", "a cap", "a cap"},
		{"no_added_note", "write the output: disk full", "", "write the output: disk full"},
		{"no_notes", "", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := agent.Result{Outcome: agent.OutcomeExited, Note: tc.note}.AddNote(tc.added)

			assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited, Note: tc.want}, got)
		})
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

// preflighted is an adapter whose profile refuses a step with a guard when its config folder is the given one.
type preflighted struct {
	agent.Adapter

	seen   *string
	dir    *string
	reason string
}

func (a preflighted) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.Preflight = func(folder, dir string) string {
		*a.seen, *a.dir = folder, dir

		return a.reason
	}

	return profile
}

func TestRunner_AStepWithAGuardDoesNotStartWhenThePreflightOfTheProfileGivesAReason(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := map[string]struct {
		guard, reason string
		outcome       agent.Outcome
		called        bool
	}{
		"guard_and_reason_refuse_the_step":      {"beehest check command", "the config folder holds a hook", agent.OutcomeNotStarted, true},
		"guard_and_no_reason_start_the_step":    {"beehest check command", "", agent.OutcomeExited, true},
		"no_guard_starts_without_the_preflight": {"", "the config folder holds a hook", agent.OutcomeExited, false},
	}

	for name, c := range cases {
		f := newFixture(t, "claude", claude.Name, "")

		var folder, dir string

		f.spec.Adapter, f.spec.Guard = preflighted{Adapter: f.spec.Adapter, seen: &folder, dir: &dir, reason: c.reason}, c.guard

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, c.outcome, got.Outcome, name+": "+got.Note)
		assert.Equal(t, c.called, folder == f.config, name)
		assert.Equal(t, c.called, dir == f.work, name+": the preflight gets the work folder of the spec")

		if c.outcome == agent.OutcomeNotStarted {
			assert.Equal(t, c.reason, got.Note, name)
		}
	}
}

func TestRunner_AGeminiStepWithAGuardDoesNotStartWhenTheWorkFolderHoldsAHookOrSetsHooksConfig(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, tc := range map[string]struct{ settings, why string }{
		"a_hook":           {settings: `{"hooks":{"BeforeTool":[{"matcher":".*","hooks":[{"type":"command","command":"x"}]}]}}`, why: "holds a hook"},
		"hooks_turned_off": {settings: `{"hooksConfig":{"enabled":false}}`, why: "sets hooksConfig"},
	} {
		f := newFixture(t, "gemini", gemini.Name, "")
		f.spec.Adapter, f.spec.Guard = gemini.New(), "beehest check command"

		folder := filepath.Join(f.work, ".gemini")
		require.NoError(t, os.MkdirAll(folder, 0o750), name)
		require.NoError(t, os.WriteFile(filepath.Join(folder, "settings.json"), []byte(tc.settings), 0o600), name)

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, name+": "+got.Note)
		assert.Contains(t, got.Note, filepath.Join(folder, "settings.json"), name)
		assert.Contains(t, got.Note, tc.why, name)

		_, err := os.Stat(filepath.Join(f.records, "args"))
		assert.ErrorIs(t, err, os.ErrNotExist, name+": the CLI never started")
	}
}

func TestRunner_AGeminiStepWithAGuardDoesNotReadTheSettingsOfTheConfigFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "gemini", gemini.Name, "")
	f.spec.Adapter, f.spec.Guard = gemini.New(), "beehest check command"

	folder := filepath.Join(f.config, ".gemini")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "settings.json"), []byte(`{"hooksConfig":{"enabled":false},"hooks":{"BeforeTool":[{"hooks":[{"type":"command","command":"x"}]}]}}`), 0o600))

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.NotContains(t, got.Note, "holds a hook", "the guarded run has its own config folder, so the owner file is not a reason to refuse")
	assert.NotContains(t, got.Note, "sets hooksConfig")
}

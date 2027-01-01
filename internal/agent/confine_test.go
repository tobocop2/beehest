package agent_test

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// confining is an adapter whose CLI has no sandbox of its own.
type confining struct{ agent.Adapter }

func (a confining) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.Confine = true
	profile.Seed = []string{"settings.json"}

	return profile
}

// openCodeLike is an adapter that has the profile and the confined launch of OpenCode and runs the fake CLI of the fixture.
type openCodeLike struct{ agent.Adapter }

func (openCodeLike) Profile() agent.Profile {
	profile := opencode.New().Profile()
	profile.Binary = "claude"

	return profile
}

func (openCodeLike) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	return opencode.New().Sandbox(plan, in)
}

// startingEnforcer starts the command of the runner as it is, in its own process group, and keeps what the runner asked of it. It confines nothing.
type startingEnforcer struct {
	// onScope gets the scope name of each start. Nil means that no test needs it.
	onScope func(unit string)

	plan sandbox.Plan
	port int
	cmd  sandbox.Command
	// calls and plans hold every start in order: the call that reads the version, then the call of the step.
	calls    []sandbox.Command
	plans    []sandbox.Plan
	ports    []int
	startErr error
	// login is the config folder that the CLI got, and seeded the text of its settings.json at the start.
	login, seeded string
	// loginFiles are the files of that folder at the start, by path inside it, in sorted order.
	loginFiles []string
	// configSeen is the text of opencode/opencode.json under the XDG_CONFIG_HOME that the CLI got, or "" when that folder had none.
	configSeen string
}

func (*startingEnforcer) Name() string { return "starting" }
func (*startingEnforcer) Check() error { return nil }
func (*startingEnforcer) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 0, errors.ErrUnsupported
}

func (e *startingEnforcer) Start(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (*exec.Cmd, error) {
	e.plan, e.port, e.cmd = plan, port, cmd
	e.calls, e.plans, e.ports = append(e.calls, cmd), append(e.plans, plan), append(e.ports, port)

	if e.onScope != nil {
		e.onScope(cmd.Scope)
	}

	var configHome string

	for _, pair := range cmd.Env {
		if value, ok := strings.CutPrefix(pair, "CLAUDE_CONFIG_DIR="); ok {
			e.login = value
		}

		if value, ok := strings.CutPrefix(pair, "XDG_CONFIG_HOME="); ok {
			configHome = value
		}
	}

	if raw, err := os.ReadFile(filepath.Join(e.login, "settings.json")); err == nil {
		e.seeded = string(raw)
	}

	e.loginFiles = filesOf(e.login)

	if configHome != "" {
		if raw, err := os.ReadFile(filepath.Join(configHome, "opencode", "opencode.json")); err == nil { //nolint:gosec // a path that the run of the test made
			e.configSeen = string(raw)
		}
	}

	if e.startErr != nil {
		return nil, e.startErr
	}

	child := proc.GroupCommand(ctx, cmd.Argv[0], cmd.Argv[1:], cmd.Dir)
	child.Env, child.Stdin, child.Stdout, child.Stderr = cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr

	return child, child.Start()
}

// filesOf returns the path of each file below the folder, in sorted order. It is nil for a folder that does not exist.
func filesOf(folder string) []string {
	var names []string

	_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error { //nolint:errcheck // a folder that cannot be read has no files here
		if err == nil && !entry.IsDir() {
			names = append(names, strings.TrimPrefix(path, folder+"/"))
		}

		return err
	})

	return names
}

// listening reports whether something accepts a connection on the port of the local host.
func listening(t *testing.T, port int) bool {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}

	require.NoError(t, conn.Close())

	return true
}

// confined is a fixture whose CLI has no sandbox of its own and whose run has a sandbox and the enforcer.
func confined(t *testing.T, mode string) (*fixture, *startingEnforcer) {
	t.Helper()

	f := newFixture(t, "claude", claude.Name, mode)
	f.spec.Sandbox = &agent.SandboxPlan{Work: f.work, Network: []string{"api.example.org"}}
	require.NoError(t, os.WriteFile(filepath.Join(f.config, "settings.json"), []byte("login"), 0o600))

	enforcer := &startingEnforcer{}
	f.spec.Adapter, f.spec.Enforcer = confining{f.spec.Adapter}, enforcer

	return f, enforcer
}

func TestRunner_AnAdapterWithNoSandboxOfItsOwnRunsTheWholeCliUnderTheEnforcerWithTheMappedPlan(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "chatter")
	out := filepath.Join(t.TempDir(), "outputs", "1.step", "output.json")
	f.spec.Write = []string{out}

	var pids []int

	f.spec.OnStart = func(pid int, _ string) { pids = append(pids, pid) }

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, filepath.Join(f.records, "claude"), enforcer.cmd.Argv[0], "the enforcer got the CLI program")
	assert.Equal(t, f.work, enforcer.cmd.Dir)
	assert.Equal(t, "do the step", record(t, f.records, "stdin"), "the prompt reached the confined CLI on its standard input")
	assert.Equal(t, f.work, record(t, f.records, "cwd"))
	assert.Contains(t, f.log.String(), "tick 1", "the output of the confined CLI reaches the log of the run")
	require.Len(t, pids, 1)
	assert.Positive(t, pids[0], "OnStart gets the pid of the process of the enforcer")

	assert.Contains(t, enforcer.plan.Read, f.work)
	assert.Contains(t, enforcer.plan.Read, f.records, "the folder of the CLI is readable")
	assert.Contains(t, enforcer.plan.Write, f.work)
	assert.NotContains(t, enforcer.plan.Read, f.config, "the shared login folder is closed: the engine copied the login before the enforcer started")
	assert.NotContains(t, enforcer.plan.Write, planned(t, f.config), "and a shell of the step cannot change the login or plant a plugin in it")
	assert.NotContains(t, enforcer.plan.Read, "", "the read list holds no empty path")
	assert.Equal(t, "login", enforcer.seeded, "the CLI got a copy of the files that the profile seeds")
	assert.NotEqual(t, f.config, enforcer.login, "in a login folder of its own")
	assert.Contains(t, enforcer.plan.Write, planned(t, filepath.Dir(enforcer.login)), "which the plan lets it write")
	assert.Contains(t, enforcer.plan.Write, filepath.Dir(out), "the folder of the output file is writable")
	assert.True(t, enforcer.plan.Network)
	assert.Equal(t, []string{"api.example.org"}, enforcer.plan.Domains)
	assert.Positive(t, enforcer.port, "the allow-list proxy runs for a plan with network")

	assert.False(t, listening(t, enforcer.port), "the proxy stops when the run ends")
}

func TestRunner_AReviewRunUnderTheEnforcerGetsNoWriteRuleForTheWorkFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	f.spec.NoEdits = true

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, enforcer.plan.Read, f.work, "a review reads the work folder")
	assert.NotContains(t, enforcer.plan.Write, f.work, "a review cannot write it")
}

func TestRunner_ACliThatTheEnforcerCannotStartEndsNotStartedAndRunsNoCode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	enforcer.startErr = errors.New("the sandbox helper cannot start")

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "the sandbox helper cannot start")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the CLI never ran")

	assert.False(t, listening(t, enforcer.port), "no proxy outlives a run that did not start")
}

func TestRunner_ARunWithNoEnforcerForAnAdapterThatNeedsOneDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Enforcer = nil

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "claude has no sandbox of its own, and the step names no enforcer to run it under")
	assert.NoFileExists(t, filepath.Join(f.records, "args"))
}

// selfContained is an adapter whose CLI has a sandbox of its own that needs no outer layer.
type selfContained struct{ agent.Adapter }

func (a selfContained) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.OuterOS = ""

	return profile
}

func TestRunner_AnAdapterWithASandboxOfItsOwnIsNotRunUnderTheEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := boxed(t)
	enforcer := &startingEnforcer{}
	f.spec.Adapter, f.spec.Enforcer = selfContained{f.spec.Adapter}, enforcer

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, enforcer.cmd.Argv, "the runner did not ask the enforcer to start the CLI")
	assert.FileExists(t, filepath.Join(f.records, "args"), "the CLI ran")
}

func TestRunner_ATotalTimeoutKillsACliThatRunsUnderTheEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "silent")
	f.spec.Timeout = 300 * time.Millisecond

	started := time.Now()
	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
	assert.Less(t, time.Since(started), 20*time.Second, "the group of the enforcer process died with the run")
}

func TestRunner_AConfinedRunWithALoginFileThatCannotBeReadDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	require.NoError(t, os.Remove(filepath.Join(f.config, "settings.json")))
	require.NoError(t, os.Mkdir(filepath.Join(f.config, "settings.json"), 0o700))

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, "a file that is there and cannot be read is not the same as no file")
	assert.Contains(t, got.Note, "copy settings.json of the login folder of the runner")
	assert.NoFileExists(t, filepath.Join(f.records, "args"))
}

func TestRunner_AConfinedRunWithNoLoginFileInTheRunnerFolderStartsWithoutIt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	require.NoError(t, os.Remove(filepath.Join(f.config, "settings.json")))

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, enforcer.seeded, "the runner folder has no file of the seed, so the run has none")
	assert.NoFileExists(t, filepath.Join(enforcer.login, "settings.json"))
}

func TestRunner_AConfinedRunWhoseRunnerSetsNoConfigFolderGivesTheCliNoLoginFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	f.spec.Runner.ConfigDir = ""

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.NotEmpty(t, enforcer.cmd.Argv, "the run started under the enforcer")
	assert.Empty(t, enforcer.login, "the runner gave no login folder, so the CLI reads its default folder")

	for _, pair := range enforcer.cmd.Env {
		assert.False(t, strings.HasPrefix(pair, "CLAUDE_CONFIG_DIR="), "the confined CLI got %q, a login folder that the runner did not set", pair)
	}
}

func TestRunner_AConfinedOpenCodeRunFindsTheSeededConfigUnderTheXdgConfigHomeThatTheCliGot(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Sandbox = &agent.SandboxPlan{Work: f.work}
	require.NoError(t, os.MkdirAll(filepath.Join(f.config, "opencode"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.config, "opencode", "opencode.json"), []byte(`{"provider":{"lilbee":{}}}`), 0o600))

	enforcer := &startingEnforcer{}
	f.spec.Adapter, f.spec.Enforcer = openCodeLike{f.spec.Adapter}, enforcer

	got := agent.Runner{Version: seen("1.19.5\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.JSONEq(t, `{"provider":{"lilbee":{}}}`, enforcer.configSeen, "OpenCode reads the config that the runner seeded from the runner folder, in the folder that XDG_CONFIG_HOME names")
}

func TestRunner_ProcessesThatOutliveAConfinedCliAreKilled(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "grand")
	f.spec.Log = nil

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assertGone(t, f.records)
}

// outerBoxed is a sandboxed fixture of the Claude adapter, whose sandbox needs the outer layer, with an enforcer for that layer and a shared git directory.
func outerBoxed(t *testing.T) (*fixture, *startingEnforcer) {
	t.Helper()

	f := boxed(t)
	f.spec.Sandbox.GitDirs = []string{t.TempDir()}
	enforcer := &startingEnforcer{}
	f.spec.Enforcer = enforcer

	return f, enforcer
}

// planned returns the path that a plan holds for the write path path: the real folder, with the last name as it is.
func planned(t *testing.T, path string) string {
	t.Helper()

	exact, err := sandbox.ExactPath(path)
	require.NoError(t, err)

	return exact
}

func TestRunner_ACliWhoseSandboxNeedsAnOuterLayerRunsUnderTheEnforcerWithTheWritePathsOfThePlan(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := outerBoxed(t)
	out := filepath.Join(t.TempDir(), "outputs", "1.step", "output.json")
	f.spec.Write = []string{out}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, filepath.Join(f.records, "claude"), enforcer.cmd.Argv[0], "the enforcer got the CLI program")
	assert.Contains(t, record(t, f.records, "args"), "--settings", "the sandbox of the CLI still runs inside the outer layer")
	assert.Equal(t, f.config, enforcer.login, "the CLI keeps the config folder of the runner")
	assert.Equal(t, "do the step", record(t, f.records, "stdin"), "the prompt reached the CLI on its standard input")

	assert.Contains(t, enforcer.plan.Write, f.work, "a step that may edit writes the work folder")
	assert.Contains(t, enforcer.plan.Write, planned(t, f.spec.Sandbox.GitDirs[0]), "a commit writes the shared git directory")
	assert.Contains(t, enforcer.plan.Write, filepath.Dir(out), "the folder of the output file is writable")
	assert.Contains(t, enforcer.plan.Write, planned(t, f.config), "the CLI writes its session to the config folder of the runner")
	assert.Contains(t, enforcer.plan.Read, f.records, "the folder of the CLI is readable")
	assert.False(t, enforcer.plan.Network, "the CLI reaches its own servers: the outer layer starts no proxy")
	assert.Empty(t, enforcer.plan.Domains)
	assert.Zero(t, enforcer.port)
}

func TestRunner_AReviewRunUnderTheOuterLayerGetsNoWriteRuleForTheWorkFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := outerBoxed(t)
	f.spec.NoEdits = true

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, enforcer.plan.Read, f.work, "a review reads the work folder")
	assert.NotContains(t, enforcer.plan.Write, f.work, "a review cannot write it")
	assert.Contains(t, enforcer.plan.Write, planned(t, f.spec.Sandbox.GitDirs[0]))
}

func TestRunner_ACliWhoseSandboxNeedsAnOuterLayerRunsUnderItsOwnSandboxAloneWhenTheSpecNamesNoEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := boxed(t)

	var got agent.Result

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("a run with no enforcer must start the CLI as it is, but the start failed with: %v", r)
			}
		}()

		got = agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)
	}()

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, record(t, f.records, "args"), "--settings", "the CLI ran with its own sandbox")
}

func TestRunner_AnOuterLayerThatCannotStartEndsTheRunNotStartedAndRunsNoCode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := outerBoxed(t)
	enforcer.startErr = errors.New("bwrap is not installed")

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "bwrap is not installed")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the CLI never ran outside the outer layer")
}

func TestRunner_AConfinedRunGivesTheEnforcerTheDenyPatternsOfThePlanAsItsDenyList(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	patterns := []string{filepath.Join(f.work, ".env*"), filepath.Join(f.work, "**", ".env*")}
	f.spec.Sandbox.DenyPatterns = patterns

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, patterns, enforcer.plan.DenyRead, "the .env files of the work folder reach the enforcer, which closes them or refuses to start")
	assert.Equal(t, []string{"api.example.org"}, enforcer.plan.Domains, "the other fields of the plan are the same as with no deny list")
}

func TestRunner_ARunUnderTheOuterLayerGivesTheEnforcerNoDenyList(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := outerBoxed(t)
	f.spec.Sandbox.DenyPatterns = []string{filepath.Join(f.work, ".env*"), filepath.Join(f.work, "**", ".env*")}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, enforcer.plan.DenyRead)
}

func TestConfinePlan_CarriesTheDenyExceptionsToTheEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	f.spec.Sandbox.DenyPatterns = []string{filepath.Join(f.work, ".env*"), filepath.Join(f.work, "**", ".env*")}
	f.spec.Sandbox.DenyPatternsExcept = []string{".env.example", ".env.dist"}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, []string{".env.example", ".env.dist"}, enforcer.plan.DenyReadExcept, "the names that the enforcer may let through reach it with the deny patterns")
	assert.Equal(t, f.spec.Sandbox.DenyPatterns, enforcer.plan.DenyRead)
}

func TestConfinePlan_CarriesTheClosedWritePathsToTheEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	work := sandbox.RealPath(f.work)
	f.spec.Sandbox.DenyWrite = []string{filepath.Join(work, ".git")}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, []string{filepath.Join(work, ".git")}, enforcer.plan.DenyWrite)
}

func TestRunner_ARunUnderTheOuterLayerGivesTheEnforcerNoExceptionList(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := outerBoxed(t)
	f.spec.Sandbox.DenyPatterns = []string{filepath.Join(f.work, ".env*"), filepath.Join(f.work, "**", ".env*")}
	f.spec.Sandbox.DenyPatternsExcept = []string{".env.example"}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, enforcer.plan.DenyRead)
	assert.Empty(t, enforcer.plan.DenyReadExcept, "an exception list with no deny list would be a dead field")
}

func TestConfinePlan_NetworkIsOnOnlyWhenTheStepHasADomain(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for _, tc := range []struct {
		name    string
		domains []string
		network bool
	}{
		{"no domain", nil, false},
		{"one domain", []string{"api.example.org"}, true},
	} {
		f, enforcer := confined(t, "")
		f.spec.Sandbox.Network = tc.domains

		got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

		require.Equal(t, agent.OutcomeExited, got.Outcome, tc.name+": "+got.Note)
		assert.Equal(t, tc.network, enforcer.plan.Network, tc.name)
		assert.Equal(t, tc.domains, enforcer.plan.Domains, tc.name)
	}
}

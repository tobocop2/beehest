package opencode_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// machineEnforcer returns the enforcer that confines a whole CLI on this machine: Seatbelt on macOS, Landlock on Linux. It skips on another system, and on a
// Linux kernel that cannot run Landlock.
func machineEnforcer(t *testing.T) sandbox.Enforcer {
	t.Helper()

	switch runtime.GOOS {
	case "darwin":
		enforcer := seatbelt.New()
		require.NoError(t, enforcer.Check())

		return enforcer
	case "linux":
		enforcer := landlock.New()
		if err := enforcer.Check(); err != nil {
			t.Skipf("Landlock cannot run on this machine: %v", err)
		}

		return enforcer
	default:
		t.Skip("no enforcer confines a whole CLI on " + runtime.GOOS)

		return nil
	}
}

// ownLogin gives the run a login folder of the runner of its own, apart from the folder of the fake CLI, as a real runner has. In the folder of the fake CLI
// the file opencode stands where the seed opencode/auth.json needs a folder, so the start of a confined run fails there.
func ownLogin(t *testing.T, s *agent.Spec) {
	t.Helper()

	login := t.TempDir()
	s.ConfigFolder, s.Runner.ConfigDir = login, login
}

// noConfigModel is the line of a fake CLI that answers the config call with no document, so the config names no model.
const noConfigModel = "if [ \"$3\" = /api/config ]; then echo '[]'; exit 0; fi\n"

func TestRun_AConfinedTwoXStepWithAStubServerOnLoopbackFinishes(t *testing.T) {
	t.Parallel()

	enforcer := machineEnforcer(t)

	self, err := os.Executable()
	require.NoError(t, err)

	answer := absolute(t, "testdata/ok-2x.jsonl")
	script := "#!/bin/sh\n" + answersVersion("2.5.1") + noConfigModel +
		"url=$(echo \"$*\" | sed -n 's/.*--server \\([^ ]*\\).*/\\1/p')\n" +
		"curl -fsS -u \"opencode:$OPENCODE_PASSWORD\" \"$url\" > /dev/null && echo reached >&2\ncat > /dev/null\ncat '" + answer + "'\n"
	result := scriptedRun(t, script, func(s *agent.Spec) {
		s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir(), Read: []string{filepath.Dir(self), answer}}
		s.Enforcer = enforcer
		ownLogin(t, s)
	})

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Zero(t, result.ExitCode, result.Stderr)
	assert.Contains(t, result.Stderr, "reached\n", "the confined step reaches the server that the runner started on the loopback port of the plan")
}

func TestRun_AConfinedStepWithNoEditsWritesItsOutputFileWithTheCommandOfItsPrompt(t *testing.T) {
	t.Parallel()

	enforcer := machineEnforcer(t)
	// The engine gives the run real paths, and the enforcer compares them.
	state, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	folder := filepath.Join(state, "it's a step")
	output := filepath.Join(folder, "output.json")

	require.NoError(t, os.Mkdir(folder, 0o700))
	require.NoError(t, os.WriteFile(output, nil, 0o600))

	// The text of a review holds each character that a shell or a printf can change.
	const verdict = "{\n  \"verdict\": \"it\\u0027s \\\"100%\\\" of C:\\\\new\\nthe %s line\"\n}"

	mine := filepath.Join(t.TempDir(), "mine.json")
	require.NoError(t, os.WriteFile(mine, []byte(verdict), 0o600))

	answer := absolute(t, "testdata/ok.jsonl")
	// The fake CLI is a model that does what its prompt says: it runs the command of the prompt with its own JSON in place of {}.
	script := "#!/bin/sh\n" + answersVersion("1.19.5") +
		"command=$(grep '^printf ')\njson=$(cat '" + mine + "')\n" +
		`printf '%s%s%s\n' "${command%%\{\}*}" "$json" "${command#*\{\}}" > "$TMPDIR/command"` + "\nsh \"$TMPDIR/command\"\ncat '" + answer + "'\n"
	result := scriptedRun(t, script, func(s *agent.Spec) {
		s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir(), Read: []string{answer, mine}}
		s.Enforcer, s.NoEdits, s.Write = enforcer, true, []string{output}
		ownLogin(t, s)
	})

	require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)

	written, err := os.ReadFile(output) //nolint:gosec // a path inside the test folder
	require.NoError(t, err)
	assert.JSONEq(t, verdict, string(written), result.Stderr)
}

// passEnforcer runs each command as it is and records the plan and the arguments of each call by its first argument after the program.
type passEnforcer struct {
	mu    sync.Mutex
	plans map[string]sandbox.Plan
	argv  map[string]string
}

// argvOf returns the arguments of the last call whose first argument is name, joined by spaces.
func (e *passEnforcer) argvOf(name string) string {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.argv[name]
}

func (*passEnforcer) Name() string { return "pass" }
func (*passEnforcer) Check() error { return nil }

func (e *passEnforcer) Run(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (int, error) {
	child, err := e.Start(ctx, plan, port, cmd)
	if err != nil {
		return 0, err
	}

	var exited *exec.ExitError
	if err := child.Wait(); errors.As(err, &exited) {
		return exited.ExitCode(), nil
	}

	return 0, nil
}

func (e *passEnforcer) Start(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	e.mu.Lock()
	if e.argv == nil {
		e.argv = map[string]string{}
	}

	e.plans[cmd.Argv[1]], e.argv[cmd.Argv[1]] = plan, strings.Join(cmd.Argv[1:], " ")
	e.mu.Unlock()

	// The runner ends a process of the run by its group, as the enforcers start it.
	child := proc.GroupCommand(ctx, cmd.Argv[0], cmd.Argv[1:], cmd.Dir)
	child.Env, child.Stdin, child.Stdout, child.Stderr = cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr

	return child, child.Start()
}

// modelAsks is the part of a fake opencode script that answers the models route as OpenCode 2.5.1 does, and the file where it counts the asks.
type modelAsks struct {
	script, counted string
}

// listingAsks returns the models route of a fake OpenCode 2.5.1: the first answer is empty, the second names one built-in model only, and an answer from the
// third on is full, when OPENCODE_CONFIG_DIR holds the seeded opencode.json.
func listingAsks(t *testing.T, full string) modelAsks {
	t.Helper()

	dir := t.TempDir()
	files := map[string]string{"empty": modelsAnswer(), "builtin": modelsAnswer(builtInEntry), "full": full}

	for name, text := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}

	counted := filepath.Join(dir, "asks")
	script := "if [ \"$1\" = api ]; then echo ask >> '" + counted + "'; n=$(wc -l < '" + counted + "' | tr -d ' ')\n" +
		"if [ \"$n\" -ge 3 ] && [ -f \"$OPENCODE_CONFIG_DIR/opencode.json\" ]; then cat '" + dir + "/full'\n" +
		"elif [ \"$n\" -ge 2 ]; then cat '" + dir + "/builtin'; else cat '" + dir + "/empty'; fi\nexit 0; fi\n"

	return modelAsks{script: script, counted: counted}
}

// count returns the number of asks of the models route.
func (a modelAsks) count(t *testing.T) int {
	t.Helper()

	data, err := os.ReadFile(a.counted)
	require.NoError(t, err)

	return strings.Count(string(data), "\n")
}

// seedConfig writes the opencode.json of the runner folder that the runner seeds into the login folder of a confined run.
func seedConfig(t *testing.T, runnerFolder string) {
	t.Helper()

	path := filepath.Join(runnerFolder, "opencode", "opencode.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`{"provider":{"stubprov":{"options":{"baseURL":"https://provider.test/v1"}}}}`), 0o600))
}

func TestRun_AConfinedOpenCodeStepWhoseSandboxNamesNoDomainGetsTheProviderHost(t *testing.T) {
	t.Parallel()

	enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
	asks := listingAsks(t, modelsAnswer(builtInEntry, `{"id":"m","providerID":"stubprov","settings":{"baseURL":"https://provider.test/v1"}}`))
	script := "#!/bin/sh\n" + answersVersion("2.5.1") + asks.script +
		"cat > /dev/null\ncat '" + absolute(t, "testdata/ok-2x.jsonl") + "'\n"
	result := scriptedRun(t, script, func(s *agent.Spec) {
		s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
		s.Enforcer, s.Model = enforcer, "stubprov/m"
		ownLogin(t, s)
		seedConfig(t, s.Runner.ConfigDir)
	})

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Equal(t, 3, asks.count(t), "the runner asks again until the answer names the model of the step")

	step := enforcer.plans["run"]
	assert.True(t, step.Network, "the step reaches its provider through the proxy")
	assert.Equal(t, []string{"provider.test"}, step.Domains, "the host that the server names for the model joins the domains of the step")
	assert.Len(t, step.Loopback, 1, "the step reaches its server on one loopback port")
	assert.False(t, enforcer.plans["api"].Network, "the question for the models runs with no network")
}

func TestConfinePlan_AProfileVersionThatRunsItsOwnServerGetsTheServerPort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		version, answer string
		served          bool
	}{{"2.5.1", "testdata/ok-2x.jsonl", true}, {"1.19.5", "testdata/ok.jsonl", false}} {
		enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
		script := "#!/bin/sh\n" + answersVersion(tc.version) + noConfigModel + "cat > /dev/null\ncat '" + absolute(t, tc.answer) + "'\n"
		result := scriptedRun(t, script, func(s *agent.Spec) {
			s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
			s.Enforcer = enforcer
			ownLogin(t, s)
		})
		require.Equal(t, agent.OutcomeExited, result.Outcome, "%s: %s", tc.version, result.Note)

		step, serve := enforcer.plans["run"], enforcer.plans["serve"]
		if !tc.served {
			assert.Empty(t, step.Loopback, "%s runs with no server, so its plan opens no loopback port", tc.version)
			assert.NotContains(t, enforcer.plans, "serve", tc.version)

			continue
		}

		require.Len(t, step.Loopback, 1, tc.version)
		assert.Equal(t, step.Loopback[0], serve.Listen, "the server binds the one port that the step connects to")
		assert.Empty(t, serve.Loopback, "and connects to no other loopback port")
		assert.Contains(t, enforcer.argvOf("run"), "--server http://127.0.0.1:"+strconv.Itoa(step.Loopback[0]), "the step attaches to the port of its plan")
	}
}

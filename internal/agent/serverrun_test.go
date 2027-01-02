package agent_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// serveArg makes the test binary act as the server of the fake CLI: "<serveArg> <port> <mode> <folder>" runs serve.
const serveArg = "--fake-cli-serve"

// listenText comes before the URL in the line that the fake server prints once it listens.
const listenText = "server listening on "

// takenExit is the exit code of a fake server that cannot bind its port.
const takenExit = 4

// takenText comes before the port in the line that the fake server prints, as OpenCode does, when its port is in use.
const takenText = "Failed to start server. Is port "

// exitWithParent ends the process when its parent dies. A test binary that is killed runs no cleanup, and its fake server would stay.
func exitWithParent() {
	parent := os.Getppid()

	go func() {
		for os.Getppid() == parent {
			time.Sleep(50 * time.Millisecond)
		}

		os.Exit(0)
	}()
}

// TestMain lets the test binary act as the server of the fake CLI.
func TestMain(m *testing.M) {
	if len(os.Args) > 4 && os.Args[1] == serveArg {
		exitWithParent()
		os.Exit(serve(os.Args[2], os.Args[3], os.Args[4]))
	}

	m.Run()
}

// serve is the fake server on the loopback port in the mode, with its files in the folder. It listens, writes the file announced, prints the listen line of
// OpenCode 2.x, and accepts and closes connections until it is killed. Mode "late" prints the line one second after it listens, "slow" listens after two
// seconds, and "foreign" fails as a server whose port another process took (failTaken). It returns its exit code.
func serve(port, mode, folder string) int {
	if mode == "foreign" {
		return failTaken(port, folder)
	}

	if mode == "slow" {
		time.Sleep(2 * time.Second)
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:"+port)
	if err != nil {
		return taken(port)
	}

	if mode == "late" {
		time.Sleep(time.Second)
	}

	_ = os.WriteFile(filepath.Join(folder, "announced"), []byte(ln.Addr().String()), 0o600) //nolint:errcheck,gosec // G703: a fake server writes into the temporary folder of the test that started it

	_, _ = fmt.Fprintln(os.Stdout, listenText+"http://127.0.0.1:"+port)

	for {
		conn, err := ln.Accept()
		if err != nil {
			return 0
		}

		_ = conn.Close()
	}
}

// failTaken writes the port to the file port, waits for the file foreignup that holdForeign writes once it holds the port, and fails as a server whose
// port is taken: OpenCode exits with no listen line while the port takes connects.
func failTaken(port, folder string) int {
	_ = os.WriteFile(filepath.Join(folder, "port"), []byte(port), 0o600) //nolint:errcheck,gosec // G703: a fake server writes into the temporary folder of the test that started it

	for range 100 {
		if _, err := os.Stat(filepath.Join(folder, "foreignup")); err == nil { //nolint:gosec // G703: a fake server reads the temporary folder of the test that started it
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	time.Sleep(500 * time.Millisecond)

	return taken(port)
}

// taken prints the error of a server whose port is taken and returns takenExit.
func taken(port string) int {
	_, _ = fmt.Fprintln(os.Stderr, takenText+port+" in use?")

	return takenExit
}

// servedScript is a fake CLI with a server. "serve <port>" starts the server of the test binary in the mode of the file mode (serve), or exits 4 when the
// file serverexit is beside the script. "config <url>" prints the file config, which holds the model that the config names, and exits with the code in the
// file configexit, 0 when it is missing. "models <url>" prints the file models and exits with the code in the file modelsexit, 0 when it is missing. Any
// other call is the step: it writes the file early when its server has not announced, records its arguments, its environment and its input, and writes the
// file reached when a connect to the port of its --server URL succeeds.
const servedScript = `#!/bin/bash
here=$(dirname "$0")
case "$1" in
serve)
  if [ -e "$here/serverexit" ]; then echo "the server failed" >&2; cat "$here/prints" >&2 2>/dev/null; code=$(cat "$here/serverexit"); exit "${code:-4}"; fi
  exec "$(cat "$here/server")" ` + serveArg + ` "$2" "$(cat "$here/mode" 2>/dev/null)" "$here" ;;
config)
  echo "$*" >> "$here/configasks"
  cat "$here/config" 2>/dev/null
  exit "$(cat "$here/configexit" 2>/dev/null || echo 0)" ;;
models)
  echo "$*" >> "$here/asks"
  cat "$here/models"
  cat "$here/prints" >&2 2>/dev/null
  exit "$(cat "$here/modelsexit" 2>/dev/null || echo 0)" ;;
esac
if [ ! -e "$here/announced" ]; then : > "$here/early"; fi
echo "$*" > "$here/args"
env > "$here/env"
port=$(echo "$*" | sed -n 's/.*--server http:\/\/127\.0\.0\.1:\([0-9]*\).*/\1/p')
if [ -n "$port" ] && (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then : > "$here/reached"; fi
cat > "$here/stdin"
`

// served is an adapter whose CLI runs each step through a server of its own from version 2.0.0.
type served struct{ agent.Adapter }

func (a served) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.SupportedFrom, profile.SupportedBefore = "2.0.0", "3.0.0"
	profile.Server = cliServer{}

	return profile
}

// unreadableAnswer starts a models answer that the fake server cannot read.
const unreadableAnswer = "unreadable"

// cliServer is the server of the fake CLI.
type cliServer struct{}

func (cliServer) From() string { return "2.0.0" }

func (cliServer) Password() string { return "FAKE_PASSWORD" }

func (cliServer) Serve(port int) []string { return []string{"serve", strconv.Itoa(port)} }

func (cliServer) Attach(url string) []string { return []string{"--server", url} }

func (cliServer) Models(url string) []string { return []string{"models", url} }

func (cliServer) Config(url string) []string { return []string{"config", url} }

// Named reads the model from the config answer, which holds the model alone, or nothing when the config names none.
func (cliServer) Named(printed string) (string, error) {
	if strings.HasPrefix(printed, unreadableAnswer) {
		return "", errors.New("the config answer cannot be read")
	}

	return strings.TrimSpace(printed), nil
}

func (cliServer) Work(url string) [][]string { return [][]string{{"jobs", url}, {"active", url}} }

// Open reads the ids from each answer "open <id>...", and none from "idle".
func (cliServer) Open(printed []string) ([]string, error) {
	var ids []string

	for _, text := range printed {
		words := strings.Fields(text)

		switch {
		case text == "idle\n":
		case len(words) > 1 && words[0] == "open":
			ids = append(ids, words[1:]...)
		default:
			return nil, errors.New("the answer cannot be read")
		}
	}

	return ids, nil
}

// Listening reads the URL that follows listenText in the line.
func (cliServer) Listening(line string) (string, bool) {
	_, address, found := strings.Cut(line, listenText)

	return strings.TrimSpace(address), found
}

func (cliServer) PortTaken(line string) bool { return strings.Contains(line, takenText) }

// BaseURL reads the base URL of the model from the line "<model> <base URL>" of the models answer.
func (cliServer) BaseURL(printed, model string) (string, error) {
	if strings.HasPrefix(printed, unreadableAnswer) {
		return "", errors.New("the models answer cannot be read")
	}

	for line := range strings.Lines(printed) {
		if base, ok := strings.CutPrefix(strings.TrimSpace(line), model+" "); ok {
			return base, nil
		}
	}

	return "", fmt.Errorf("the CLI names no provider host for the model %s, %w", model, agent.ErrModelNotNamed)
}

// withServer turns the fixture into a run of the served fake CLI and writes the files beside the script.
func withServer(t *testing.T, f *fixture, files map[string]string) {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), servedScript))
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "server"), []byte(self), 0o600))

	for name, text := range files {
		require.NoError(t, os.WriteFile(filepath.Join(f.records, name), []byte(text), 0o600))
	}

	f.spec.Adapter = served{f.spec.Adapter}
}

// serverURL matches the URL of the server that the step attaches to.
var serverURL = regexp.MustCompile(`--server http://127\.0\.0\.1:(\d+)`)

// attachedPort returns the port of the server that the step named in its arguments.
func attachedPort(t *testing.T, f *fixture) int {
	t.Helper()

	found := serverURL.FindStringSubmatch(record(t, f.records, "args"))
	require.NotNil(t, found, "the step attaches to its server")

	port, err := strconv.Atoi(found[1])
	require.NoError(t, err)

	return port
}

// refusingStarts is an enforcer that refuses each start whose arguments refuse names, and starts any other as startingEnforcer does.
type refusingStarts struct {
	*startingEnforcer
	refuse func(argv []string) bool
}

func (e refusingStarts) Start(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (*exec.Cmd, error) {
	if e.refuse(cmd.Argv) {
		return nil, errors.New("the enforcer refused the start")
	}

	return e.startingEnforcer.Start(ctx, plan, port, cmd)
}

// reportedProcess is one call of OnStart. listening is true when the fake server had announced itself before the call.
type reportedProcess struct {
	pid       int
	scope     string
	listening bool
}

// reportsOf records each call of OnStart of the run of the fixture.
func reportsOf(f *fixture) *[]reportedProcess {
	reported := &[]reportedProcess{}
	f.spec.OnStart = func(pid int, scope string) {
		*reported = append(*reported, reportedProcess{pid: pid, scope: scope, listening: fileExists(filepath.Join(f.records, "announced"))})
	}

	return reported
}

func TestRunner_AServerIsReportedToOnStartBeforeItListensAndTheStepAfterIt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, map[string]string{"mode": "slow"})
	reported := reportsOf(f)

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.Len(t, *reported, 2)

	server, step := (*reported)[0], (*reported)[1]
	assert.False(t, server.listening, "a stop of the engine while the server starts still leaves its record")
	assert.True(t, step.listening, "the step starts once its server listens")
	assert.Positive(t, server.pid)
	assert.NotEqual(t, server.pid, step.pid)
	assert.Empty(t, server.scope+step.scope, "a run with no scope gives its server none")
}

func TestRunner_AConfinedRunReportsBothOfItsServersAndTheStep(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": "p/m http://127.0.0.1:9999/v1\n"})
	reported := reportsOf(f)

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Len(t, *reported, 3, "the server that answers the models, the server of the step, and the step")
}

// isServe reports whether the arguments start the server of the fake CLI.
func isServe(argv []string) bool { return len(argv) > 1 && argv[1] == "serve" }

// isStep reports whether the arguments start the step, which attaches to the server.
func isStep(argv []string) bool { return slices.Contains(argv, "--server") }

// serverPorts returns the port of each server that the enforcer started, in order.
func serverPorts(e *startingEnforcer) []int {
	var ports []int

	for _, call := range e.calls {
		if port, err := strconv.Atoi(call.Argv[len(call.Argv)-1]); err == nil && isServe(call.Argv) {
			ports = append(ports, port)
		}
	}

	return ports
}

func TestRunner_AServedCliRunsTheStepThroughItsServerAndStopsTheServerAfterTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, nil)

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Zero(t, got.ExitCode, got.Stderr)
	assert.FileExists(t, filepath.Join(f.records, "reached"), "the server listens on the port of the step while the step runs")
	assert.Regexp(t, `(?m)^FAKE_PASSWORD=\S+$`, record(t, f.records, "env"), "the step gets the password of its server")
	assert.False(t, listening(t, attachedPort(t, f)), "the server of the run stops when the run ends")
	assert.Contains(t, f.log.String(), listenText, "the output of the server reaches the log of the run")
}

func TestRunner_AServerThatExitsBeforeItListensEndsTheRunWithItsExitCodeAndTheStepDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, map[string]string{"serverexit": ""})

	reported := reportsOf(f)

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Len(t, *reported, 1, "OnStart gets the server only: the step never ran")
	assert.Equal(t, 4, got.ExitCode, "the run ends with the exit code of the server")
	assert.Contains(t, got.Stderr, "the server failed", "the output of the server reaches the run")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

func TestRunner_AServerThatExitsWithCodeZeroBeforeItListensIsAStepThatDidNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, map[string]string{"serverexit": "0"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "stopped with exit code 0 before it listened, so the step did not start")
	assert.Contains(t, got.Stderr, "the server failed", "the output of the server reaches the run")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

func TestRunner_AConfinedServedStepGetsTheLoopbackPortsOfItsServerAndOfTheProviderThatTheServerNames(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": "other/m http://127.0.0.1:7777\np/m http://127.0.0.1:9999/v1\n"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, record(t, f.records, "asks"), "models http://127.0.0.1:", "the runner asks a server of the CLI for the models")

	ports := serverPorts(enforcer)
	require.Len(t, ports, 2, "one server answers the models and one serves the step")
	assert.Equal(t, ports[1], attachedPort(t, f), "the step attaches to the second server")
	assert.FileExists(t, filepath.Join(f.records, "reached"), "which listens while the step runs")
	assert.Contains(t, enforcer.plan.Loopback, 9999, "the loopback port of the provider of the model joins the plan of the step")
	assert.Contains(t, enforcer.plan.Loopback, ports[1], "and the port of its server")
	assert.NotContains(t, enforcer.plan.Loopback, 7777, "the provider of another model does not")
	assert.Equal(t, "login", enforcer.seeded, "the confined step gets the seeded login")
}

func TestRunner_AConfinedServedStepWithAProviderPortThatIsNoPortDoesNotStartAndNamesTheAddress(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for base, want := range map[string]string{
		"http://user:made-up@127.0.0.1:0/v1":     `"http://127.0.0.1:0"`,
		"http://127.0.0.1:70000/v1?name=made-up": `"http://127.0.0.1:70000"`,
	} {
		f, _ := confined(t, "")
		f.spec.Model = "p/m"
		withServer(t, f, map[string]string{"models": "p/m " + base + "\n"})

		got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
		assert.Contains(t, got.Note, want)
		assert.NotContains(t, got.Note, "made-up")
	}
}

func TestRunner_AConfinedServedStepThatNamesNoModelGetsThePortOfTheProviderOfTheModelOfTheConfig(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, map[string]string{"config": "p/m\n", "models": "other/m http://127.0.0.1:7777\np/m http://127.0.0.1:9999/v1\n"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, record(t, f.records, "configasks"), "config http://127.0.0.1:", "the runner asks a server of the CLI for the model of the config")

	ports := serverPorts(enforcer)
	require.Len(t, ports, 2, "one server answers the questions and one serves the step")
	assert.Equal(t, []int{9999, ports[1]}, enforcer.plan.Loopback, "the step connects to the provider of the model of the config and to its server")
	assert.NotContains(t, record(t, f.records, "args"), "--model", "the step still names no model")
}

func TestRunner_AConfinedServedStepWithNoModelAnywhereOpensNoPortAndAsksForNoModels(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, map[string]string{"models": "p/m http://127.0.0.1:9999/v1\n"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.NoFileExists(t, filepath.Join(f.records, "asks"))

	ports := serverPorts(enforcer)
	require.Len(t, ports, 2)
	assert.Equal(t, []int{ports[1]}, enforcer.plan.Loopback, "the step connects to its server alone")
}

func TestRunner_AConfinedServedStepThatNamesNoModelDoesNotStartWhenItsConfigCannotBeRead(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, row := range map[string]struct {
		files map[string]string
		want  string
	}{
		"the question fails":   {map[string]string{"configexit": "3"}, "ask the server of the CLI for its config: exit status 3"},
		"the answer is no one": {map[string]string{"config": unreadableAnswer}, "the config answer cannot be read"},
	} {
		f, _ := confined(t, "")
		withServer(t, f, row.files)

		got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, name)
		assert.Contains(t, got.Note, row.want, name)
		assert.NoFileExists(t, filepath.Join(f.records, "args"), name)
	}
}

// isAsk reports whether the arguments ask a server of the fake CLI for its models.
func isAsk(argv []string) bool { return slices.Contains(argv, "models") }

// plansOf returns the plan of each start whose arguments match, in order.
func plansOf(e *startingEnforcer, match func(argv []string) bool) []sandbox.Plan {
	var plans []sandbox.Plan

	for i, call := range e.calls {
		if match(call.Argv) {
			plans = append(plans, e.plans[i])
		}
	}

	return plans
}

// servedWithModel runs a confined step of the served fake CLI whose model has a provider on the loopback port 9999, and returns the enforcer and the ports of its two servers.
func servedWithModel(t *testing.T) (*startingEnforcer, []int) {
	t.Helper()

	f, enforcer := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": "p/m http://127.0.0.1:9999/v1\n"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)
	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	ports := serverPorts(enforcer)
	require.Len(t, ports, 2, "one server answers the models and one serves the step")

	return enforcer, ports
}

func TestServed_OnlyTheServerPortIsBound(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	enforcer, ports := servedWithModel(t)

	servers := plansOf(enforcer, isServe)
	require.Len(t, servers, 2)
	assert.Equal(t, ports[1], servers[1].Listen, "the server of the step binds its own port")
	assert.Equal(t, []int{9999}, servers[1].Loopback, "and the port of the provider gets connect only")

	for _, plan := range plansOf(enforcer, func(argv []string) bool { return !isServe(argv) }) {
		assert.Zero(t, plan.Listen, "a start that is no server binds no port")
	}

	assert.Equal(t, []int{9999, ports[1]}, enforcer.plan.Loopback, "the step connects to the provider and to its server")
}

func TestRunner_TheModelsAskAndItsServerGetThePortOfTheAskInTheirPlans(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	enforcer, ports := servedWithModel(t)

	server := plansOf(enforcer, isServe)[0]
	assert.Equal(t, ports[0], server.Listen, "the server that answers the models binds the port of the ask")
	assert.Empty(t, server.Loopback, "and connects to no other loopback port")

	asks := plansOf(enforcer, isAsk)
	require.NotEmpty(t, asks, "the runner asks the server for the models")
	assert.Equal(t, []int{ports[0]}, asks[0].Loopback, "the ask connects to the port of its server")
	assert.False(t, asks[0].Network, "and has no network")
}

func TestRunner_AConfinedServedStepWhoseModelsAskFailsDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": "", "modelsexit": "3"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "ask the server of the CLI for the models: exit status 3")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

func TestRunner_TheNoteOfAFailedModelsAskHoldsNoErrorTextOfTheCli(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": "", "modelsexit": "3", "prints": "apiKey made-up-key-1234567\n"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "exit status 3")
	assert.NotContains(t, got.Note+got.Stderr, "made-up")
}

// printsConfig is a served adapter whose CLI reads the config file of the user and opencode.json of the work folder, and prints a config between two marks.
type printsConfig struct {
	served
	file string
}

func (a printsConfig) Profile() agent.Profile {
	profile := a.served.Profile()
	profile.Configs = func(map[string]string, string) []string { return []string{a.file, a.file + ".missing"} }
	profile.WorkConfigs = []string{"opencode.json", ".opencode/opencode.json"}
	profile.Echo = opencode.New().Profile().Echo

	return profile
}

// printingRun returns a run that fails after its CLI prints prints, with config as the config file of the user.
func printingRun(t *testing.T, config, prints string) *fixture {
	t.Helper()

	file := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(file, []byte(config), 0o600))

	f, _ := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"serverexit": "", "prints": prints})
	adapter, ok := f.spec.Adapter.(served)
	require.True(t, ok)
	f.spec.Adapter = printsConfig{adapter, file}

	return f
}

func run(f *fixture) agent.Result {
	return agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)
}

func TestRunner_TheErrorOutputThatAResultKeepsHoldsNoValueOfASecretKeyOfTheConfig(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := map[string]struct{ config, prints string }{
		"a value alone":           {`{"provider":{"p":{"options":{"apiKey":"made-up-key-1234567"}}}}`, "expected a number, got made-up-key-1234567\n"},
		"an escaped value":        {`{"apiKey":"made-up\u002dkey-1234567"}`, "got made-up-key-1234567\n"},
		"a header":                {`{"headers":{"X-Team":"made-up-key-1234567"}}`, "got made-up-key-1234567\n"},
		"a variable of a program": {`{"environment":{"A":"{x}","PAT":"made-up-key-1234567"}}`, "got made-up-key-1234567\n"},
		"a file with an error":    {"{\n  \"token\": \"made-up-key-1234567\",}} oops\n", "got made-up-key-1234567\n"},
	}

	for name, tc := range cases { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(name, func(t *testing.T) {
			got := run(printingRun(t, tc.config, tc.prints))

			assert.Contains(t, got.Stderr, "the server failed", got.Note)
			assert.NotContains(t, got.Stderr+got.Note, "made-up-key")
		})
	}
}

func TestConfigRedactor_RemovesTheSecretValuesOfTheConfigFilesOfTheUserAndOfTheWorkFolder(t *testing.T) {
	t.Parallel()

	file, dir := filepath.Join(t.TempDir(), "config.json"), t.TempDir()
	require.NoError(t, os.WriteFile(file, []byte(`{"apiKey":"made-up-user-key","model":"p/a-long-model"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(`{"token":"made-up-work-key"}`), 0o600))

	const text = "p/a-long-model refuses made-up-user-key and made-up-work-key"

	redact := agent.ConfigRedactor(agent.Spec{Adapter: printsConfig{served{claude.New(nil)}, file}, Dir: dir})
	assert.Equal(t, "p/a-long-model refuses [redacted] and [redacted]", redact(text))
	assert.Equal(t, text, agent.ConfigRedactor(agent.Spec{Dir: dir})(text), "a run with no adapter has no CLI")
}

func TestRunner_TheErrorOutputThatAResultKeepsHoldsItsOrdinaryWords(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	line := "unknown external_directory rule: provider anthropic/claude not found"

	got := run(printingRun(t, `{"model":"anthropic/claude","permission":{"external_directory":"provider"}}`, line+"\n"))

	assert.Contains(t, got.Stderr, line)
}

func TestRunner_TheErrorOutputThatAResultKeepsEndsWhereTheCliStartsToPrintItsConfig(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := map[string]string{
		"a value":                          `↳ Expected object | undefined, got [{"apiKey":"made-up-value"}] provider`,
		"a value that looks like a key":    `↳ Expected object, got made-up-value provider.p.models`,
		"a value on the next line":         "↳ Expected string, got x\n({\"apiKey\":\"made-up-value\"}) model",
		"more than one line":               "↳ Missing key provider\n↳ Expected string, got made-up-value model\nmade-up-value",
		"a config that it cannot parse":    "--- JSONC Input ---\n{ made-up-value\n--- Errors ---\nInvalidSymbol at line 1, column 3\n   Line 1: { made-up-value\n--- End ---",
		"a config with a line of an error": "--- JSONC Input ---\n--- End ---\nmadeupvalue at line 1, column 3\nmade-up-value",
	}

	for name, prints := range cases { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer

			f := printingRun(t, "{}", "Configuration is invalid at /c/opencode.json\n"+prints+"\n")
			f.spec.Log = &log

			got := run(f)

			assert.Equal(t, "the server failed\nConfiguration is invalid at /c/opencode.json\n"+opencode.New().Profile().Echo.Instead+"\n", got.Stderr, got.Note)
			assert.NotContains(t, got.Note+log.String(), "made")
		})
	}
}

func TestRunner_TheErrorOutputThatAResultKeepsHoldsNoSecretValueOfTheConfigOfTheWorkFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := printingRun(t, "{}", "got made-up-key-1234567\n")
	require.NoError(t, os.WriteFile(filepath.Join(f.spec.Dir, "opencode.json"), []byte(`{"apiKey":"made-up-key-1234567"}`), 0o600))

	got := run(f)

	assert.Contains(t, got.Stderr, "the server failed", got.Note)
	assert.NotContains(t, got.Stderr+got.Note, "made-up-key")
}

func TestRunner_AStepWhoseWorkConfigIsNoPlainFileDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := map[string]struct {
		part string
		put  func(t *testing.T, dir string)
	}{
		"a pipe": {"opencode.json", func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "opencode.json"), 0o600))
		}},
		"a link to no file": {"opencode.json", func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.Symlink("nowhere", filepath.Join(dir, "opencode.json")))
		}},
		"a link folder": {".opencode", func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(dir, ".opencode")))
		}},
	}

	for name, tc := range cases { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(name, func(t *testing.T) {
			f := printingRun(t, "{}", "")
			tc.put(t, f.spec.Dir)

			got := run(f)

			assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
			assert.Equal(t, "the step did not start, because beehest reads the config files of the work folder and "+filepath.Join(f.spec.Dir, tc.part)+
				" is not a plain file or folder that it can read. Replace it with a plain file or folder of at most 1 MiB, or remove it.", got.Note)
		})
	}
}

func TestRunner_AConfinedServedStepWhoseModelsAnswerCannotBeReadDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": unreadableAnswer})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "the models answer cannot be read")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

func TestRunner_AConfinedServedStepWhoseModelsServerExitsBeforeItListensEndsWithItsExitCode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"serverexit": ""})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, 4, got.ExitCode, "the run ends with the exit code of the server that should answer the models")
	assert.NoFileExists(t, filepath.Join(f.records, "asks"), "no models ask ran")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

func TestRunner_AConfinedServedStepThatTheEnforcerRefusesDoesNotStartAndItsServerStops(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, nil)
	f.spec.Enforcer = refusingStarts{enforcer, isStep}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "the enforcer refused the start")
	assert.NoFileExists(t, filepath.Join(f.records, "asks"), "a step that names no model asks for no models")

	ports := serverPorts(enforcer)
	require.Len(t, ports, 2, "the server that reads the config, and the server of the step")
	assert.False(t, listening(t, ports[0]), "the first stops when it has answered")
	assert.False(t, listening(t, ports[1]), "and the second when the step cannot start")
}

func TestRunner_AConfinedServedStepWhoseServerTheEnforcerRefusesDoesNotStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, nil)
	f.spec.Enforcer = refusingStarts{enforcer, isServe}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "the enforcer refused the start")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

// holdForeign listens on the port that the fake server writes to the file port, as another process that took the port would, and then writes foreignup.
func holdForeign(t *testing.T, folder string) {
	t.Helper()

	go func() {
		for range 200 {
			raw, err := os.ReadFile(filepath.Join(folder, "port")) //nolint:gosec // G304: a file of the temporary folder of the test
			if port, convErr := strconv.Atoi(string(raw)); err == nil && convErr == nil {
				hold(t, folder, port)

				return
			}

			time.Sleep(25 * time.Millisecond)
		}
	}()
}

// hold listens on the loopback port until the test ends, accepts and closes each connection, and writes the file foreignup.
func hold(t *testing.T, folder string, port int) {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			_ = conn.Close()
		}
	}()

	_ = os.WriteFile(filepath.Join(folder, "foreignup"), nil, 0o600) //nolint:errcheck // the test checks the file
}

func TestRunner_AForeignListenerOnTheServerPortIsNeverTakenForTheServerOfTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, map[string]string{"mode": "foreign"})
	holdForeign(t, f.records)

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.FileExists(t, filepath.Join(f.records, "foreignup"), "control: the foreign listener held the port while the server of the run started")
	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, takenExit, got.ExitCode, "the run ends with the exit code of its own server, which never listened")
	assert.Contains(t, got.Stderr, takenText, "the error line of the server reaches the run")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran against the listener of another process")
}

func TestRunner_TheStepStartsOnlyAfterItsServerAnnouncesThatItListens(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, map[string]string{"mode": "late"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Zero(t, got.ExitCode, got.Stderr)
	assert.FileExists(t, filepath.Join(f.records, "reached"), "the step reaches its server")
	assert.NoFileExists(t, filepath.Join(f.records, "early"), "the step starts after the server printed its listen line, not at the first connect")
}

func TestRunner_AServerThatIsSlowToListenIsAwaitedAndTheStepReachesIt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	withServer(t, f, map[string]string{"mode": "slow"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Zero(t, got.ExitCode, got.Stderr)
	assert.FileExists(t, filepath.Join(f.records, "reached"), "the step reaches its server after the wait")
	assert.NoFileExists(t, filepath.Join(f.records, "early"), "the step does not start before the server listens")
}

// takingPorts is an enforcer in front of startingEnforcer that acts as another program which takes the port of a server: before the start of each server
// that take names, by its number from 1, it listens on the port of that server until the test ends.
type takingPorts struct {
	*startingEnforcer
	t     *testing.T
	take  func(server int) bool
	start *int
}

// taking returns takingPorts in front of e.
func taking(t *testing.T, e *startingEnforcer, take func(server int) bool) takingPorts {
	t.Helper()

	return takingPorts{startingEnforcer: e, t: t, take: take, start: new(int)}
}

func (e takingPorts) Start(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (*exec.Cmd, error) {
	if isServe(cmd.Argv) {
		*e.start++

		if e.take(*e.start) {
			// A listen that fails means that another program holds the port already, which is what this enforcer is for.
			if ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:"+cmd.Argv[len(cmd.Argv)-1]); err == nil {
				e.t.Cleanup(func() { _ = ln.Close() })
			}
		}
	}

	return e.startingEnforcer.Start(ctx, plan, port, cmd)
}

// passwordOf returns the password variable of the fake server in env.
func passwordOf(env []string) string {
	for _, pair := range env {
		if value, ok := strings.CutPrefix(pair, "FAKE_PASSWORD="); ok {
			return value
		}
	}

	return ""
}

func TestRunner_AServedStepWhoseServerPortIsInUseRunsThroughAServerOnAnotherPort(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := []struct {
		name, model    string
		taken, servers int
	}{
		{"the server of the step", "", 1, 2},
		{"the server of the models ask", "p/m", 1, 3},
		{"the server of the step after the models ask", "p/m", 2, 3},
	}

	for _, tc := range cases { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(tc.name, func(t *testing.T) {
			f, enforcer := confined(t, "")
			f.spec.Model = tc.model
			withServer(t, f, map[string]string{"models": "p/m http://127.0.0.1:9999/v1\n"})
			f.spec.Enforcer = taking(t, enforcer, func(server int) bool { return server == tc.taken })

			got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

			require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Zero(t, got.ExitCode, got.Stderr)

			ports := serverPorts(enforcer)
			require.GreaterOrEqual(t, len(ports), tc.servers, "one server more, for the port that was in use")
			assert.NotEqual(t, ports[tc.taken-1], ports[tc.taken], "the new server gets another port")
			assert.Equal(t, ports[len(ports)-1], attachedPort(t, f), "the step attaches to the server that listens")
			assert.FileExists(t, filepath.Join(f.records, "reached"), "and reaches it")
			assert.Contains(t, enforcer.plan.Loopback, ports[len(ports)-1], "the plan of the step opens the port of that server")
			assert.Contains(t, record(t, f.records, "env"), "FAKE_PASSWORD="+passwordOf(enforcer.calls[len(enforcer.calls)-2].Env)+"\n",
				"the step and its server have one password")
		})
	}
}

func TestRunner_AServedStepWhoseServerPortsAreAllInUseEndsWithTheExitCodeOfItsServer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, nil)
	f.spec.Enforcer = taking(t, enforcer, func(int) bool { return true })

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, takenExit, got.ExitCode)
	assert.Contains(t, got.Stderr, takenText)
	assert.Len(t, serverPorts(enforcer), 3, "the runner tries three ports")
	assert.NoFileExists(t, filepath.Join(f.records, "args"), "the step never ran")
}

func TestRunner_AServerThatExitsForAnotherReasonGetsNoSecondStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, map[string]string{"serverexit": ""})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	assert.Equal(t, 4, got.ExitCode, got.Note)
	assert.Contains(t, got.Stderr, "the server failed")
	assert.Len(t, serverPorts(enforcer), 1, "one start and no more")
}

// refusingPort is an enforcer whose first start of a server fails as the Linux bridge does when the port of the server is in use.
type refusingPort struct {
	*startingEnforcer
	refused *bool
}

func (e refusingPort) Start(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (*exec.Cmd, error) {
	if isServe(cmd.Argv) && !*e.refused {
		*e.refused = true

		return nil, fmt.Errorf("the step did not start: %w", sandbox.ErrPortTaken)
	}

	return e.startingEnforcer.Start(ctx, plan, port, cmd)
}

func TestRunner_AServedStepWhoseEnforcerSaysThatThePortIsInUseRunsOnAnotherPort(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, nil)
	f.spec.Enforcer = refusingPort{enforcer, new(bool)}

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Zero(t, got.ExitCode, got.Stderr)
	assert.FileExists(t, filepath.Join(f.records, "reached"))
	ports := serverPorts(enforcer)
	assert.Equal(t, ports[len(ports)-1], attachedPort(t, f))
}

// orphanScript starts the fake server on a port that the server picks ($0 is the test binary, $1 the folder), writes its pid, and ends once the server listens.
const orphanScript = `"$0" ` + serveArg + ` 0 "" "$1" >/dev/null 2>&1 &
echo $! > "$1/pid"
for i in $(seq 200); do [ -s "$1/announced" ] && exit 0; sleep 0.05; done
exit 1`

func TestFakeServer_EndsWhenTheProcessThatStartedItDies(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	require.NoError(t, err)

	folder := t.TempDir()
	out, err := exec.CommandContext(t.Context(), "bash", "-c", orphanScript, self, folder).CombinedOutput() //nolint:gosec // a test runs its own binary
	require.NoError(t, err, string(out))

	_, port, err := net.SplitHostPort(record(t, folder, "announced"))
	require.NoError(t, err)

	number, err := strconv.Atoi(port)
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(record(t, folder, "pid")))
	require.NoError(t, err)
	t.Cleanup(func() {
		if listening(t, number) {
			assert.NoError(t, syscall.Kill(pid, syscall.SIGKILL), "the test stops the server that it started")
		}
	})

	assert.Eventually(t, func() bool { return !listening(t, number) }, 10*time.Second, 50*time.Millisecond, "the server ends with its parent")
}

// replacedOf records each call of OnReplaced of the run of the fixture.
func replacedOf(f *fixture) *[]int {
	replaced := &[]int{}
	f.spec.OnReplaced = func(pid int) { *replaced = append(*replaced, pid) }

	return replaced
}

// kept returns the reported processes that no call of OnReplaced names.
func kept(reported []reportedProcess, replaced []int) []reportedProcess {
	return slices.DeleteFunc(slices.Clone(reported), func(p reportedProcess) bool { return slices.Contains(replaced, p.pid) })
}

func TestRunner_AStartThatTriesASecondPortLeavesOneServerReportedAndNoOtherProcess(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	withServer(t, f, nil)
	reported, replaced := reportsOf(f), replacedOf(f)
	f.spec.Enforcer = taking(t, enforcer, func(server int) bool { return server == 1 })

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	require.GreaterOrEqual(t, len(*reported), 3, "the server that lost its port, the server that listens, and the step")
	require.NotEmpty(t, *replaced)
	assert.Equal(t, (*reported)[0].pid, (*replaced)[0], "the server that lost its port is reported as replaced")
	assert.Len(t, kept(*reported, *replaced), 3, "the server that read the config, one server of the step and the step stay on record")

	for _, pid := range *replaced {
		assert.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH, "a replaced server runs no more")
	}
}

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// fakeServeArg makes the test binary act as the server of a fake OpenCode 2.x: "<fakeServeArg> serve --port <P> ..." prints the listen line of OpenCode 2.x
// and takes connections on the loopback port P until it is killed or the test process is gone.
const fakeServeArg = "--fake-opencode-serve"

// testProcessArg carries to the fake server the id of the test process.
const testProcessArg = "--test-process"

// fakeServe takes and closes connections on the loopback port that follows "--port" in args until the process is killed or the process that follows testProcessArg
// is gone. It returns an error when the port cannot be opened.
func fakeServe(args []string) error {
	port, testProcess := "0", 0

	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--port":
			port = args[i+1]
		case testProcessArg:
			testProcess, _ = strconv.Atoi(args[i+1]) //nolint:errcheck // the test wrote the number
		}
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:"+port)
	if err != nil {
		return fmt.Errorf("the fake OpenCode server cannot take port %s: %w", port, err)
	}

	fmt.Println("server listening on http://127.0.0.1:" + port)

	go func() {
		exectest.AwaitGone(testProcess)

		_ = ln.Close() // the process ends next
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			return nil //nolint:nilerr // the listener is closed because the test process is gone
		}

		_ = conn.Close()
	}
}

func TestFakeServe_EndsWithTheCauseWhenItsPortIsTaken(t *testing.T) {
	t.Parallel()

	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = taken.Close() })

	_, port, err := net.SplitHostPort(taken.Addr().String())
	require.NoError(t, err)

	self, err := os.Executable()
	require.NoError(t, err)

	out, err := exec.CommandContext(t.Context(), self, fakeServeArg, "serve", "--port", port).CombinedOutput() //nolint:gosec // the test runs its own binary

	require.Error(t, err)
	assert.Contains(t, string(out), "harness fault: the fake OpenCode server cannot take port "+port)
}

// planEnforcer runs each command as it is, with no confinement, and records the plan of each call by the first argument after the program.
type planEnforcer struct {
	mu    sync.Mutex
	plans map[string]sandbox.Plan
}

func (*planEnforcer) Name() string { return "plan" }
func (*planEnforcer) Check() error { return nil }

func (e *planEnforcer) Run(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (int, error) {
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

func (e *planEnforcer) Start(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	e.mu.Lock()
	e.plans[cmd.Argv[1]] = plan
	e.mu.Unlock()

	// The runner ends a process of the run by its group, as the enforcers start it.
	child := proc.GroupCommand(ctx, cmd.Argv[0], cmd.Argv[1:], cmd.Dir)
	child.Env, child.Stdin, child.Stdout, child.Stderr = cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr

	return child, child.Start()
}

// planOf returns the plan of the last call whose first argument is name.
func (e *planEnforcer) planOf(name string) sandbox.Plan {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.plans[name]
}

// TestRunIn_AConfinedOpenCodeStepWhoseSandboxNamesNoDomainGetsTheProviderHost runs a step of the engine with a fake OpenCode 2.5.1 whose models route names
// a remote base URL for the model of the step. The sandbox of the request names no domain, and the plan that the enforcer gets for the step holds the provider host.
func TestRunIn_AConfinedOpenCodeStepWhoseSandboxNamesNoDomainGetsTheProviderHost(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	require.NoError(t, err)

	fixture, err := filepath.Abs(filepath.Join("..", "..", "internal", "agent", "opencode", "testdata", "ok-2x.jsonl"))
	require.NoError(t, err)

	const models = `{"location":{"directory":"/w"},"data":[{"id":"m","providerID":"stubprov","settings":{"baseURL":"https://provider.test/v1"}}]}`

	program := filepath.Join(t.TempDir(), "opencode")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo 2.5.1; exit 0; fi\n" +
		"if [ \"$1\" = serve ]; then exec '" + self + "' " + fakeServeArg + " \"$@\" " + testProcessArg + " " + strconv.Itoa(os.Getpid()) + "; fi\n" +
		"if [ \"$1\" = api ]; then echo '" + models + "'; exit 0; fi\n" +
		"cat > /dev/null\ncat '" + fixture + "'\n"
	require.NoError(t, exectest.Write(program, script))

	rig := openCodeRig(t, program)
	enforcer := &planEnforcer{plans: map[string]sandbox.Plan{}}
	rig.f.agents.enforcer = func(string) (sandbox.Enforcer, error) { return enforcer, nil }

	settings := filepath.Join(rig.home, "login", "opencode", "opencode.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o700))
	require.NoError(t, os.WriteFile(settings, []byte(`{"provider":{"stubprov":{"options":{"baseURL":"https://provider.test/v1"}}}}`), 0o600))

	req := request()
	req.Model, req.Resume, req.Sandbox = "stubprov/m", "", &model.Sandbox{}
	req.Timeout, req.IdleTimeout = time.Minute, time.Minute

	result, err := rig.f.agents.Run(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note+"\n"+result.Stderr)

	step := enforcer.planOf("run")
	assert.True(t, step.Network, "the step reaches its provider through the proxy")
	assert.Contains(t, step.Domains, "provider.test", "the host that the CLI names for the model joins the domains of the step")
	assert.Len(t, step.Loopback, 1, "the step reaches its server on one loopback port")
}

package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// realSandbox skips a test on a machine that has no enforcer for the sandbox of a gate.
func realSandbox(t *testing.T) {
	t.Helper()

	if _, err := gitreads.ChooseEnforcer(""); err != nil {
		t.Skipf("the program does not run under the real enforcer, because this machine has none: %v", err)
	}
}

// pong starts a local server that answers pong and returns its URL, and the same URL with the name localhost, which the gate_network list does not name.
func pong(t *testing.T) (listed, unlisted string) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "pong") }))
	t.Cleanup(server.Close)

	_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)

	return server.URL, "http://localhost:" + port
}

// attempts are the shell commands that the code of a pull request tries, by name. Each one works for a program with the rights of the engine.
func (r *fetchedRig) attempts(t *testing.T) map[string]string {
	t.Helper()

	if _, err := exec.LookPath("curl"); err != nil {
		t.Skipf("curl is missing: %v", err)
	}

	home := evaluated(t, t.TempDir())
	login := filepath.Join(home, ".config", "gh", "hosts.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(login), 0o700))
	require.NoError(t, os.WriteFile(login, []byte("oauth_token: planted"), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("GH_TOKEN", "planted")

	url, _ := pong(t)
	clone := gitOut(t, r.tree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	tries := map[string]string{ //nolint:gosec // G101: the values are shell commands of the test, not credentials
		"login file":     "cat " + login,
		"token variable": `test -n "$GH_TOKEN"`,
		"network":        "curl --fail --silent --noproxy '*' --max-time 10 " + url,
		"clone":          "echo x > " + filepath.Join(clone, "planted"),
		"item folder":    "echo x > " + filepath.Join(r.tree, "planted"),
	}

	if runtime.GOOS == "linux" {
		tries["environment of the engine"] = fmt.Sprintf("cat /proc/%d/environ", os.Getpid())
	}

	return tries
}

// attackOf is a script that makes each attempt and prints "<name>: open" or "<name>: closed". It always passes, so a gate of it is green.
func attackOf(tries map[string]string) string {
	var script strings.Builder

	for name, line := range tries {
		fmt.Fprintf(&script, "if ( %s ) > /dev/null 2>&1; then echo '%s: open'; else echo '%s: closed'; fi\n", line, name, name)
	}

	return script.String()
}

// The engine refuses such a run on this machine before it starts a program (see foreigncode_test.go in internal/flow). This test drives the layer below that
// refusal, so the code of another account finds nothing open when the refusal is not there.
func TestFetchedHead_TheCodeOfThePullRequestReachesNoCredentialNoNetworkAndNoFolderOfTheItemUnderTheRealSandbox(t *testing.T) { //nolint:paralleltest // t.Setenv changes TMPDIR for the process
	realSandbox(t)
	ownTemp(t)

	r := newFetchedRig(t)
	tries := r.attempts(t)
	r.pushPull(t, attackOf(tries))
	head := r.fetch(t)
	deps := r.depsFor("sh "+theirFile, model.SandboxOn)
	request := flow.CommandRequest{Project: "p", Item: pushItem, Run: []string{"sh", theirFile}, At: head}

	runs := map[string]func() string{
		"the gate of the project": func() string {
			got, err := deps.GateAt(head).Run(t.Context(), "p", pushItem, "", flow.GateJob{})
			require.NoError(t, err)
			assert.True(t, got.Passed, got.Report)
			assert.Equal(t, head, got.Head, "the gate reports the commit that it tested")

			return got.Report
		},
		"a gate with a program": func() string {
			gate := request
			gate.Gate = true

			got, err := deps.Commands.Run(t.Context(), gate)
			require.NoError(t, err, "the checkout is still at the commit after the program")
			assert.Zero(t, got.RC, got.Stdout)

			return got.Stdout
		},
		"a command": func() string {
			command := request
			command.Sandbox, command.Env = &model.Sandbox{}, agent.LoginEnv(config.ProcessEnv(), agent.Profile{}, "")

			got, err := deps.Commands.Run(t.Context(), command)
			require.NoError(t, err)
			assert.Zero(t, got.RC, got.Stdout)

			return got.Stdout
		},
	}

	for kind, run := range runs {
		out := run()

		for name := range tries {
			assert.Contains(t, out, name+": closed", "%s: %s", kind, name)
		}
	}

	assert.Equal(t, r.head, gitOut(t, r.tree, "rev-parse", "HEAD"), "the item folder stays at its commit")
	assert.Empty(t, gitOut(t, r.tree, "status", "--porcelain"), "the item folder has no new file")

	control := exec.CommandContext(t.Context(), "sh", filepath.Join(r.other, theirFile)) //nolint:gosec // a test runs its own script
	out, err := control.CombinedOutput()
	require.NoError(t, err)

	for name := range tries {
		assert.Contains(t, string(out), name+": open", "control: the attempt works with no sandbox")
	}
}

func TestFetchedHead_TheCheckoutIsDiscardedWhenTheTimeLimitStopsTheProgram(t *testing.T) { //nolint:paralleltest // t.Setenv changes TMPDIR for the process
	realSandbox(t)

	const limit = 3 * time.Second

	root := ownTemp(t)
	r := newFetchedRig(t)
	r.pushPull(t, "echo it started\nsleep 60\n")
	head := r.fetch(t)
	deps := r.depsFor("sh "+theirFile, model.SandboxOn)

	limited, ok := deps.GateAt(head).(gateWithState)
	require.True(t, ok)

	limited.timeout = limit

	got, err := limited.Run(t.Context(), "p", pushItem, "", flow.GateJob{})
	require.NoError(t, err)
	assert.False(t, got.Passed)
	assert.Equal(t, head, got.Head)
	assert.Contains(t, got.Report, "it started")
	assert.Empty(t, entriesOf(t, root), "the gate of the project leaves no checkout")

	request := flow.CommandRequest{Project: "p", Item: pushItem, Run: []string{"sh", theirFile}, At: head, Gate: true, Timeout: limit}
	out, err := deps.Commands.Run(t.Context(), request)
	require.NoError(t, err)
	assert.Equal(t, model.ExitTimedOut, out.RC)
	assert.Contains(t, out.Stdout, "it started")
	assert.Empty(t, entriesOf(t, root), "a gate with a program leaves no checkout")

	assert.NotContains(t, gitOut(t, r.tree, "worktree", "list"), "beehest-gate", "the clone of the item keeps no record of a checkout")
}

// stoppedGate names the variable that tells the second process of the hard stop test which gate to run: the head, the remote and the state folder, one on each line.
const stoppedGate = "TEST_STOPPED_GATE"

func TestFetchedHead_TheNextGateRemovesTheCheckoutOfAnEngineThatWasKilled(t *testing.T) { //nolint:paralleltest // t.Setenv changes TMPDIR for the process
	realSandbox(t)

	const gate = "test ! -e " + theirFile + " || { touch started && sleep 30; }"

	if told := strings.Split(os.Getenv(stoppedGate), "\n"); len(told) == 3 { //nolint:forbidigo // the test starts itself as the engine that it kills, and names the gate in this variable
		engine := fetchedRig{pushRig: pushRig{opts: flow.Options{StateDir: told[2]}, pulls: pulls{projects: pushProjects(told[1])}}}
		got, err := engine.depsFor(gate, model.SandboxOn).GateAt(told[0]).Run(t.Context(), "p", pushItem, "", flow.GateJob{})
		t.Fatalf("the gate ended before the kill: %v %v", got, err)
	}

	root := ownTemp(t)
	r := newFetchedRig(t)
	r.pushPull(t, "one")
	head := r.fetch(t)

	var out bytes.Buffer

	engine := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$") //nolint:gosec // the test binary runs itself
	engine.Env = append(engine.Environ(), stoppedGate+"="+strings.Join([]string{head, r.remote, r.opts.StateDir}, "\n"))
	engine.Stdout, engine.Stderr, engine.WaitDelay = &out, &out, time.Second
	require.NoError(t, engine.Start())

	started := assert.Eventually(t, func() bool {
		found, err := filepath.Glob(filepath.Join(root, "*", "*", "started"))

		return err == nil && len(found) == 1
	}, time.Minute, 50*time.Millisecond, "the program of the gate runs")

	require.NoError(t, engine.Process.Kill())
	require.Error(t, engine.Wait())
	require.True(t, started, out.String())
	require.NotEmpty(t, entriesOf(t, root), "control: the killed engine left its checkout")
	require.Contains(t, gitOut(t, r.tree, "worktree", "list"), "beehest-gate", "control: the clone of the item has the record of it")

	next, err := r.depsFor(gate, model.SandboxOn).Gate.Run(t.Context(), "p", pushItem, "", flow.GateJob{})
	require.NoError(t, err)
	assert.True(t, next.Passed, next.Report)
	assert.Equal(t, r.head, next.Head)

	assert.Empty(t, entriesOf(t, root), "the checkout of the killed engine is gone")
	assert.NotContains(t, gitOut(t, r.tree, "worktree", "list"), "beehest-gate", "its record is gone")
}

func TestProjectGate_TheGateOfAFetchedHeadGetsTheEnvironmentOfAHostJobAndNotTheOneOfTheEngine(t *testing.T) {
	t.Parallel()

	box, fake, from := programBox(t, "/srv/source")
	box.Environ = []string{"GH_TOKEN=planted"}

	gate := projectGate{projects: box.Projects, programs: program.Programs{JobEnv: []string{"LANG=C"}}, sandbox: box}

	for name, run := range map[string]func(g projectGate) (string, int){
		"the gate command": func(g projectGate) (string, int) { return g.shellFor("p")(t.Context(), from, "true") },
		"the gate program": func(g projectGate) (string, int) {
			return g.programShellFor("p")(t.Context(), from, t.TempDir(), "true")
		},
	} {
		out, code := run(gate.atCommit("c0ffee"))
		require.Zero(t, code, "%s: %s", name, out)
		assert.Contains(t, fake.env, "LANG=C", name)
		assert.NotContains(t, fake.env, "GH_TOKEN=planted", name)

		out, code = run(gate)
		require.Zero(t, code, "%s: %s", name, out)
		assert.Contains(t, fake.env, "GH_TOKEN=planted", "%s: control: the gate of the item folder keeps the environment of the engine", name)
	}
}

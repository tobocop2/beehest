package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// noEnforcer is the refusal of a machine where no enforcer can run: every gate that the sandbox covers is refused.
func noEnforcer(project config.Project, program bool) string {
	if config.GateRefused(project.Project, program) {
		return config.GateSandboxRefusal
	}

	return ""
}

// fakeEnforcer records the plan and the command of one run, and prints a line.
type fakeEnforcer struct {
	plan sandbox.Plan
	port int
	argv []string
	dir  string
	env  []string
	code int
	// during runs in the command, with its work folder.
	during func(dir string)
}

func (*fakeEnforcer) Name() string { return "fake" }
func (*fakeEnforcer) Check() error { return nil }

func (f *fakeEnforcer) Run(_ context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (int, error) {
	f.plan, f.port, f.argv, f.dir, f.env = plan, port, cmd.Argv, cmd.Dir, cmd.Env
	if f.during != nil {
		f.during(cmd.Dir)
	}

	if _, err := cmd.Stdout.Write([]byte("ran\n")); err != nil {
		return 0, err
	}

	return f.code, nil
}

func sandboxFor(t *testing.T, e sandbox.Enforcer, err error) gaterun.Sandbox {
	t.Helper()

	home := t.TempDir()
	projects := sandboxedProject(model.SandboxOn, config.LocalHost)

	return gaterun.Sandbox{
		Projects: projects, Enforcer: func(string) (sandbox.Enforcer, error) { return e, err }, Home: func() (string, error) { return home, nil },
		Clones: worktree.CloneLock{Repos: t.TempDir()}, Git: gitexectest.Guard(), Policy: gatePolicy(),
	}
}

func TestGateSandbox_RunsTheCommandUnderTheEnforcerAndRecordsThePlanFirst(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{code: 3}
	dir := t.TempDir()

	out, code := sandboxFor(t, fake, nil).Run(t.Context(), "p", dir, []string{"sh", "-c", "make check"}, []string{"A=1"}, 0)

	assert.Equal(t, 3, code, "the exit code passes through")
	assert.Equal(t, []string{"sh", "-c", "make check"}, fake.argv)
	assert.Contains(t, out, "sandbox fake plan: {")
	assert.Contains(t, out, "ran\n")
	assert.NotContains(t, fake.plan.Write, planned(dir), "a plain folder is the real folder, so the gate does not write it")
	assert.Contains(t, fake.plan.Read, dir)
	assert.Equal(t, []string{"proxy.golang.org"}, fake.plan.Domains)
	assert.True(t, fake.plan.Network)
	assert.NotZero(t, fake.port, "a plan with network gets the port of the proxy")
}

func TestGateSandbox_NoEnforcerGivesTheReasonAndRunsNoCode(t *testing.T) {
	t.Parallel()

	out, code := sandboxFor(t, nil, errors.New("not here")).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "beehest sandbox: not here")
}

func TestGateSandbox_TheCommandGetsNoSocketOfTheSSHAgentFromTheEngineOrTheRequest(t *testing.T) {
	t.Parallel()

	for name, env := range map[string][]string{"the engine environment": nil, "the environment of the request": {"A=1", "SSH_AUTH_SOCK=/tmp/agent.sock"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeEnforcer{}
			box := sandboxFor(t, fake, nil)
			box.Environ = []string{"PATH=/bin", "SSH_AUTH_SOCK=/tmp/agent.sock"}

			_, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, env, 0)

			require.Equal(t, 0, code)
			assert.NotEmpty(t, fake.env)
			assert.NotContains(t, strings.Join(fake.env, "\n"), "SSH_AUTH_SOCK")
		})
	}
}

func TestGateSandbox_ASandboxReadPathThatHoldsTheSocketOfTheSSHAgentIsRefused(t *testing.T) {
	t.Parallel()

	box := sandboxFor(t, &fakeEnforcer{}, nil)
	socket := filepath.Join(t.TempDir(), "agent.sock")
	box.Environ = []string{"SSH_AUTH_SOCK=" + socket}

	found := box.Projects["p"]
	found.SandboxRead = []string{socket}
	box.Projects["p"] = found

	out, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "overlaps the credential path "+socket)
}

func TestGateSandbox_ASandboxReadPathThatHoldsTheHomeFolderIsRefused(t *testing.T) {
	t.Parallel()

	box := sandboxFor(t, &fakeEnforcer{}, nil)
	home, err := box.Home()
	require.NoError(t, err)

	found := box.Projects["p"]
	found.SandboxRead = []string{home}
	box.Projects["p"] = found

	out, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "holds the home folder")
}

func TestGateSandbox_AppliesOnlyToAProjectWithTheSandboxOnThatBuildsHere(t *testing.T) {
	t.Parallel()

	assert.True(t, newGateSandbox(sandboxedProject(model.SandboxOn, config.LocalHost), worktree.CloneLock{}, nil, gitexectest.Guard()).Applies("p", false))
	assert.False(t, newGateSandbox(sandboxedProject(model.SandboxOn, "cluster"), worktree.CloneLock{}, nil, gitexectest.Guard()).Applies("p", false))
	assert.True(t, newGateSandbox(sandboxedProject(model.SandboxOn, "cluster"), worktree.CloneLock{}, nil, gitexectest.Guard()).Applies("p", true))
	assert.False(t, newGateSandbox(sandboxedProject(model.SandboxOff, config.LocalHost), worktree.CloneLock{}, nil, gitexectest.Guard()).Applies("p", true))
}

func (*fakeEnforcer) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, errors.ErrUnsupported
}

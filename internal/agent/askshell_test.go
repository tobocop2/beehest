package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// shelled is a profile whose CLI starts every command with one shell.
type shelled struct {
	agent.Adapter
	shell string
}

func (s shelled) Profile() agent.Profile {
	p := s.Adapter.Profile()
	p.Shell = s.shell

	return p
}

func TestAskShell_RunsTheScriptWithTheReadPathsTheFolderAndTheEnvironmentOfTheStep(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	f.spec.Sandbox.Read, f.spec.Sandbox.GitDirs = []string{"/srv/read"}, []string{"/srv/git"}
	f.spec.Env["SHELL"], f.spec.Env["HTTPS_PROXY"], f.spec.Env["SSH_AUTH_SOCK"] = "/bin/sh", "http://proxy", "/tmp/agent.sock"
	f.spec.Token = "secret-token"

	got := agent.AskShell(context.Background(), f.spec, "printf %s \"$GIT_CONFIG_GLOBAL\"; pwd >&2", time.Minute)

	require.Zero(t, got.ExitCode, got.Stderr)
	assert.Equal(t, "/dev/null", got.Stdout, "git reads no config file of the owner")
	assert.Equal(t, f.work+"\n", got.Stderr)

	require.Len(t, enforcer.calls, 1)
	assert.Equal(t, "/bin/sh", enforcer.calls[0].Argv[0])
	assert.NotContains(t, enforcer.calls[0].Env, "HTTPS_PROXY=http://proxy")
	assert.NotContains(t, enforcer.calls[0].Env, "SSH_AUTH_SOCK=/tmp/agent.sock")

	for _, pair := range enforcer.calls[0].Env {
		assert.NotContains(t, pair, "secret-token", "a check holds no token")
	}

	plan := enforcer.plans[0]
	assert.Subset(t, plan.Read, []string{f.work, "/srv/read", "/srv/git", f.records}, "the paths of the step and the folder of its CLI")
	assert.True(t, plan.CloseNetwork)
	assert.Len(t, plan.Write, len(sandbox.SystemWrite())+1, "a run folder of its own and no path of the step")
	assert.Empty(t, f.spec.Sandbox.Temp, "the plan of the caller stays as it is")
}

func TestAskShell_StartsTheShellThatTheCliStarts(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, test := range map[string]struct{ profile, owner, want string }{
		"the shell of the owner":          {"", "/bin/bash", "/bin/bash"},
		"a shell that no agent CLI takes": {"", "/usr/sbin/nologin", "sh"},
		"no SHELL":                        {"", "", "sh"},
		"the one shell of the CLI":        {"sh", "/bin/zsh", "sh"},
	} {
		f, enforcer := confined(t, "")
		f.spec.Adapter = shelled{f.spec.Adapter, test.profile}
		f.spec.Env["SHELL"] = test.owner

		agent.AskShell(context.Background(), f.spec, "true", time.Minute)

		require.Len(t, enforcer.calls, 1, name)
		assert.Equal(t, test.want, filepath.Join(filepath.Dir(test.want), filepath.Base(enforcer.calls[0].Argv[0])), name)
	}
}

func TestAskShell_AScriptThatCannotStartSaysWhy(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Env["PATH"] = t.TempDir()

	got := agent.AskShell(context.Background(), f.spec, "true", time.Minute)

	assert.Equal(t, proc.ExitCapFailed, got.ExitCode)
	require.ErrorContains(t, got.SetupErr, "claude is not installed")

	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "absent"))

	require.ErrorIs(t, agent.AskShell(context.Background(), f.spec, "true", time.Minute).SetupErr, os.ErrNotExist)
}

func TestAskShell_ATimeLimitIsATimeLimit(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := confined(t, "")
	f.spec.Env["SHELL"] = "/bin/sh"
	require.NoError(t, exectest.Write(filepath.Join(f.records, "waits"), "#!/bin/sh\nexec sleep 30\n"))

	got := agent.AskShell(context.Background(), f.spec, "exec "+filepath.Join(f.records, "waits"), 100*time.Millisecond)

	assert.True(t, got.TimedOut)
}

func TestSandboxPlan_OpenedListsTheWorkFolderTheGitFoldersAndTheReadPaths(t *testing.T) {
	t.Parallel()

	plan := agent.SandboxPlan{Work: "/w", GitDirs: []string{"/g"}, Read: []string{"/r"}, Deny: []string{"/d"}}

	assert.Equal(t, []string{"/w", "/g", "/r"}, plan.Opened())
}

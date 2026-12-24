//go:build linux

package gaterun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// logSystemctl appends its words to the file ctl.log beside it.
const logSystemctl = "#!/bin/sh\necho \"$@\" >> \"$(dirname \"$0\")/ctl.log\"\n"

// fakeSystemctl puts a systemctl first on PATH that runs script, and returns the function that gives the calls that the script logged.
func fakeSystemctl(t *testing.T, script string) func() []string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "systemctl"), script))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")) //nolint:forbidigo // the test puts its own systemctl first

	return func() []string {
		text, err := os.ReadFile(filepath.Join(dir, "ctl.log")) //nolint:gosec // a path inside the test folder
		if os.IsNotExist(err) {
			return nil
		}

		require.NoError(t, err)

		return strings.Split(strings.TrimSpace(string(text)), "\n")
	}
}

// scopedBox is a sandbox over the recorder whose commands run in a scope.
func scopedBox(t *testing.T, e *recorder) Sandbox {
	t.Helper()

	box := boxOver(t, e)
	box.Scoped = func() bool { return true }

	return box
}

func TestSandbox_EachCommandGetsAScopeOfItsOwnThatStopsWhenItEnds(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeSystemctl(t, logSystemctl)
	enforcer := &recorder{}
	box := scopedBox(t, enforcer)

	_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	first := enforcer.cmd.Scope
	_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	require.NotEmpty(t, first)
	assert.NotEqual(t, first, enforcer.cmd.Scope)
	assert.Equal(t, []string{
		"--user kill --kill-whom=all --signal=SIGKILL " + first + ".scope",
		"--user kill --kill-whom=all --signal=SIGKILL " + enforcer.cmd.Scope + ".scope",
	}, calls())
}

func TestSandbox_ACommandThatItsLimitOrACancelEndsStillStopsItsScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeSystemctl(t, logSystemctl)
	enforcer := &recorder{block: true}
	box := scopedBox(t, enforcer)

	_, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 20*time.Millisecond)
	require.Equal(t, model.ExitTimedOut, code)

	require.Len(t, calls(), 1)
	assert.Contains(t, calls()[0], enforcer.cmd.Scope+".scope")

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, _ = box.Run(ctx, "p", t.TempDir(), []string{"true"}, nil, 0)

	require.Len(t, calls(), 2)
	assert.Contains(t, calls()[1], enforcer.cmd.Scope+".scope")
}

func TestSandbox_ACommandOfAnEngineWithNoScopesGetsNoneAndStopsNone(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeSystemctl(t, logSystemctl)

	for name, scoped := range map[string]func() bool{"no function": nil, "no scope starts": func() bool { return false }} {
		enforcer := &recorder{}
		box := boxOver(t, enforcer)
		box.Scoped = scoped

		_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

		assert.True(t, enforcer.ran, name)
		assert.Empty(t, enforcer.cmd.Scope, name)
	}

	assert.Empty(t, calls())
}

func TestSandbox_AScopeThatDoesNotStopIsNamedAfterTheOutputAndKeepsTheCode(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSystemctl(t, "#!/bin/sh\necho 'Access denied' >&2\nexit 1\n")
	enforcer := &recorder{code: 3}

	out, code := scopedBox(t, enforcer).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, 3, code)
	assert.Contains(t, out, "ran\nbeehest sandbox: the scope of the command did not stop, so a process of the command may still run: could not stop the systemd scope "+enforcer.cmd.Scope)
}

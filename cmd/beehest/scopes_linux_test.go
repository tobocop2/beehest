//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/proc"
)

// fakeScopes puts a systemd-run first on PATH that logs each call and then runs the text end. It returns the count of the calls.
func fakeScopes(t *testing.T, end string) func() int {
	t.Helper()

	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	require.NoError(t, exectest.Write(filepath.Join(dir, "systemd-run"), "#!/bin/sh\necho call >> "+calls+"\n"+end+"\n"))
	t.Setenv("PATH", dir+":/usr/bin:/bin")

	return func() int {
		text, err := os.ReadFile(calls) //nolint:gosec // a path inside the test folder
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}

		return strings.Count(string(text), "\n")
	}
}

func TestDepsOn_OneTestScopeDecidesForAgentStepsAndCommandSteps(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, tc := range map[string]struct {
		on, want        bool
		end             string
		calls, warnings int
	}{
		"a scope starts":     {on: true, want: true, end: "exit 0", calls: 1},
		"no scope starts":    {on: true, end: "echo no bus >&2; exit 1", calls: 1, warnings: 1},
		"the setting is off": {end: "exit 0"},
	} {
		calls := fakeScopes(t, tc.end)

		var logged strings.Builder

		table := newAdapters(nil, nil, nil)
		table.runLog = &runLog{out: &logged}
		cfg := config.Config{}
		cfg.Agents.ReapLeftovers = tc.on

		deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, table)
		commands, ok := deps.Commands.(engineCommands)
		require.True(t, ok)
		gates, ok := deps.Gate.(gateWithState)
		require.True(t, ok)
		require.NotNil(t, gates.sandbox.Scoped, "%s: a sandboxed gate", name)

		for range 2 {
			step, ok := commands.run.Exec(proc.ExecRunner{Binary: "sh"}).(proc.ExecRunner)
			require.True(t, ok)
			assert.Equal(t, tc.want, step.Reap, "%s: a command step", name)
			assert.Equal(t, tc.want, deps.Scoped(), "%s: an agent step", name)
			assert.Equal(t, tc.want, gates.sandbox.Scoped(), "%s: a sandboxed gate", name)
		}

		assert.Equal(t, tc.calls, calls(), "%s: one test scope for both kinds of step", name)
		assert.Equal(t, tc.warnings, strings.Count(logged.String(), "agent steps, command steps and sandboxed gates keep the kill of the process group only"), name)
	}
}

func TestDoctor_TheUserScopeCheckStartsATestScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	calls := fakeScopes(t, "echo no bus >&2; exit 1")

	err := newDoctor(newAdapters(nil, nil, nil), nil).UserScope()

	require.ErrorContains(t, err, "no bus")
	assert.Equal(t, 1, calls())
}

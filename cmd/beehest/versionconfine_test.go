package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// fakeVersionCLI prints the text of the file "version" beside it for --version. Before that it writes the file that the file "versionwrite" names, and it connects
// to the address that the file "versionconnect" names, as a CLI that fills its home folder and calls a server.
const fakeVersionCLI = `#!/bin/bash
here=$(dirname "$0")
if [ "$1" = "--version" ]; then
  if [ -e "$here/versionwrite" ]; then echo wrote > "$(cat "$here/versionwrite")" 2>/dev/null; fi
  if [ -e "$here/versionconnect" ]; then (exec 3<>"/dev/tcp/$(cat "$here/versionconnect")") 2>/dev/null; fi
  cat "$here/version"
  exit 0
fi
cat > /dev/null
`

// versionRun is a run of a fake CLI with a sandbox plan and the real enforcer of this machine.
type versionRun struct {
	spec    agent.Spec
	program string
	records string
	home    string
}

// versionAdapters are the adapters whose CLI the enforcer confines and whose version the runner reads before each step.
func versionAdapters() []struct {
	name    string
	kind    model.Agent
	adapter agent.Adapter
} {
	return []struct {
		name    string
		kind    model.Agent
		adapter agent.Adapter
	}{
		{"gemini", gemini.Name, gemini.New("/no/system/settings.json")},
		{"opencode", opencode.Name, opencode.New()},
	}
}

// newVersionRun returns a run of the fake CLI of the adapter with the real enforcer, or skips the test when no enforcer runs here.
func newVersionRun(t *testing.T, name string, kind model.Agent, adapter agent.Adapter) versionRun {
	t.Helper()

	enforcer, err := gitreads.ChooseEnforcer("")
	if err == nil {
		err = enforcer.Check()
	}

	if err != nil {
		t.Skip("no enforcer runs this CLI on this machine: " + err.Error())
	}

	records, home, config := t.TempDir(), t.TempDir(), t.TempDir()
	work, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	program := filepath.Join(records, name)
	require.NoError(t, exectest.Write(program, fakeVersionCLI))
	require.NoError(t, os.WriteFile(filepath.Join(records, "version"), []byte(adapter.Profile().SupportedFrom+"\n"), 0o600))
	t.Setenv("PATH", records+":/bin:/usr/bin")

	spec := agent.Spec{
		Adapter: adapter, Runner: model.Runner{Name: "main", Agent: kind, ConfigDir: config}, Dir: work, Prompt: "do the step\n", ConfigFolder: config,
		Env:     map[string]string{"PATH": records + ":/bin:/usr/bin", "HOME": home, "LC_ALL": "C"},
		Sandbox: &agent.SandboxPlan{Work: work, GitDirs: []string{t.TempDir()}}, Timeout: time.Minute, Enforcer: enforcer,
	}

	return versionRun{spec: spec, program: program, records: records, home: home}
}

// ask makes the fake CLI do what the file name says on --version: the text of the file is what it gets.
func (r versionRun) ask(t *testing.T, file, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(r.records, file), []byte(text), 0o600))
}

// unconfined runs the fake CLI for --version with no enforcer.
func (r versionRun) unconfined(t *testing.T) {
	t.Helper()

	require.NoError(t, exec.CommandContext(t.Context(), r.program, "--version").Run()) //nolint:gosec // the fake CLI that this test installed
}

func TestRealEnforcer_AVersionCallOfGeminiAndOpenCodeCannotWriteTheHomeFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for _, c := range versionAdapters() { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(c.name, func(t *testing.T) {
			run := newVersionRun(t, c.name, c.kind, c.adapter)

			// The positive control: the fake CLI writes under HOME when nothing confines it.
			control := filepath.Join(run.home, "written-by-the-control")
			run.ask(t, "versionwrite", control)
			run.unconfined(t)
			require.FileExists(t, control, "the fake CLI writes the home folder when it is not confined")

			confinedWrite := filepath.Join(run.home, "written-by-the-version-call")
			run.ask(t, "versionwrite", confinedWrite)

			got := agent.Runner{}.Run(context.Background(), run.spec)

			require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, "the version call ran under the enforcer and its output was read: "+got.Note)
			assert.NoFileExists(t, confinedWrite, "the version call under the enforcer cannot write the home folder")
		})
	}
}

func TestRealEnforcer_AVersionCallOfGeminiAndOpenCodeCannotConnectToTheNetwork(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for _, c := range versionAdapters() { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(c.name, func(t *testing.T) {
			run := newVersionRun(t, c.name, c.kind, c.adapter)

			listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)

			t.Cleanup(func() { _ = listener.Close() })

			var accepted atomic.Int32

			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}

					accepted.Add(1)

					_ = conn.Close()
				}
			}()

			// The /dev/tcp path of bash is host/port.
			run.ask(t, "versionconnect", strings.Replace(listener.Addr().String(), ":", "/", 1))

			// The positive control: the fake CLI connects when nothing confines it.
			run.unconfined(t)
			require.Eventually(t, func() bool { return accepted.Load() == 1 }, 10*time.Second, 10*time.Millisecond, "the fake CLI connects when it is not confined")

			got := agent.Runner{}.Run(context.Background(), run.spec)

			require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, "the version call ran under the enforcer and its output was read: "+got.Note)
			// A connection that the call made is accepted at once, so the count after the run is the count of the connections that got through.
			assert.Never(t, func() bool { return accepted.Load() > 1 }, 500*time.Millisecond, 10*time.Millisecond, "the version call under the enforcer reached the listener")
		})
	}
}

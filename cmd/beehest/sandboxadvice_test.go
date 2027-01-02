package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// The whole text of each refusal that the dry run prints, on a call with no sandbox keyword and on one with it. Only a refusal that offers to run the step with
// no sandbox says to remove the keyword.
func TestSandboxRefusalOf_OnlyARefusalThatOffersNoSandboxSaysToRemoveTheKeyword(t *testing.T) {
	t.Parallel()

	const advice = " The call sets sandbox itself, so to run it with no sandbox, also remove the sandbox keyword of the call."

	type setup struct {
		agent                        model.Agent
		goos                         string
		noFolder, noHome, noEnforcer bool
		nilEnforcer                  bool
	}

	cases := map[string]struct {
		setup        setup
		plain, boxed string
	}{
		"an agent with no sandbox": {
			setup{agent: "codex"},
			`codex has no sandbox, so a step with the sandbox on does not start. Set sandbox = "off" in the project, or use a runner whose agent has a sandbox: claude, gemini or opencode.`,
			`codex has no sandbox, so a step with the sandbox on does not start. Set sandbox = "off" in the project, or use a runner whose agent has a sandbox: claude, gemini or opencode.` + advice,
		},
		"Windows": {
			setup{agent: "claude", goos: "windows"},
			`claude runs commands with no sandbox on Windows, so a step with the sandbox on does not start. Set sandbox = "off" in the project to run it with no sandbox.`,
			`claude runs commands with no sandbox on Windows, so a step with the sandbox on does not start. Set sandbox = "off" in the project to run it with no sandbox.` + advice,
		},
		"no enforcer is named": {
			setup{agent: "gemini", nilEnforcer: true},
			`gemini has no sandbox of its own, and the step names no enforcer to run it under, so the step does not start. Set sandbox = "off" in the project to run it with no sandbox.`,
			`gemini has no sandbox of its own, and the step names no enforcer to run it under, so the step does not start. Set sandbox = "off" in the project to run it with no sandbox.` + advice,
		},
		"an enforcer that cannot run": {
			setup{agent: "gemini", noEnforcer: true},
			`gemini has no sandbox of its own, so beehest runs it under its own enforcer, and none can run here: none here. The step did not start. Use an enforcer that this system runs, or set sandbox = "off" in the project to run it with no sandbox.`,
			`gemini has no sandbox of its own, so beehest runs it under its own enforcer, and none can run here: none here. The step did not start. Use an enforcer that this system runs, or set sandbox = "off" in the project to run it with no sandbox.` + advice,
		},
		"bubblewrap that cannot run": {
			setup{agent: "claude", goos: "linux", noEnforcer: true},
			`claude runs under bubblewrap on this system, so that a sandboxed step writes only the folders of its plan, and the check of bubblewrap failed: no user namespaces. The step did not start. Install bubblewrap and allow unprivileged user namespaces, or set sandbox = "off" in the project to run it with no sandbox`,
			`claude runs under bubblewrap on this system, so that a sandboxed step writes only the folders of its plan, and the check of bubblewrap failed: no user namespaces. The step did not start. Install bubblewrap and allow unprivileged user namespaces, or set sandbox = "off" in the project to run it with no sandbox.` + advice,
		},
		"no config folder to copy the login from": {
			setup{agent: "opencode", noFolder: true},
			`the runner main has no config_dir, and opencode has no default config folder to copy its login from. The step did not start. Set config_dir on the runner.`,
			`the runner main has no config_dir, and opencode has no default config folder to copy its login from. The step did not start. Set config_dir on the runner.`,
		},
		"no home folder": {
			setup{agent: "gemini", noFolder: true, noHome: true},
			`the runner main has no config_dir, and beehest cannot find the home folder for the default config folder of its CLI. The step did not start. Set config_dir on the runner.`,
			`the runner main has no config_dir, and beehest cannot find the home folder for the default config folder of its CLI. The step did not start. Set config_dir on the runner.`,
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runner := model.Runner{Name: "main", Agent: c.setup.agent}
			if !c.setup.noFolder {
				runner.ConfigDir = t.TempDir()
			}

			home := t.TempDir()
			a := agents{
				adapter: func(name model.Agent) agent.Adapter { return agentEntries(nil)[name].build() },
				goos:    c.setup.goos,
				outer:   &fakeEnforcer{},
				home: func() (string, error) {
					if c.setup.noHome {
						return "", errors.New("no home")
					}

					return home, nil
				},
				enforcer: func(string) (sandbox.Enforcer, error) {
					switch {
					case c.setup.noEnforcer:
						return nil, errors.New("none here")
					case c.setup.nilEnforcer:
						return nil, nil //nolint:nilnil // a build that names no enforcer
					}

					return &fakeEnforcer{}, nil
				},
			}

			if c.setup.noEnforcer {
				a.outer = &brokenOuter{}
			}

			check := func(_ string, boxed bool) string { return a.sandboxRefusalOf(config.Project{}, runner, boxed) }

			assert.Contains(t, dryOutput(t, "", model.SandboxOn, check), "the runner main cannot run this step: "+c.plain+"\n")
			assert.Contains(t, dryOutput(t, ", sandbox = sandbox(network = [])", model.SandboxOff, check), "the runner main cannot run this step: "+c.boxed+"\n")
		})
	}
}

// A model server that needs the sandbox refuses a step with none, and a call with the sandbox keyword has one.
func TestSandboxRefusalOf_AModelServerThatNeedsTheSandboxSaysToTurnItOn(t *testing.T) {
	t.Parallel()

	a := agents{
		adapter:  func(name model.Agent) agent.Adapter { return agentEntries(nil)[name].build() },
		enforcer: func(string) (sandbox.Enforcer, error) { return &fakeEnforcer{}, nil },
	}
	runner := model.Runner{Name: "main", Agent: "gemini", ConfigDir: t.TempDir(), BaseURL: "http://127.0.0.1:4000"}
	check := func(_ string, boxed bool) string { return a.sandboxRefusalOf(config.Project{}, runner, boxed) }

	assert.Contains(t, dryOutput(t, "", model.SandboxOff, check), "the runner main cannot run this step: runner main: a gemini runner with base_url needs the sandbox, "+
		"so the step does not start. Give the step sandbox = sandbox() in the workflow file, or set sandbox = \"on\" in the project file. Then start a new run.\n")
	assert.NotContains(t, dryOutput(t, ", sandbox = sandbox(network = [])", model.SandboxOff, check), "cannot run this step")
}

// dryOutput is what a dry run prints for one agent call on the runner main, with the keywords more, under the sandbox mode and the check.
func dryOutput(t *testing.T, more string, mode model.SandboxMode, check func(string, bool) string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.md"), []byte("hello\n"), 0o600))
	file := filepath.Join(dir, "workflow.star")
	require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    agent(model = \"m\", prompt = \"a.md\", name = \"a\", runner = \"main\""+more+")\n"), 0o600))

	var out bytes.Buffer

	err := flow.DryRun(t.Context(), stepModules(), file, "12", map[string]string{}, &out, flow.WithSandbox(mode), flow.WithSandboxCheck(check))
	assert.Equal(t, strings.Contains(out.String(), "cannot run this step"), err != nil, "only a refusal fails the run: %s", out.String())

	return out.String()
}

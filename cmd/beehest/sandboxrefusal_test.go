package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// brokenOuter is an outer layer whose check fails.
type brokenOuter struct{ fakeEnforcer }

func (*brokenOuter) Check() error { return errors.New("no user namespaces") }

// sandboxMarks are words that stand only in a refusal of a step for its sandbox.
var sandboxMarks = []string{"has no sandbox", "needs the sandbox", "no config_dir", "none can run here", "check of bubblewrap failed", "names no enforcer"}

// The dry run and a step judge the sandbox of a runner alike, for each agent that the build has, so a new agent is covered with no change here.
func TestSandboxRefusalOf_SaysWhatAStepOfEachAgentSays(t *testing.T) {
	t.Parallel()

	refused := map[string]bool{}

	for name, entry := range agentEntries(nil) {
		for _, boxed := range []bool{true, false} {
			for _, enforced := range []bool{true, false} {
				for _, folder := range []bool{true, false} {
					for _, server := range []bool{true, false} {
						if server && entry.build().Profile().ModelServer == nil {
							continue // the load of the config refuses base_url for such an agent
						}

						id := fmt.Sprintf("%s sandbox=%t enforcer=%t config_dir=%t base_url=%t", name, boxed, enforced, folder, server)
						why, note := checkAndStep(t, name, entry.build(), boxed, enforced, folder, server)

						if why != "" {
							assert.Contains(t, note, why, id)

							refused[string(name)] = true

							continue
						}

						for _, mark := range sandboxMarks {
							assert.NotContains(t, note, mark, id)
						}
					}
				}
			}
		}
	}

	assert.ElementsMatch(t, slices.Sorted(maps.Keys(refused)), []string{"claude", "codex", "gemini", "opencode"}, "each agent has a case that stops")
}

// checkAndStep returns what the check of the dry run says about a step, and the note of the same step when it runs.
func checkAndStep(t *testing.T, name model.Agent, adapter agent.Adapter, boxed, enforced, folder, server bool) (string, string) {
	t.Helper()

	r := newSandboxRig(t)
	runner := model.Runner{Name: "main", Agent: name}

	if folder {
		runner.ConfigDir = filepath.Join(r.home, "login")
		require.NoError(t, os.MkdirAll(runner.ConfigDir, 0o700))
	}

	if server {
		runner.BaseURL = "http://127.0.0.1:4000"
	}

	a := r.f.agents
	a.runners = []model.Runner{runner}
	a.adapter = func(model.Agent) agent.Adapter { return adapter }
	a.run = runnerIn(&fstree.Folders{})
	a.env = map[string]string{"HOME": r.home, "PATH": t.TempDir()} // no agent CLI is here, so no step starts one
	a.enforcer = func(string) (sandbox.Enforcer, error) {
		if !enforced {
			return nil, errors.New("none on this machine")
		}

		return &fakeEnforcer{}, nil
	}

	a.outer = &fakeEnforcer{}
	if !enforced {
		a.outer = &brokenOuter{}
	}

	req := request()
	req.Resume, req.Model = "", ""

	if boxed {
		req.Sandbox = &model.Sandbox{}
	}

	got, err := a.Run(t.Context(), req)
	require.NoError(t, err)

	return a.sandboxRefusalOf(a.projects["p"], runner, boxed), got.Note
}

func TestSandboxRefusalOf_ARunnerWithNoAdapterHasNoAnswer(t *testing.T) {
	t.Parallel()

	a := agents{adapter: func(model.Agent) agent.Adapter { return nil }}

	assert.Empty(t, a.sandboxRefusalOf(config.Project{}, model.Runner{}, true))
}

// The wiring of beehest: the dry run of a sandboxed project refuses a Codex fallback, and names the setting.
func TestCheckWorkflow_TheDryRunRefusesACodexFallbackInASandboxedProject(t *testing.T) {
	t.Parallel()

	dir, home := t.TempDir(), t.TempDir()
	putFile(t, dir, config.RunnersFileName, `runner(name = "a", agent = "claude")`+"\n"+`runner(name = "c", agent = "codex")`+"\n")
	putFile(t, dir, "a.md", "hello\n")
	putFile(t, dir, "workflow.star", `def main(item):
    agent(model = "m", prompt = "a.md", name = "a", runner = "a", fallback = {"model": "f", "runner": "c", "free": True})
`)

	dryRun := func(sandboxed string) (int, string) {
		putFile(t, dir, "projects/hello.star", `project(source = "~/work/repo", base_branch = "main", gate = "true", test_report = "reports/*.xml", sandbox = "`+sandboxed+`", vars = {"runner": "a"})`+"\n")

		env := map[string]string{"HOME": home, "PATH": os.Getenv("PATH")}
		args := []string{"check", "workflow", "--dry-run", "--config", dir, "--project", "hello", filepath.Join(dir, "workflow.star")}

		var out, errOut bytes.Buffer

		code := cli.Execute(context.Background(), args, buildInfo(env, "dev", cli.Flow{}), env, &out, &errOut)

		return code, out.String() + errOut.String()
	}

	code, printed := dryRun("on")
	require.Equal(t, 1, code, printed)
	assert.Contains(t, printed, "the fallback runner c cannot run this step: codex has no sandbox")
	assert.Contains(t, printed, `Set sandbox = "off" in the project`)

	code, printed = dryRun("off")
	require.Equal(t, 0, code, printed)
	assert.False(t, strings.Contains(printed, "cannot run this step"), printed)
}

package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/local"
)

// freeFlow runs one step on the runner oc-1 with the free runner oc-free as its fallback.
const freeFlow = `def main(item):
    agent(model = "stubprov/m", runner = "oc-1", prompt = "prompts/a.md", name = "a", outputs = ["verdict"],
          fallback = {"model": "stubprov/m", "runner": "oc-free", "free": True})
`

// backgroundOpenCode writes a fake OpenCode 2.6.7 whose step writes its answer, reports cost in each turn and then waits for a command in the background,
// until beehest ends it. Its server names that command as the only open work. It returns the folder of the script.
func backgroundOpenCode(t *testing.T, cost string) string {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)

	lines, err := filepath.Abs(filepath.Join("..", "..", "internal", "agent", "opencode", "testdata", "background-2x.jsonl"))
	require.NoError(t, err)

	tools := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then echo 2.6.7; exit 0; fi\n" +
		"if [ \"$1\" = serve ]; then exec '" + self + "' " + fakeServeArg + " \"$@\" " + testProcessArg + " " + strconv.Itoa(os.Getpid()) + "; fi\n" +
		"case \"$3\" in\n" +
		"/api/experimental/job) echo '{\"data\":[{\"kind\":\"shell\",\"id\":\"sh_2bcae8548001JQ0rb2l65wfnZ6\",\"status\":\"running\"}]}'; exit 0 ;;\n" +
		"/api/session/active) echo '{\"data\":{}}'; exit 0 ;;\n" +
		"esac\n" +
		"echo '{\"verdict\":\"approve\"}' > \"$(grep -o '/[^ ]*output.json' | head -n 1)\"\n" +
		fmt.Sprintf("sed 's/\"cost\":0,/\"cost\":%s,/' '%s'\n", cost, lines) +
		"exec sleep 600\n"
	require.NoError(t, exectest.Write(filepath.Join(tools, "opencode"), script))

	return tools
}

// freeEngine is an engine whose runner oc-1 has spent its window, so a call moves to its fallback oc-free. Its agent steps do not wait for the quiet time
// after an answer.
func freeEngine(t *testing.T, tools string) *flow.Engine {
	t.Helper()

	cfg := config.Config{
		Runners:  []model.Runner{{Name: "oc-1", Agent: "opencode", ConfigDir: t.TempDir()}, {Name: "oc-free", Agent: "opencode", ConfigDir: t.TempDir()}},
		Pools:    map[model.Agent]config.Pool{"opencode": {"go_five_hour": 90}},
		Counted:  []config.CountedWindow{{Agent: "opencode", Name: "go_five_hour", Length: 5 * time.Hour, Anchor: countedEpoch, Budget: 1, Unit: config.UnitCalls, Max: 90}},
		Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Claims: local.Claims, Tracker: local.Tracker}}},
	}
	opts := flow.Options{Env: map[string]string{"PATH": tools + ":/usr/bin:/bin", "HOME": t.TempDir()}, StateDir: filepath.Join(t.TempDir(), "state"), Version: "v1", MaxConcurrent: 1, MaxReviewConcurrent: 1}
	require.NoError(t, os.Mkdir(opts.StateDir, 0o700))
	spendOneCall(t, opts.StateDir)

	table, err := engineAdapters(opts).started(t.Context(), cfg, opts)
	require.NoError(t, err)

	picks := newLogins(cfg, opts)
	deps := depsOn(cfg, opts, picks, table)
	steps, ok := deps.Agents.(agents)
	require.True(t, ok)

	steps.run = agent.Runner{AfterFunc: atOnce}.Run
	deps.Agents = steps

	engine, err := table.bindRunLog(picks.bind(flow.NewEngine(t.Context(), withModules(opts), deps)))
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	return engine
}

// spendOneCall adds the item 12 and one finished call of the runner oc-1 to the state folder.
func spendOneCall(t *testing.T, state string) {
	t.Helper()

	items, err := local.Open(t.Context(), config.Database{}, state, "p", time.Now)
	require.NoError(t, err)
	require.NoError(t, items.Add(t.Context(), "12", "an item", "its body"))
	require.NoError(t, items.Close())

	spent, err := ledger.Open(t.Context(), config.Database{}, state)
	require.NoError(t, err)
	require.NoError(t, spent.StartCall(t.Context(), ledger.Call{ID: "earlier", Login: "oc-1", At: time.Now()}))
	require.NoError(t, spent.EndCall(t.Context(), "earlier", "", sql.NullFloat64{}))
	require.NoError(t, spent.Close())
}

// atOnce is a timer in which the quiet time after an answer and the time to the second ask pass at once.
func atOnce(limit time.Duration, fire func()) agent.Timer {
	if limit == 5*time.Minute || limit == 5*time.Second {
		limit = 100 * time.Millisecond
	}

	return time.AfterFunc(limit, fire)
}

// runFree runs freeFlow with an OpenCode that reports cost, and returns the error of the run.
func runFree(t *testing.T, cost string) error {
	t.Helper()

	engine := freeEngine(t, backgroundOpenCode(t, cost))

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "prompts"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompts", "a.md"), []byte("Write to {{ .output_file }}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "workflow.star"), []byte(freeFlow), 0o600))

	_, err := engine.RunFile("12", "p", filepath.Join(dir, "workflow.star"), flow.RunSandbox(model.SandboxOff))

	return err
}

// A step on the free fallback that beehest ends early, while a command of the agent is still at work, holds its CLI to the promise of no cost.
func TestRunFile_AStepOnTheFreeFallbackThatEndsEarlyIsHeldToNoCost(t *testing.T) {
	t.Parallel()

	require.NoError(t, runFree(t, "0"), "a free step ends early and passes")
	assert.ErrorContains(t, runFree(t, "0.25"), "is declared free, and the step agent:a#1 of item 12 reported a cost of")
}

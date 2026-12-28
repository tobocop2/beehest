package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/local"
)

// Each builder of the engine counts the calls of a runner from the ledger of that engine. One recorded call spends the window of oc-1, so the call
// moves to its fallback, whose usage is unknown, and no agent starts. An engine that does not read its ledger says that the usage of oc-1 is unknown.
func TestEngineBuilders_TheWindowOfARunnerIsCountedFromTheLedgerOfTheEngine(t *testing.T) {
	t.Parallel()

	builders := map[string]func(context.Context, config.Config, flow.Options) (*flow.Engine, error){
		"newEngine": newEngine,
		"newEngineOn": func(ctx context.Context, cfg config.Config, opts flow.Options) (*flow.Engine, error) {
			return newEngineOn(ctx, cfg, opts, noUsage, engineAdapters(opts))
		},
	}

	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg, opts := usageFixture(t)
			cfg.Runners = []model.Runner{{Name: "oc-1", Agent: "opencode"}, {Name: "cx-1", Agent: "codex"}}
			cfg.Pools = map[model.Agent]config.Pool{"opencode": {"go_five_hour": 90}}
			cfg.Counted = []config.CountedWindow{{Agent: "opencode", Name: "go_five_hour", Length: 5 * time.Hour, Anchor: countedEpoch, Budget: 1, Unit: config.UnitCalls, Max: 90}}
			cfg.Projects = map[string]config.Project{"p": {Project: model.Project{Name: "p", Claims: local.Claims, Tracker: local.Tracker}}}
			opts.StateDir = t.TempDir() + "/state"
			opts.Version = "v1"
			opts.MaxConcurrent = 1
			opts.MaxReviewConcurrent = 1

			require.NoError(t, os.Mkdir(opts.StateDir, 0o700))

			items, err := local.Open(t.Context(), config.Database{}, opts.StateDir, "p", time.Now)
			require.NoError(t, err)
			require.NoError(t, items.Add(t.Context(), "12", "an item", "its body"))
			require.NoError(t, items.Close())

			spent, err := ledger.Open(t.Context(), config.Database{}, opts.StateDir)
			require.NoError(t, err)
			require.NoError(t, spent.StartCall(t.Context(), ledger.Call{ID: "earlier", Login: "oc-1", At: time.Now()}))
			require.NoError(t, spent.EndCall(t.Context(), "earlier", "", sql.NullFloat64{}))
			require.NoError(t, spent.Close())

			engine, err := build(t.Context(), cfg, opts)
			require.NoError(t, err)
			require.NoError(t, engine.Launch())
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

			dir := t.TempDir()
			require.NoError(t, os.Mkdir(dir+"/prompts", 0o700))
			require.NoError(t, os.WriteFile(dir+"/prompts/a.md", []byte("Write to {{ .output_file }}\n"), 0o600))
			file := dir + "/workflow.star"
			require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    agent(model = \"m\", runner = \"oc-1\", prompt = \"prompts/a.md\", name = \"a\", fallback = {\"model\": \"f\", \"runner\": \"cx-1\", \"free\": True})\n"), 0o600))

			_, err = engine.RunFile("12", "p", file, flow.RunSandbox(model.SandboxOff))

			require.ErrorContains(t, err, "the usage of the fallback runner cx-1 is unknown")
		})
	}
}

// A window in dollars counts nothing for an agent whose runs report no cost, so the config loader must know which agents report one.
func TestRegistry_TheAgentEntryHoldsWhetherTheCLIReportsACost(t *testing.T) {
	t.Parallel()

	agents := newAdapters(nil, nil, nil).registry().Agents

	require.False(t, agents[opencode.Name].NoCost, "OpenCode reports the dollars of each step")
	require.True(t, agents[codex.Name].NoCost, "Codex reports no dollars")
	require.True(t, agents[gemini.Name].NoCost, "Gemini CLI reports no dollars")
}

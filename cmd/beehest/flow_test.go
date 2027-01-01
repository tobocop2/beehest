package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/store/local"
)

func TestDepsOn_TheSentinelsOfTheHostEntriesReachTheEngineAsKeptErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("a host sentinel")
	table := newAdapters(nil, nil, nil)
	table.hosts = map[model.HostProvider]hostAdapter{ssh.Name: {sentinels: []error{sentinel}}}

	deps := depsOn(config.Config{}, flow.Options{}, logins{}, table)

	require.Equal(t, []error{sentinel, program.ErrOutputTooLong}, deps.Kept,
		"a gate or a merge keeps the sentinels that the host entries declare, so errors.Is finds them, and no retry follows a too long output")
}

func TestFactsOf_TheFactsOfTheProjectInTheConfigReachTheEngineAndAnUnknownProjectHasNone(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Vars: map[string]any{"limits": []any{"never run rm on a glob"}}}}}}
	facts := factsOf(cfg, newAdapters(nil, nil, nil))

	require.Equal(t, []any{"never run rm on a glob"}, facts("p").Vars["limits"])
	require.Equal(t, model.Project{}, facts("other"))
}

func TestDepsOn_TheEngineGetsWhetherEachRunnerOfTheConfigHasALineThatLoadsASkill(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Runners:  []model.Runner{{Name: "a", Agent: claude.Name}, {Name: "o", Agent: opencode.Name}, {Name: "x", Agent: "no-such-agent"}},
		Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p"}}},
	}

	deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	require.Equal(t, map[string]bool{"a": true, "o": false}, deps.Facts("p").RunnerSkillLoads, "the Claude runner has the line, the OpenCode runner has none, and a runner with no adapter is left out")
}

func TestDepsOn_TheEngineWritesTheForgeForARoundThroughTheRoundWriterOfTheBuild(t *testing.T) {
	t.Parallel()

	deps := depsOn(config.Config{}, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	require.IsType(t, roundWrites{}, deps.Rounds, "the engine writes the forge for a round as the writer role, so the build sets the writer of the rounds")
}

func TestDepsOn_TheEngineGetsTheSkillLineOfTheAgentOfEachRunner(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Runners:  []model.Runner{{Name: "a", Agent: claude.Name}, {Name: "o", Agent: opencode.Name}, {Name: "x", Agent: "no-such-agent"}},
		Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p"}}},
	}

	deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	require.Equal(t, "/beehest-skills:review", deps.SkillLine("a", "review"), "the Claude runner loads a skill from the plugin of the skills")
	require.Empty(t, deps.SkillLine("o", "review"), "OpenCode has no skill line")
	require.Empty(t, deps.SkillLine("x", "review"), "a runner whose agent has no adapter has none")
	require.Empty(t, deps.SkillLine("missing", "review"), "a runner that the config lacks has none")
}

func TestDepsOn_TheEngineGetsWhetherTheAgentOfEachRunnerCanCapItsCost(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Runners: []model.Runner{
		{Name: "a", Agent: claude.Name}, {Name: "o", Agent: opencode.Name}, {Name: "c", Agent: codex.Name}, {Name: "g", Agent: gemini.Name}, {Name: "x", Agent: "no-such-agent"},
	}}

	deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	for runner, want := range map[string]bool{"a": true, "o": true, "c": false, "g": false, "x": false, "missing": false} {
		require.Equal(t, want, deps.CapsCost(runner), runner)
	}
}

func TestFlowFactory_ARunForAnUnknownProjectEndsWithAnErrorAndNoPanic(t *testing.T) {
	t.Parallel()

	opts := flow.Options{StateDir: t.TempDir() + "/state", Version: "v1", MaxConcurrent: 1, MaxReviewConcurrent: 1, Env: map[string]string{}}

	engine, err := flowFactory().Engine(t.Context(), config.Config{Projects: map[string]config.Project{}}, opts)
	require.NoError(t, err)

	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	file := t.TempDir() + "/workflow.star"
	require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    gate(name = \"check\", run = [\"true\"])\n"), 0o600))

	_, err = engine.RunFile("12", "zzz", file, flow.RunSandbox(model.SandboxOff))

	require.ErrorContains(t, err, errUnknownProject.Error())
}

func TestLogins_NeverGuessAProjectTheConfigLacks(t *testing.T) {
	t.Parallel()

	picked := newLogins(config.Config{Runners: []model.Runner{{Name: "a"}}, Projects: map[string]config.Project{}}, flow.Options{})

	_, pickErr := picked.Pick(t.Context(), "zzz", "1", nil, false)

	require.ErrorIs(t, pickErr, errUnknownProject)
}

func TestFlowFactory_OpensTheClientAndTheEngineOverTheStateFolder(t *testing.T) {
	t.Parallel()

	opts := flow.Options{StateDir: t.TempDir() + "/state", Version: "v1", MaxConcurrent: 1, MaxReviewConcurrent: 1, Env: map[string]string{}}
	factory := flowFactory()

	client, err := factory.Client(t.Context(), config.Config{}, opts)
	require.NoError(t, err)
	require.NoError(t, client.Close())

	engine, err := factory.Engine(t.Context(), config.Config{Projects: map[string]config.Project{}}, opts)
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	bad := opts
	bad.StateDir = "relative"

	_, err = factory.Client(t.Context(), config.Config{}, bad)
	require.ErrorContains(t, err, "invalid flow options")

	_, err = factory.Engine(t.Context(), config.Config{}, bad)
	require.ErrorContains(t, err, "invalid flow options")
}

func TestFlowFactory_TheEngineOfTheRunCommandPicksTheRunnerFromTheUsageTheClaudeAdapterReads(t *testing.T) {
	t.Parallel()

	cfg, opts := usageFixture(t)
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

	engine, err := flowFactory().Engine(t.Context(), cfg, opts)
	require.NoError(t, err)

	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(dir+"/prompts", 0o700))
	require.NoError(t, os.WriteFile(dir+"/prompts/a.md", []byte("Write to {{ .output_file }}\n"), 0o600))
	file := dir + "/workflow.star"
	require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    agent(model = \"m\", prompt = \"prompts/a.md\", name = \"a\")\n"), 0o600))

	_, err = engine.RunFile("12", "p", file, flow.RunSandbox(model.SandboxOff))

	require.ErrorContains(t, err, "claude exited 7: fake-claude-ran")
}

func TestRegistry_TheAgentEntryHoldsWhetherTheCLIHasALineThatLoadsASkill(t *testing.T) {
	t.Parallel()

	agents := newAdapters(nil, nil, nil).registry().Agents

	require.True(t, agents[claude.Name].LoadsSkills, "Claude Code loads a skill from the first line of the prompt")
	require.False(t, agents[opencode.Name].LoadsSkills, "OpenCode has no such line")
}

func TestRegistry_TheAgentEntryHoldsWhetherASubagentCanEditInAStepWithNoEdits(t *testing.T) {
	t.Parallel()

	edits := map[model.Agent]bool{}
	for name, entry := range newAdapters(nil, nil, nil).registry().Agents {
		edits[name] = entry.SubagentsEdit
	}

	require.Equal(t, map[model.Agent]bool{claude.Name: true, opencode.Name: true, codex.Name: false, gemini.Name: false}, edits)
}

func TestRegistry_TheAgentEntryHoldsTheLoginVariablesOfTheProfile(t *testing.T) {
	t.Parallel()

	logins := map[model.Agent][]string{}
	for name, entry := range newAdapters(nil, nil, nil).registry().Agents {
		logins[name] = entry.LoginVars
	}

	require.Equal(t, map[model.Agent][]string{claude.Name: {"CLAUDE_CODE_OAUTH_TOKEN"}, opencode.Name: {"OPENCODE_PASSWORD"}, codex.Name: nil, gemini.Name: nil}, logins)
}

func TestRegistry_TheAgentEntryHoldsTheUsageWindowsOfTheProfile(t *testing.T) {
	t.Parallel()

	agents := newAdapters(nil, nil, nil).registry().Agents

	require.Equal(t, []model.WindowSpec{{Name: "five_hour", DefaultMax: 90}, {Name: "seven_day", DefaultMax: 95}}, agents[claude.Name].Windows)
	require.Empty(t, agents[opencode.Name].Windows, "OpenCode cannot report usage")
}

func TestDepsOn_TheEngineListsTheKeptFoldersOfAnItemFromTheStateFolder(t *testing.T) {
	t.Parallel()

	state := t.TempDir()
	kept := filepath.Join(state, worktree.KeptFolder, "p", "bb-1", "1")
	require.NoError(t, os.MkdirAll(kept, 0o700))

	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p"}}}}
	deps := depsOn(cfg, flow.Options{StateDir: state}, logins{}, newAdapters(nil, nil, nil))
	require.NotNil(t, deps.KeptTrees, "a build with a state folder lists the kept worktrees")

	got, err := deps.KeptTrees.Kept(t.Context(), "p", "bb-1")

	require.NoError(t, err)
	require.Equal(t, []string{kept}, got)
}

// newLogins is the logins of the run command: the pool pick reads the usage of each runner through the agent entries.
func newLogins(cfg config.Config, opts flow.Options) logins {
	return loginsCounting(cfg, readUsage(agentEntries(opts.Env)))
}

// The read of the engine carries a note that logs what the kill at its end could not end.
func TestEngineLogins_TheUsageReadLogsWhatItsKillLeft(t *testing.T) { //nolint:paralleltest // the read changes PATH for the process
	ps := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(ps, "ps"), "#!/bin/sh\nexit 1\n"))

	read := func(ctx context.Context, _ model.Runner) model.Reading {
		cmd := proc.GroupCommand(ctx, "/bin/sleep", []string{"30"}, t.TempDir())
		require.NoError(t, cmd.Start())
		t.Setenv("PATH", ps)
		require.NoError(t, proc.KillGroupNoted(ctx, cmd))
		require.Error(t, cmd.Wait(), "the program ended by a signal")

		return model.Unknown("no report")
	}

	var logged strings.Builder

	table := newAdapters(nil, nil, nil)
	table.runLog = &runLog{out: &logged}
	cfg := config.Config{Runners: []model.Runner{{Name: "one", Agent: claude.Name}}, Projects: map[string]config.Project{}}

	_, err := engineLogins(cfg, read, table).standing(t.Context(), "one")

	require.NoError(t, err)
	assert.Contains(t, logged.String(), `msg="processes may still run after a usage read" runner=one`)
}

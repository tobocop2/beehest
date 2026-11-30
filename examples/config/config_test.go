package config_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/config"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/local"
)

// registry is the adapter registry that the example config names: GitHub issues and forge, beads and local claims and the Claude agent.
func registry() config.Adapters {
	beadsEntry := func() *config.Entry {
		block := beads.Block()

		return &config.Entry{Block: &block, Tools: []string{"bd"}}
	}
	githubEntry := func() *config.Entry { return &config.Entry{Keys: []string{"repo"}, Tools: []string{"gh"}} }

	return config.Adapters{
		Trackers: map[model.TrackerName]*config.Entry{beads.Tracker: beadsEntry(), storegithub.Tracker: githubEntry()},
		Claims:   map[model.ClaimsName]*config.Entry{beads.Claims: beadsEntry(), local.Claims: {}},
		Forges:   map[model.ForgeName]*config.Entry{forgegithub.Name: githubEntry()},
		Agents:   map[model.Agent]*config.Entry{claude.Name: {Windows: claude.New(nil).Profile().Windows}},
	}
}

func TestLoadFolder_TheExampleConfigLoads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg, problems := config.LoadFolder(".", nil, registry())

	require.Empty(t, problems)
	require.Equal(t, []model.Runner{
		{Name: "claude-a", Agent: "claude", ConfigDir: filepath.Join(home, ".claude-profiles/a")},
		{Name: "claude-b", Agent: "claude", ConfigDir: filepath.Join(home, ".claude-profiles/b")},
	}, cfg.Runners)
	require.Equal(t, config.Pool{"five_hour": 90, "seven_day": 95}, cfg.Pools["claude"])
	require.Equal(t, 2, cfg.Agents.MaxConcurrent)
	require.ElementsMatch(t, []string{"example", "lilbee"}, slices.Collect(maps.Keys(cfg.Projects)))
	require.Equal(t, model.Project{Name: "example", Repo: "your-org/your-repo", Tracker: "github", Claims: "beads", Forge: "github", Blocks: map[string]*model.Block{"beads": model.NewBlock(filepath.Join(".", "projects", "example.star")+":12:18", []model.BlockEntry{model.TextEntry("prefix", "proj")})}, Tools: []string{"git", "bd", "gh"}, BaseBranch: "main", Gate: "make check", TestReport: "reports/*.xml", BuildHost: "local", PRLabel: "made-by-beehest", MaxSpawnDepth: config.DefaultMaxSpawnDepth, Sandbox: model.SandboxOn},
		cfg.Projects["example"].Project)
}

func TestLoadFolder_TheExampleConfigHoldsTheLilbeeProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	cfg, problems := config.LoadFolder(".", nil, registry())

	require.Empty(t, problems)
	entry, ok := cfg.Projects["lilbee"]
	require.True(t, ok, "projects/lilbee.star loads as the project lilbee")
	lilbee := entry.Project
	require.Equal(t, "tobocop2/lilbee", lilbee.Repo)
	require.Equal(t, model.TrackerName("github"), lilbee.Tracker)
	require.Equal(t, model.ForgeName("github"), lilbee.Forge)
	require.Equal(t, "main", lilbee.BaseBranch)
	require.Empty(t, lilbee.Gate)
	require.Equal(t, []string{"lint", "license-check", "format-check", "typecheck", "test", "test-presets", "test-shell"}, gateNames(lilbee.GateSteps))
}

// gateNames lists the step names in the order the gate runs them.
func gateNames(steps []model.GateSpec) []string {
	names := make([]string, 0, len(steps))
	for _, step := range steps {
		names = append(names, step.Name)
	}

	return names
}

func TestLoadFolder_TheExampleHoldsNoPlaceholderOrOwnerPath(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"runners.star", "projects/example.star", "projects/lilbee.star"} {
		text, err := fs.ReadFile(os.DirFS("."), name)
		require.NoError(t, err)
		require.NotContains(t, string(text), "decided in step")
		require.NotContains(t, string(text), "/Users/")
	}
}

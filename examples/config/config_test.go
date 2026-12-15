package config_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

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
	require.ElementsMatch(t, []string{"beehest", "example", "lilbee"}, slices.Collect(maps.Keys(cfg.Projects)))
	require.Equal(t, model.Project{Name: "example", Repo: "your-org/your-repo", Tracker: "github", Claims: "beads", Forge: "github", Blocks: map[string]*model.Block{"beads": model.NewBlock(filepath.Join(".", "projects", "example.star")+":12:18", []model.BlockEntry{model.TextEntry("prefix", "proj")})}, Tools: []string{"git", "bd", "gh"}, BaseBranch: "main", Gate: "make check", TestReport: "reports/*.xml", BuildHost: "local", PRLabel: "made-by-beehest", MaxSpawnDepth: config.DefaultMaxSpawnDepth, NotifyTimeout: config.DefaultNotifyTimeout, Sandbox: model.SandboxOn},
		cfg.Projects["example"].Project)
}

// loadLilbee loads the example folder and returns the project that projects/lilbee.star defines.
func loadLilbee(t *testing.T) model.Project {
	t.Helper()

	cfg, problems := config.LoadFolder(".", nil, registry())

	require.Empty(t, problems)
	entry, ok := cfg.Projects["lilbee"]
	require.True(t, ok, "projects/lilbee.star loads as the project lilbee")

	return entry.Project
}

func TestLoadFolder_TheExampleConfigHoldsTheLilbeeProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	lilbee := loadLilbee(t)

	require.Equal(t, "tobocop2/lilbee", lilbee.Repo)
	require.Equal(t, model.TrackerName("github"), lilbee.Tracker)
	require.Equal(t, model.ForgeName("github"), lilbee.Forge)
	require.Equal(t, model.ClaimsName("local"), lilbee.Claims)
	require.Equal(t, "main", lilbee.BaseBranch)
}

func TestLoadFolder_TheLilbeeGateRunsEachMakeCheckStepAndOpensWhatTheSandboxNeeds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	lilbee := loadLilbee(t)

	require.Empty(t, lilbee.Gate)
	require.Equal(t, []model.GateSpec{
		{Name: "lint", Command: "make lint"},
		{Name: "license-check", Command: "make license-check"},
		{Name: "format-check", Command: "make format-check"},
		{Name: "typecheck", Command: "make typecheck"},
		{Name: "test", Command: "make test", Report: "reports/*.xml"},
		{Name: "test-presets", Command: "make test-presets"},
		{Name: "test-shell", Command: "make test-shell"},
	}, lilbee.GateSteps)
	require.Equal(t, []string{"pypi.org", "files.pythonhosted.org"}, lilbee.GateNetwork)
	require.Equal(t, []string{"~/.local/bin", "~/.local/share/uv", "~/.cache/uv"}, lilbee.SandboxRead)
	require.Equal(t, []string{"~/.cache/uv"}, lilbee.GateAllowWrite)
}

func TestLoadFolder_TheBeehestProjectListsTheSecretScanStepAndGuardsItsFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	cfg, problems := config.LoadFolder(".", nil, registry())
	require.Empty(t, problems)

	beehest, ok := cfg.Projects["beehest"]
	require.True(t, ok, "projects/beehest.star loads as the project beehest")

	names := make([]string, 0, len(beehest.GateSteps))
	scan := model.GateSpec{}

	for _, spec := range beehest.GateSteps {
		names = append(names, spec.Name)

		if spec.Name == "secret-scan" {
			scan = spec
		}
	}

	require.Equal(t, []string{"check", "new-tests", "secret-scan"}, names)
	require.Equal(t, "export PATH=$HOME/go/bin:$PATH && sh scripts/secret-scan.sh", scan.Command)
	require.Empty(t, scan.Report)
	require.Equal(t, 5*time.Minute, scan.Timeout)
	require.Subset(t, beehest.GateProgram, []string{"scripts/", ".go-test-coverage.yml", ".gitleaks.json", ".gitleaks.toml", ".gitleaksignore"})

	_, err := os.Stat(filepath.Join("..", "..", "scripts", "secret-scan.sh"))
	require.NoError(t, err, "the step runs a script that the repository holds")
}

func TestLoadFolder_TheBeehestProjectListsTheNewTestsStepThatRunsTheScriptOfTheRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	cfg, problems := config.LoadFolder(".", nil, registry())
	require.Empty(t, problems)

	var step model.GateSpec

	for _, spec := range cfg.Projects["beehest"].GateSteps {
		if spec.Name == "new-tests" {
			step = spec
		}
	}

	// The whole command: the exempt globs are root documents and docs/ only (product text that go:embed reads, such as a prompt, is not exempt), and every variable comes before the script.
	require.Equal(t, "export PATH=$HOME/go/bin:/usr/local/go/bin:$PATH && NEW_TESTS_COMMAND='make test' NEW_TESTS_REPORT='reports/junit-*.xml' NEW_TESTS_RUNS='reports/json-runs.txt' NEW_TESTS_PATHS='**/*_test.go **/testdata/**' NEW_TESTS_EXEMPT='*.md docs/**' NEW_TESTS_CACHE=$HOME/.cache/beehest-new-tests sh scripts/gate-new-tests.sh", step.Command)
	require.Empty(t, step.Report)
	require.Equal(t, time.Hour, step.Timeout)

	_, err := os.Stat(filepath.Join("..", "..", "scripts", "gate-new-tests.sh"))
	require.NoError(t, err, "the step runs a script that the repository holds")
}

func TestLoadFolder_TheExampleHoldsNoPlaceholderOrOwnerPath(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"runners.star", "projects/example.star", "projects/lilbee.star", "projects/beehest.star"} {
		text, err := fs.ReadFile(os.DirFS("."), name)
		require.NoError(t, err)
		require.NotContains(t, string(text), "decided in step")
		require.NotContains(t, string(text), "/Users/")
	}
}

package cli_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// testAgents are four agents with the facts that init reads, and a default agent that is the agent of the first runner.
func testAgents() cli.InitAgents {
	return cli.InitAgents{
		List: []cli.InitAgent{
			{Name: "claude", Title: "Claude Code", Binary: "claude", ConfigDir: "~/.claude", Model: "sonnet"},
			{Name: "codex", Title: "Codex", Binary: "codex", ConfigDir: "~/.codex", ListModels: "Open codex and type /model to see the names", OwnSandbox: true, NeedsPrice: true},
			{Name: "gemini", Title: "the Gemini CLI", Binary: "gemini", ConfigDir: "~", ListModels: "Open gemini and type /model to see the names", NeedsPrice: true},
			{Name: "opencode", Title: "OpenCode", Binary: "opencode", ConfigDir: "~/.local/share", ListModels: "List the names with `opencode models`"},
		},
		Default: func(runners []model.Runner) model.Agent {
			if len(runners) == 0 {
				return ""
			}

			return runners[0].Agent
		},
	}
}

// agentPath is a PATH that holds one program for each name.
func agentPath(t *testing.T, names ...string) string {
	t.Helper()

	folder := t.TempDir()
	for _, name := range names {
		require.NoError(t, exectest.Write(filepath.Join(folder, name), "#!/bin/sh\n"))
	}

	return folder
}

// initWith runs init with the programs of agents on PATH and the flags as given.
func initWith(t *testing.T, path, confDir string, args ...string) (int, string, string) {
	t.Helper()

	return runInitRaw(t, map[string]string{"PATH": path}, append([]string{"--config", confDir}, args...)...)
}

// checkRepo makes a repository whose Makefile has a check target.
func checkRepo(t *testing.T) string {
	t.Helper()

	repo := initRepo(t, "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "Makefile"), []byte("check:\n\t@false\n"), 0o600))

	return repo
}

func TestInit_TheOneAgentOnPathGetsARunnerAndItsModel(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := checkRepo(t)

	code, stdout, stderr := initWith(t, agentPath(t, "claude"), confDir)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "runner(name = \"claude\", agent = \"claude\", config_dir = \"~/.claude\")\n\n# A dollar cap for each run and for the week. Both are off until you remove the \"#\".\n# A round does not start without the cap for the week. For a local model or a subscription,\n# replace that cap with allow_uncapped_rounds = True.\n# agents(max_run_budget_usd = 5, max_week_budget_usd = 50)\n",
		readText(t, filepath.Join(confDir, "runners.star")))
	assert.Contains(t, readText(t, filepath.Join(repo, initWorkflow)), "MODEL = \"sonnet\"\n")
	assert.Contains(t, stdout, "Agent: claude, model sonnet.\n"+
		"The gate is \"make check\", and it must write JUnit XML to reports/*.xml. The run tests this before it starts an agent.\n"+
		"No dollar cap is set. Set max_run_budget_usd in "+filepath.Join(confDir, "runners.star")+".\nA round also needs max_week_budget_usd or allow_uncapped_rounds = True in that file.\nNext: beehest doctor\n")
}

func TestInit_AnAgentWithItsOwnSandboxTurnsTheSandboxOffAndSaysSo(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := checkRepo(t)

	code, stdout, stderr := initWith(t, agentPath(t), confDir, "--agent", "codex", "--model", "m-1")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, readText(t, filepath.Join(confDir, initProject)), "sandbox = \"off\",")
	assert.Contains(t, readText(t, filepath.Join(confDir, "runners.star")), "# price(model = \"m-1\", input = 0, output = 0)\n")
	assert.Contains(t, readText(t, filepath.Join(repo, initWorkflow)), "MODEL = \"m-1\"\n")
	assert.Contains(t, stdout, "Codex runs in its own sandbox, so the project has sandbox = \"off\". The gate runs with no sandbox.\n")
}

func TestInit_RefusesAndWritesNothing(t *testing.T) { //nolint:paralleltest // the subtests change the folder of the process
	for name, test := range map[string]struct { //nolint:paralleltest // the subtests change the folder of the process
		path []string
		args []string
		want string
	}{
		"two_agents":    {[]string{"claude", "codex"}, nil, "found 2 agents on PATH: claude, codex. Name one: beehest init --agent claude"},
		"no_agent":      {nil, nil, "found no agent on PATH. Install Claude Code, Codex, the Gemini CLI or OpenCode, log in, then run beehest init again. To name one that is not on PATH, use --agent"},
		"unknown_agent": {nil, []string{"--agent", "cursor"}, "beehest has no agent \"cursor\". The agents are claude, codex, gemini and opencode"},
		"no_model":      {[]string{"opencode"}, nil, "opencode needs a model name. List the names with `opencode models`, then run: beehest init --agent opencode --model <name>"},
	} {
		t.Run(name, func(t *testing.T) {
			confDir := t.TempDir()
			repo := checkRepo(t)

			code, _, stderr := initWith(t, agentPath(t, test.path...), confDir, test.args...)

			require.NotEqual(t, 0, code)
			assert.Contains(t, stderr, test.want)
			assert.Empty(t, filesBelow(t, confDir))
			assert.Equal(t, []string{"Makefile"}, filesBelow(t, repo))
		})
	}
}

func TestInit_ARepositoryWithNoCheckTargetIsRefusedAndNothingIsWritten(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")

	code, _, stderr := initWith(t, agentPath(t, "claude"), confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "this repository has no `make check`. Name the command that runs its tests, and the JUnit XML files that it writes:\n"+
		"  beehest init --gate \"<command>\" --test-report \"<glob>\"\nIf your CI runs a script, that script is a good gate")
	assert.Empty(t, filesBelow(t, confDir))
	assert.Empty(t, filesBelow(t, repo))
}

func TestInit_AMissingMakeIsNamedAndNothingIsWritten(t *testing.T) {
	confDir := t.TempDir()
	repo := checkRepo(t)

	git, err := exec.LookPath("git")
	require.NoError(t, err)

	// A PATH that holds git and no make.
	tools := t.TempDir()
	require.NoError(t, os.Symlink(git, filepath.Join(tools, "git")))
	t.Setenv("PATH", tools)

	code, _, stderr := initWith(t, agentPath(t, "claude"), confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "`make` is not installed, so beehest cannot run `make check`. Install make, or name the command that runs the tests, and the JUnit XML files that it writes:\n"+
		"  beehest init --gate \"<command>\" --test-report \"<glob>\"")
	assert.NotContains(t, stderr, "this repository has no")
	assert.Empty(t, filesBelow(t, confDir))
	assert.Equal(t, []string{"Makefile"}, filesBelow(t, repo))
}

func TestInit_ANamedGateNeedsNoCheckTarget(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	initRepo(t, "main")

	code, _, stderr := initWith(t, agentPath(t, "claude"), confDir, "--gate", "./ci.sh")

	require.Equal(t, 0, code, stderr)
}

func TestInit_ARunnersFileIsKeptAndItsAgentIsTheOneOfTheWorkflow(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	writeConfig(t, confDir, "runners.star", "runner(name = \"mine\", agent = \"claude\")\n")
	repo := checkRepo(t)

	code, stdout, stderr := initWith(t, agentPath(t), confDir)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "runner(name = \"mine\", agent = \"claude\")\n", readText(t, filepath.Join(confDir, "runners.star")))
	assert.Contains(t, readText(t, filepath.Join(repo, initWorkflow)), "RUNNER = \"\"\n")
	assert.NotContains(t, stdout, "No dollar cap")
}

func TestInit_AnAgentThatIsNotTheDefaultOfTheRunnersFileIsNamedInTheWorkflow(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	writeConfig(t, confDir, "runners.star", "runner(name = \"a\", agent = \"claude\")\nrunner(name = \"local\", agent = \"opencode\")\n")
	repo := checkRepo(t)

	code, _, stderr := initWith(t, agentPath(t), confDir, "--agent", "opencode", "--model", "x/y")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, readText(t, filepath.Join(repo, initWorkflow)), "RUNNER = \"local\"\n")
}

func TestInit_ARunnersFileWithNoRunnerOfTheAgentIsRefusedWithTheLineToAdd(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	writeConfig(t, confDir, "runners.star", "runner(name = \"a\", agent = \"claude\")\n")
	repo := checkRepo(t)

	code, _, stderr := initWith(t, agentPath(t), confDir, "--agent", "opencode", "--model", "x/y")

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, filepath.Join(confDir, "runners.star")+" has no runner of the agent opencode. Add this line, then run beehest init again:\n"+
		"  runner(name = \"opencode\", agent = \"opencode\", config_dir = \"~/.local/share\")")
	assert.Equal(t, []string{"Makefile"}, filesBelow(t, repo))
}

func TestInit_ARunnersFileThatDoesNotLoadIsReported(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	writeConfig(t, confDir, "runners.star", "runner(\n")
	checkRepo(t)

	code, _, stderr := initWith(t, agentPath(t, "claude"), confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "runners.star")
}

func TestInit_AListOfOneAgentNamesItAlone(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	repo := checkRepo(t)
	only := testAgents()
	only.List = only.List[:1]

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"init", "--config", t.TempDir()}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x", Agents: only}, map[string]string{"PATH": agentPath(t)}, &stdout, &stderr)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr.String(), "found no agent on PATH. Install Claude Code, log in, then run beehest init again.")
	assert.Equal(t, []string{"Makefile"}, filesBelow(t, repo))
}

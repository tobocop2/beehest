package opencodelocal_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
)

func TestLoadFolder_TheOpenCodeLocalConfigFolderLoadsOneProjectAndOneRunner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	github := func() *config.Entry { return &config.Entry{Keys: []string{"repo"}, Tools: []string{"gh"}} }
	adapters := config.Adapters{
		Trackers: map[model.TrackerName]*config.Entry{"local": {}, "github": github()},
		Claims:   map[model.ClaimsName]*config.Entry{"local": {}},
		Forges:   map[model.ForgeName]*config.Entry{"github": github()},
		Agents:   map[model.Agent]*config.Entry{"opencode": {}},
	}

	cfg, problems := config.LoadFolder("config", nil, adapters)

	require.Empty(t, problems)
	require.Equal(t, []model.Runner{{Name: "local", Agent: "opencode", ConfigDir: filepath.Join(home, ".local/share")}}, cfg.Runners)
	require.Equal(t, 1, cfg.Agents.MaxConcurrent)
	require.Len(t, cfg.Projects, 1)

	project := cfg.Projects["example"].Project
	require.Equal(t, model.SandboxOn, project.Sandbox)
	require.Equal(t, model.TrackerName("github"), project.Tracker)
	require.Equal(t, model.ForgeName("github"), project.Forge)
	require.Equal(t, "reports/*.xml", project.TestReport)
}

func TestCheckWorkflow_ExitsZeroForTheOpenCodeLocalWorkflow(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "workflow.star"}, cli.BuildInfo{Registry: config.Adapters{}, Version: "x", Modules: []step.Module{flow.StepModule()}}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	require.Empty(t, stdout.String())
	require.Empty(t, stderr.String())
}

func TestCheckWorkflowDryRun_ExitsZeroForTheOpenCodeLocalWorkflowWithNoEnvironment(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "workflow.star", "--dry-run"}, cli.BuildInfo{Registry: config.Adapters{}, Version: "x", Modules: []step.Module{flow.StepModule()}}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	require.Contains(t, stdout.String(), "push:push")
}

func TestWorkflow_EveryAgentCallNamesTheRunnerTheModelAndTheSandbox(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	calls := regexp.MustCompile(`(?m)^[^#\n]*\bagent\(`).FindAll(text, -1)
	require.Len(t, calls, 4, "the workflow has plan, implement, review and fix")
	require.Len(t, regexp.MustCompile(`runner = RUNNER`).FindAll(text, -1), len(calls))
	require.Len(t, regexp.MustCompile(`model = MODEL`).FindAll(text, -1), len(calls))
	require.Regexp(t, `(?m)^MODEL = "lilbee/[^"]+"$`, string(text))
	require.Regexp(t, `(?m)^RUNNER = "local"$`, string(text))
	require.Len(t, regexp.MustCompile(`sandbox = sandbox\(\)`).FindAll(text, -1), len(calls), "no step calls a host: OpenCode reaches the model on the loopback address")
}

func TestPrompts_AStepThatEditsLeavesTheCommitToBeehest(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"implement.md", "fix.md"} {
		prompt, err := fs.ReadFile(os.DirFS("prompts"), name)
		require.NoError(t, err)

		require.Contains(t, string(prompt), "Do not run `git commit` or `git push`.", name)
		require.Contains(t, string(prompt), "Write the commit message to {{ .output_file }} as JSON", name)
		require.Contains(t, string(prompt), `"commit_subject"`, name)
	}
}

func TestGuide_PullsTheModelWithLilbeeAndGivesItsProviderBlock(t *testing.T) {
	t.Parallel()

	guide, err := os.ReadFile("README.md")
	require.NoError(t, err)

	pulled := regexp.MustCompile("lilbee model pull ([^` \n]+)").FindSubmatch(guide)
	require.NotNil(t, pulled, "the guide holds a pull command of lilbee")
	id := string(pulled[1])

	require.Contains(t, string(guide), "Model: "+id+"\n")
	require.Contains(t, string(guide), "LILBEE_CHAT_MODEL="+id+" ", "the server answers only for the configured chat model")
	require.Contains(t, string(guide), "LILBEE_NUM_CTX=65536 ", "the measured context size")
	require.Contains(t, string(guide), `"models": {"`+id+`": {`, "lilbee agent-config prints another id for this model, so the guide gives the block")
	require.Contains(t, string(guide), `"limit": {"context": 65536, "output": 8192}`, "OpenCode must compact before the context of the engine is full")
}

func TestGuide_NamesTheModelOfTheWorkflow(t *testing.T) {
	t.Parallel()

	guide, err := os.ReadFile("README.md")
	require.NoError(t, err)

	workflow, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	found := regexp.MustCompile(`(?m)^Model: (\S+)$`).FindSubmatch(guide)
	require.NotNil(t, found, "the guide holds one line: Model: <name>")
	require.Contains(t, string(workflow), `MODEL = "lilbee/`+string(found[1])+`"`)
}

func TestConfig_ThePriceLineDeclaresTheModelOfTheWorkflowFree(t *testing.T) {
	t.Parallel()

	runners, err := os.ReadFile("config/runners.star")
	require.NoError(t, err)

	workflow, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	found := regexp.MustCompile(`(?m)^MODEL = "([^"]+)"$`).FindSubmatch(workflow)
	require.NotNil(t, found)
	require.Contains(t, string(runners), `price(model = "`+string(found[1])+`", input = 0, output = 0)`)
}

// The init template has the test that runs both commands. This file has its own gate loop, so it holds the same advice.
func TestWorkflow_TheStopAfterGatesWithNoVerdictNamesCancelThenRun(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	require.Regexp(t, `(?m)^\s*fail\("REFUSE: the gate gave no verdict .* Then run beehest cancel %s, then beehest run %s, which starts again from the first step\."`, string(text))
}

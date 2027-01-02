package cli_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func runDry(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), append([]string{"check", "workflow", "--dry-run"}, args...), cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, env, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// roundProject is a project file whose vars hold the round settings of the remediation example. It sets sandbox = "off" because the test build
// has no sandbox enforcer, which refuses every local gate of a sandboxed project; check_workflow_sandbox_test.go pins that refusal.
// It names a forge because the workflow has a wait that names people, and that wait reads its answers from the comments of a forge item.
const roundProject = "project(repo = \"o/r\", forge = \"github\", source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\", sandbox = \"off\", vars = {\"round\": " +
	"{\"base\": \"integration\", \"owner\": \"owner\", \"owner_email\": \"owner@example.com\", \"lane_cap\": 3, \"fix_rounds\": 5, \"label\": \"beehest-round\"}})\n"

func TestCheckWorkflowDryRun_TheRemediationExampleIsARoundThatReadsTheEmptyDryQueueWithNoEnvironment(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/code.star", roundProject)

	// A dry run walks one run, so the pass that starts the host and reads the queue is a pass after pass 0.
	_, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", "--item", "round/integration", "--dry-run-pass", "1", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	assert.Empty(t, stderr)
	assert.Contains(t, stdout, "host_up:round-host#1", stdout)
	assert.Contains(t, stdout, "item_list:")
	assert.NotContains(t, stdout, "not run in a dry run: read the open items of the project")
	assert.NotContains(t, stdout, "env:")
}

func TestCheckWorkflowDryRun_AHostCommandThatNeedsAScriptOfTheRepositoryIsRefusedOnlyForAProjectWithARemoteBuildHost(t *testing.T) {
	t.Parallel()

	const remote = `build_host = "box", host = host(provider = "ssh", disk_floor_gb = 50), `

	project := strings.Replace(roundProject, "/srv/repo", "https://example.test/o/r.git", 1)

	for name, test := range map[string]struct {
		host, at string
		code     int
	}{
		"a remote build host and no commit":     {remote, "", 1},
		"a remote build host and a gated head":  {remote, ", at = tested.head", 0},
		"a project that builds on this machine": {"", "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeConfig(t, dir, "projects/code.star", strings.Replace(project, "sandbox = ", test.host+"sandbox = ", 1))
			writeConfig(t, dir, "w.star", "def main(item):\n    tested = gate()\n    command(name = \"mutation\", run = [\"sh\", \"scripts/m.sh\"], host = \"build\""+test.at+")\n")

			code, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", filepath.Join(dir, "w.star"))

			assert.Equal(t, test.code, code, stdout+stderr)
			assert.Equal(t, test.code == 1, strings.Contains(stdout+stderr, "it needs the file scripts/m.sh"), stdout+stderr)
		})
	}
}

func TestCheckWorkflowDryRun_PassZeroOfTheRemediationExampleEndsWithNextPass(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/code.star", roundProject)

	code, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", "--item", "round/integration", "--dry-run-pass", "0", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	require.Equal(t, 0, code, stdout)
	assert.Empty(t, stderr)
	assert.Contains(t, stdout, "next_pass:round-next-0#1")
	assert.NotContains(t, stdout, "item_list:", "a dry run walks one run, so pass 0 does not reach the queue read of pass 1")
}

func TestCheckWorkflowDryRun_ANegativePassIsRefusedWithTheNumber(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/code.star", roundProject)

	code, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", "--item", "round/integration", "--dry-run-pass", "-1", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "--dry-run-pass: no such pass: the pass number is -1. Give 0 or more")
	assert.NotContains(t, stdout, "host_up")
}

func TestCheckWorkflowDryRun_APassAboveZeroOfAnItemThatIsNoRoundIsRefused(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/code.star", roundProject)

	code, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", "--item", "12", "--dry-run-pass", "1", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "item 12 is no round item, so it has no pass 1")
	assert.NotContains(t, stdout, "preflight:", "the refusal comes before any step")
}

func TestCheckWorkflowDryRun_APassNumberWithoutDryRunIsRefused(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "--dry-run-pass", "1", filepath.Join("..", "..", "examples", "remediation", "workflow.star")}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.Equal(t, 2, code, stdout.String())
	assert.Contains(t, stderr.String(), "--dry-run-pass needs --dry-run")
}

func TestCheckWorkflowDryRun_TheRemediationExampleWithNoRoundInTheProjectVarsIsRefused(t *testing.T) {
	t.Parallel()

	code, stdout, _ := runDry(t, map[string]string{}, "--item", "round/integration", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	require.Equal(t, 1, code, stdout)
	assert.Contains(t, stdout, "REFUSE: the project vars hold no round.")
}

func TestCheckWorkflowDryRun_TheDefaultDryRunOfTheRemediationExampleWithATrackerItemWalksThePipeline(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/code.star", roundProject)

	_, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", "--item", "12", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	assert.Empty(t, stderr)
	assert.NotContains(t, stdout, "host_up:round-host", "a tracker item runs the pipeline, not a round")
	assert.Contains(t, stdout, "preflight:intake", "the pipeline starts with the intake check of the item")
}

// pipelineStdout is the dry run of the pipeline of the example for item 12, over a project file whose round settings take the changes. The project names the mutation command and the review skill that the pipeline reads.
func pipelineStdout(t *testing.T, change string) string {
	t.Helper()

	project := strings.Replace(roundProject, `vars = {`, `vars = {"mutation_command": ["sh", "m.sh"], "review_skill": "the-skill", `, 1)
	project = strings.Replace(project, `"label": "beehest-round"`, `"label": "beehest-round"`+change, 1)

	dir := t.TempDir()
	writeConfig(t, dir, "projects/code.star", project)

	_, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", "--item", "12", filepath.Join("..", "..", "examples", "remediation", "workflow.star"))

	assert.Empty(t, stderr)
	assert.Contains(t, stdout, " agent:implement#", "the dry run reaches the implement agent")

	return stdout
}

func TestCheckWorkflowDryRun_TheRemediationExampleWithALedgerFolderRunsTheAdmitStepBeforeTheImplementAgent(t *testing.T) {
	t.Parallel()

	stdout := pipelineStdout(t, `, "ledger_dir": "/ledger", "acceptance": "accept.sh", "base_result": "base.out"`)
	admit := strings.Index(stdout, " command:admit-implement#")

	assert.Positive(t, admit, stdout)
	assert.Less(t, admit, strings.Index(stdout, " agent:implement#"), "the admission check runs before the implement agent")
	assert.NotContains(t, pipelineStdout(t, ""), "admit-implement", "a round with no ledger_dir runs no admission check")
}

func TestCheckWorkflowDryRun_TheFactsOfANamedProjectHoldItsVars(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    fail(\"V=%r\" % facts().vars)\n")
	writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\", vars = {\"a\": [1]})\n")

	code, stdout, _ := runDry(t, map[string]string{}, "--config", dir, "--project", "code", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 1, code)
	assert.Contains(t, stdout, `V={"a": [1]}`)
}

func TestCheckWorkflowDryRun_ANamedProjectCapsTheDepthOfSpawnAndNoProjectHasTheDefaultCap(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def grand(item):\n    pass\n\ndef child(item):\n    r = gather(spawn(items = [\"22\"], entry = \"grand\"), failure = \"return\").results[0]\n    if not r.ok:\n        fail(r.error)\n\n"+
		"def main(item):\n    r = gather(spawn(items = [\"21\"], entry = \"child\"), failure = \"return\").results[0]\n    if not r.ok:\n        fail(r.error)\n")
	writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\", max_spawn_depth = 1)\n")

	code, stdout, _ := runDry(t, map[string]string{}, "--config", dir, "--project", "code", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 1, code)
	assert.Contains(t, stdout, "item 22 would run at depth 2, and the project has a cap of 1.")

	code, stdout, _ = runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stdout)
}

func TestCheckWorkflowDryRun_APlainRunWithoutTheFlagPrintsNoSteps(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", lintAndFixFile)

	code, stdout, _ := runCheckWorkflow(t, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code)
	assert.Empty(t, stdout)
}

func TestCheckWorkflowDryRun_ARedGateInTheFixtureMakesAWorkflowThatStopsAtARedGateExitOneAndTheDefaultExitsZero(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    g = gate(name = \"check\")\n    if not g.passed:\n        fail(\"the gate is red\")\n")
	file := filepath.Join(dir, "workflow.star")

	code, _, _ := runDry(t, map[string]string{}, file)
	require.Equal(t, 0, code)

	writeConfig(t, dir, "red.json", `{"gate:check": [{"passed": false}]}`)

	code, stdout, _ := runDry(t, map[string]string{}, "--fixture", filepath.Join(dir, "red.json"), file)
	require.Equal(t, 1, code)
	assert.Contains(t, stdout, "the gate is red")
}

func TestCheckWorkflowDryRun_AFailureInTheFilePrintsTheErrorAndExitsOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    fail(\"REFUSE: not today\")\n")

	code, stdout, _ := runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 1, code)
	assert.Contains(t, stdout, "error: ")
	assert.Contains(t, stdout, "REFUSE: not today")
	assert.Contains(t, stdout, "\nthe run stopped after ")
}

func TestCheckWorkflowDryRun_AStepThatTheDryRunDoesNotFakeEndsTheRunEarlyAndExitsThree(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    send(to = \"item:30\", topic = \"landed\", value = \"pr 5\", name = \"tell\")\n    fail(\"REFUSE: after the send\")\n")

	code, stdout, stderr := runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 3, code, stdout+stderr)
	assert.Contains(t, stdout, "not run in a dry run: send a message to an item")
	assert.True(t, strings.HasSuffix(strings.TrimSpace(stdout), "the dry run ended early at a step it does not fake: send a message to an item; the steps after it were not checked"), stdout)
}

func TestCheckWorkflowDryRun_AFullRunExitsZero(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    pass\n")

	code, stdout, stderr := runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stdout+stderr)
}

func TestCheckWorkflowDryRun_TheHelpTextNamesTheThreeExitCodes(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	cli.Execute(context.Background(), []string{"check", "workflow", "--help"}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.Contains(t, stdout.String(), "Exit 0")
	assert.Contains(t, stdout.String(), "Exit 1")
	assert.Contains(t, stdout.String(), "Exit 3")
}

func TestCheckWorkflowDryRun_TheHelpTextNamesTheWaitAndRecvKeysAndTheTimeOfADryRun(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	cli.Execute(context.Background(), []string{"check", "workflow", "--help"}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	for _, want := range []string{"wait:<label>", "recv:<label>", `"answer"`, `"value"`, "takes no real time"} {
		assert.Contains(t, strings.Join(strings.Fields(stdout.String()), " "), want)
	}
}

func TestCheckWorkflowDryRun_TheHelpTextNamesTheSkillCheckOfEachRunner(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	cli.Execute(context.Background(), []string{"check", "workflow", "--help"}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	text := strings.Join(strings.Fields(stdout.String()), " ")

	assert.Contains(t, text, "lists the skills that the prompts declare")
	assert.Contains(t, text, "A runner that lacks a skill gets one line that starts with runner <name>: and the run exits 1.")
}

func TestCheckWorkflowDryRun_AFileWithProblemsStopsBeforeTheRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def other(item):\n    pass\n")

	code, stdout, stderr := runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.NotEqual(t, 0, code)
	assert.Empty(t, stdout)
	assert.NotEmpty(t, stderr)
}

func TestCheckWorkflowDryRun_RefusesABadItemId(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", lintAndFixFile)

	code, stdout, stderr := runDry(t, map[string]string{}, "--item", "bad id!", filepath.Join(dir, "workflow.star"))

	require.NotEqual(t, 0, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "item id")
}

const reviewThenFix = "def main(item):\n    r = agent(name = \"review\", prompt = \"p.md\", model = \"sonnet\", outputs = [\"verdict\"])\n    if r.verdict == \"changes\":\n        agent(name = \"fix\", prompt = \"p.md\", model = \"sonnet\")\n        agent(name = \"review\", prompt = \"p.md\", model = \"sonnet\", outputs = [\"verdict\"])\n"

func TestCheckWorkflowDryRun_TheFixtureFlagSteersAReviewAndNeedsDryRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "p.md", "Judge the change. Nothing else.")
	writeConfig(t, dir, "workflow.star", reviewThenFix)
	writeConfig(t, dir, "sendback.json", `{"agent:review": [{"outputs": {"verdict": "changes"}}, {"outputs": {"verdict": "approve"}}], "agent:fix": {}}`)
	file := filepath.Join(dir, "workflow.star")

	code, stdout, _ := runDry(t, map[string]string{}, "--item", "12", file)
	require.Equal(t, 0, code, stdout)
	assert.NotContains(t, stdout, "agent:fix")

	code, stdout, _ = runDry(t, map[string]string{}, "--item", "12", "--fixture", filepath.Join(dir, "sendback.json"), file)
	require.Equal(t, 0, code, stdout)
	assert.Contains(t, stdout, "agent:fix")

	code, _, stderr := runCheckWorkflow(t, "--fixture", filepath.Join(dir, "sendback.json"), file)
	require.Equal(t, 2, code)
	assert.Contains(t, stderr, "--dry-run")
}

func TestCheckWorkflowDryRun_AFixtureThatTheRunDoesNotMatchExitsOneAndAFileThatCannotBeReadExitsTwo(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "p.md", "Judge the change. Nothing else.")
	writeConfig(t, dir, "workflow.star", reviewThenFix)
	writeConfig(t, dir, "unused.json", `{"agent:review": [{"outputs": {"verdict": "approve"}}, {"outputs": {"verdict": "approve"}}]}`)
	file := filepath.Join(dir, "workflow.star")

	code, stdout, _ := runDry(t, map[string]string{}, "--fixture", filepath.Join(dir, "unused.json"), file)
	require.Equal(t, 1, code)
	assert.Contains(t, stdout, "never made")

	code, _, stderr := runDry(t, map[string]string{}, "--fixture", filepath.Join(dir, "no-such-file.json"), file)
	require.Equal(t, 2, code)
	assert.Contains(t, stderr, "no-such-file.json")
}

func TestCheckWorkflowDryRun_TheOldFlagsAreRefused(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", lintAndFixFile)

	for _, flag := range []string{"--send-back", "--red-gate"} {
		code, _, stderr := runDry(t, map[string]string{}, flag, filepath.Join(dir, "workflow.star"))

		require.NotEqual(t, 0, code, flag)
		assert.Contains(t, stderr, "unknown flag: "+flag)
	}
}

func TestCheckWorkflowDryRun_TheFactsOfANamedProjectHoldTheRunnersOfTheConfigWithTheirSkillLoads(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    fail(\"R=%r\" % facts().runners)\n")
	writeConfig(t, dir, "runners.star", "runner(name = \"a\", agent = \"claude\")\nrunner(name = \"o\", agent = \"opencode\")\n")
	writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\")\n")

	adapters := registry()
	adapters.Agents[claude.Name] = &config.Entry{LoadsSkills: true}

	var stdout, stderr bytes.Buffer

	args := []string{"check", "workflow", "--dry-run", "--config", dir, "--project", "code", filepath.Join(dir, "workflow.star")}
	code := cli.Execute(context.Background(), args, cli.BuildInfo{Modules: modules(), Registry: adapters, Version: "x"}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 1, code, stderr.String())
	assert.Contains(t, stdout.String(), `R={"a": {"loads_skills": True}, "o": {"loads_skills": False}}`)
}

func TestCheckWorkflowDryRun_AProjectWithTheSandboxOnRefusesASandboxNoneStepAtTheCall(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		key  string
		want int
	}{
		"sandbox on":  {`, sandbox = "on"`, 1},
		"sandbox off": {`, sandbox = "off"`, 0},
		"key unset":   {``, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeConfig(t, dir, "workflow.star", "def main(item):\n    off = None\n    agent(name = \"a\", prompt = \"p.md\", model = \"m\", sandbox = off)\n")
			writeConfig(t, dir, "p.md", "hello\n")
			writeConfig(t, dir, "runners.star", "runner(name = \"a\", agent = \"claude\")\n")
			writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\""+test.key+")\n")

			code, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "code", filepath.Join(dir, "workflow.star"))

			assert.Equal(t, test.want, code, stdout+stderr)

			if test.want != 0 {
				assert.Contains(t, stdout, "sets sandbox = None")
			}
		})
	}
}

func TestCheckWorkflowDryRun_AWorkflowThatRefusesARunnerWithNoSkillLineEndsWithExitOneAndTheRefusal(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    for name, runner in facts().runners.items():\n        if not runner[\"loads_skills\"]:\n            fail(\"REFUSE: runner %s has no line that loads a skill before the first turn\" % name)\n")
	writeConfig(t, dir, "runners.star", "runner(name = \"a\", agent = \"claude\")\nrunner(name = \"o\", agent = \"opencode\")\n")
	writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\")\n")

	adapters := registry()
	adapters.Agents[claude.Name] = &config.Entry{LoadsSkills: true}

	var stdout, stderr bytes.Buffer

	args := []string{"check", "workflow", "--dry-run", "--config", dir, "--project", "code", filepath.Join(dir, "workflow.star")}
	code := cli.Execute(context.Background(), args, cli.BuildInfo{Modules: modules(), Registry: adapters, Version: "x"}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 1, code, stderr.String())
	assert.Contains(t, stdout.String(), "REFUSE: runner o has no line that loads a skill before the first turn")
	assert.NotContains(t, stdout.String(), "runner a has no line")

	withoutRunner := dir + "/without"
	writeConfig(t, withoutRunner, "workflow.star", "def main(item):\n    pass\n")

	code = cli.Execute(context.Background(), []string{"check", "workflow", "--dry-run", filepath.Join(withoutRunner, "workflow.star")}, cli.BuildInfo{Modules: modules(), Registry: adapters, Version: "x"}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stdout.String())
}

func TestCheckWorkflowDryRun_ACallOfPatchedShowsItsPatchRowAndTakesTheNewBranch(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    if patched(\"greeting\"):\n        facts()\n    else:\n        now()\n")

	code, stdout, stderr := runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stdout+stderr)
	assert.Regexp(t, `step \d+ DBOS\.patch-greeting: `, stdout, "the dry run names the patch in a row of its own")
	assert.Contains(t, stdout, "facts#1", "a new run takes the new branch")
	assert.NotContains(t, stdout, "now#1")
}

func TestCheckWorkflowDryRun_AFirstOfOverASpawnedRunReturnsTheRunThatEnded(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def child(item):\n    pass\n\n"+
		"def main(item):\n    e = first_of(runs = spawn(items = [\"21\"], entry = \"child\"))\n    if e.kind != \"run\" or not e.outcome.ok:\n        fail(\"got \" + e.kind)\n")

	code, stdout, _ := runDry(t, map[string]string{}, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stdout)
}

// skillConfig writes a config folder with two runners, a project and a workflow with one agent step whose prompt declares the skill s1.
func skillConfig(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    agent(name = \"a\", prompt = \"p.md\", model = \"m\")\n")
	writeConfig(t, dir, "p.md", "Run {{ skill \"s1\" }}.\n")
	writeConfig(t, dir, "runners.star", "runner(name = \"a\", agent = \"claude\")\nrunner(name = \"b\", agent = \"claude\")\n")
	writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\")\n")

	return dir
}

// skillRun runs the dry run of skillConfig with the reader, and returns the code, the output and the reads: each runner name with the skills that the reader got.
func skillRun(t *testing.T, reader cli.RunnerSkills, args ...string) (int, string, []string) {
	t.Helper()

	dir := skillConfig(t)
	adapters := registry()
	adapters.Agents[claude.Name] = &config.Entry{LoadsSkills: true}

	var stdout, stderr bytes.Buffer

	var reads []string

	if reader != nil {
		inner := reader
		reader = func(runner model.Runner, names []string) string {
			reads = append(reads, runner.Name+":"+strings.Join(names, ","))

			return inner(runner, names)
		}
	}

	full := append([]string{"check", "workflow", "--dry-run", "--config", dir, filepath.Join(dir, "workflow.star")}, args...)
	code := cli.Execute(context.Background(), full, cli.BuildInfo{Modules: modules(), Registry: adapters, RunnerSkills: reader, Version: "x"}, map[string]string{}, &stdout, &stderr)

	return code, stdout.String() + stderr.String(), reads
}

func TestCheckWorkflowDryRun_ARunnerThatLacksADeclaredSkillEndsWithExitOneAndNamesTheRunner(t *testing.T) {
	t.Parallel()

	lacking := func(runner model.Runner, _ []string) string {
		if runner.Name == "b" {
			return "runner b: the step names the skill s1, and /x/skills/s1 holds no SKILL.md."
		}

		return ""
	}

	code, out, reads := skillRun(t, lacking, "--project", "code")

	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "runner b: the step names the skill s1")
	assert.NotContains(t, out, "runner a:")
	assert.Equal(t, []string{"a:s1", "b:s1"}, reads, "each runner of the config is read, in the order of the file, with the declared skills")
}

func TestCheckWorkflowDryRun_TwoRunnersThatLackASkillGiveBothLines(t *testing.T) {
	t.Parallel()

	lacking := func(runner model.Runner, _ []string) string {
		return "runner " + runner.Name + ": the step names the skill s1, and /x/skills/s1 holds no SKILL.md."
	}

	code, out, _ := skillRun(t, lacking, "--project", "code")

	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "runner a: the step names the skill s1")
	assert.Contains(t, out, "runner b: the step names the skill s1")
	assert.Less(t, strings.Index(out, "runner a:"), strings.Index(out, "runner b:"), "the lines follow the order of the config")
}

func TestCheckWorkflowDryRun_NoProjectChecksNoRunner(t *testing.T) {
	t.Parallel()

	code, out, reads := skillRun(t, func(model.Runner, []string) string { return "runner a: refused" })

	assert.Equal(t, 0, code, out)
	assert.Empty(t, reads, "with no project the check reads no config and no runner")
}

func TestCheckWorkflowDryRun_ANilRunnerSkillsReaderSkipsTheCheck(t *testing.T) {
	t.Parallel()

	code, out, _ := skillRun(t, nil, "--project", "code")

	assert.Equal(t, 0, code, out)
}

func TestCheckWorkflowDryRun_EachRunnerIsReadWithTheDeclaredSkillsAndRunnersThatHoldThemPassWithExitZero(t *testing.T) {
	t.Parallel()

	code, out, reads := skillRun(t, func(model.Runner, []string) string { return "" }, "--project", "code")

	assert.Equal(t, 0, code, out)
	assert.Equal(t, []string{"a:s1", "b:s1"}, reads, "each runner of the config is read with the declared skills")
}

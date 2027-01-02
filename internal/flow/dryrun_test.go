package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
	trackerstore "github.com/tobocop2/beehest/internal/store"
)

// dryRoundFile is the file of the example as it is. A dry run of it runs the round over the empty dry queue.
var dryRoundFile = filepath.Join("..", "..", "examples", "remediation", "workflow.star")

// dryPipeline starts a dry run at the entry pipeline of the example, so that it walks the gate, the review and the fix round of one item.
var dryPipeline = WithEntry("pipeline")

// dryRoundVars are the vars of the example project: the round settings, which every entry of the example reads, with the changes of the test, and the command of the mutation step.
func dryRoundVars(change map[string]any) map[string]any {
	settings := with(map[string]any{
		"base": "integration", "owner": "owner", "owner_email": "owner@example.com", "merge": false,
		"lane_cap": json.Number("3"), "fix_rounds": json.Number("5"), "label": "beehest-round",
	}, change)

	return with(roundVars(settings), map[string]any{"mutation_command": []any{"sh", "scripts/mutation-pr.sh"}, "review_skill": exampleSkill})
}

// dryRound gives the dry run the vars of the example project.
var dryRound = WithVars(dryRoundVars(nil))

// dryLedger gives the dry run the vars of the example project with a ledger folder and the two acceptance lines, which turn on the admission check of the implement agent.
var dryLedger = WithVars(dryRoundVars(map[string]any{"ledger_dir": "/ledger", "acceptance": "accept.sh", "base_result": "base.out"}))

func dryFile(t *testing.T, text string) string {
	t.Helper()

	return writeFlow(t, text)
}

func TestDryRun_ThePipelineOfTheExamplePrintsEachStepInOrderAndEndsClean(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryRoundFile, "12", nil, &out, dryPipeline, dryRound)
	require.NoError(t, err, out.String())

	text := out.String()
	assert.Contains(t, text, "step 1 ")
	// The listing clips each line at dryOutLimit, so the test reads the head of each render record: the kind, the login and the model come first.
	assert.Equal(t, 6, strings.Count(text, `"login":"dry-run","model":`), "each of the six agent calls records the fake login and its model before the agent runs")
	assert.Contains(t, text, `"model":"opus"`)
	assert.Contains(t, text, `"model":"sonnet"`)
	assert.Positive(t, strings.Index(text, " agent:plan#2"), text)
	assert.Less(t, strings.Index(text, " agent:plan#2"), strings.Index(text, " agent:implement#3"), text)
	assert.Less(t, strings.Index(text, " agent:implement#3"), strings.Index(text, " agent:implement-sweep#4"), text)
	assert.Less(t, strings.Index(text, " agent:implement-sweep#4"), strings.Index(text, " agent:scoped-review-implement#5"), text)
	assert.Less(t, strings.Index(text, " agent:scoped-review-implement#5"), strings.Index(text, " agent:candidate-review#6"), text)
	assert.NotContains(t, text, "agent:fix")
	assert.NotContains(t, text, "FAILED")
}

func TestDryRun_AnAgentWithAStepCapRunsAtCostZero(t *testing.T) {
	t.Parallel()

	file := dryFile(t, bodyFlow(`a = agent(model = "m", prompt = "a.md", max_budget_usd = 2.5, name = "a")
command(run = ["show", str(a.cost_usd)], name = "show")
`))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "a.md"), []byte("hello\n"), 0o600))

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out), out.String())
	assert.NotContains(t, out.String(), "FAILED")
}

func TestDryRun_AnAgentWithAFallbackPrintsItBesideItsModel(t *testing.T) {
	t.Parallel()

	file := dryFile(t, bodyFlow(`agent(model = "paid", prompt = "a.md", name = "a", fallback = {"model": "free-model", "runner": "oc-free", "free": True})
agent(model = "paid", prompt = "a.md", name = "b")
`))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "a.md"), []byte("hello\n"), 0o600))

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out), out.String())
	assert.Contains(t, out.String(), `"fallback":"oc-free/free-model"`)
	assert.Equal(t, 1, strings.Count(out.String(), `"fallback":`), "the call with no fallback records none")
}

func TestDryRun_ALoginOfTheDryRunAlwaysStandsAtRoom(t *testing.T) {
	t.Parallel()

	standing, err := dryLogins{}.Standing(t.Context(), "project", "any-runner")

	require.NoError(t, err)
	assert.Equal(t, StandingRoom, standing.State, "a dry run never spends a window")
	assert.True(t, standing.Reset.IsZero())
}

func TestDryRun_ACommandWithASlotClassRunsItsFakeProgram(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	file := dryFile(t, bodyFlow(`command(run = ["mutate"], host = "box", slots = "mutation", name = "mutate")`))

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out), out.String())
	assert.Contains(t, out.String(), "command:mutate")
	assert.NotContains(t, out.String(), "FAILED")
}

func TestDryRun_AFailedRunNamesTheErrorWithItsLineAndTheLastStepOnItsOwnLine(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    x = 1 // 0\n"), "12", map[string]string{}, &out)
	require.Error(t, err)

	text := out.String()
	assert.Regexp(t, `(?m)^error: .*:2:\d+: .*$`, text)
	assert.Regexp(t, `(?m)^the run stopped after step \d+ \S+$`, text)
	assert.NotContains(t, text, "error after")
}

func TestDryRun_TheWritesToAPullRequestAndAnItemAreShownAndChangeNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    pr_comment(text = \"x\", key = \"k\", name = \"c\")\n    pr_open(title = \"t\", base = \"b\", name = \"o\")\n    item_create(title = \"t\", key = \"k\", assignee = \"alice\", name = \"i\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "pr_comment:c#1")
	assert.Contains(t, out.String(), "pr_open:o#1")
	assert.Contains(t, out.String(), "item_create:i#1")
}

func TestDryRun_PRFeedbackReadsNothingAndPRThreadResolveWritesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    r = pr_feedback(name = \"fb\")\n    w = pr_thread_resolve(thread = \"t1\", name = \"tr\")\n    if r.found or len(r.threads) != 0 or not w.resolved or not w.changed:\n        fail(\"the dry run showed a pull request with threads, or no resolve\")\n    command(run = [\"seen\"], name = \"seen\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "pr_feedback:fb#1")
	assert.Contains(t, out.String(), "pr_thread_resolve:tr#1")
	assert.Contains(t, out.String(), "command:seen#1", "the run passed the check: found is false with no thread, and the resolve is shown as done")
}

func TestDryRun_APushIsShownAndReturnsTheHeadWithNoPush(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    pushed = push(branch = \"b\", head = \"abc\", name = \"p\")\n    command(run = [pushed.head], name = \"seen\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "push:p#1")
	assert.Contains(t, out.String(), "command:seen#1")
}

func TestDryRun_APRFetchIsShownAndReturnsTheHeadOfTheDryForgeWithNoFetch(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    fetched = pr_fetch(pr = 1, name = \"f\")\n    if fetched.head == \"\":\n        fail(\"the dry run fetched no head\")\n    command(run = [fetched.head], name = \"seen\", at = \"\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "pr_fetch:f#1")
	assert.Contains(t, out.String(), "command:seen#1", "the run passed the check: the fetch gave a head")
}

func TestDryRun_AStepThatTheDryRunDoesNotFakeIsNotRunAndIsNotAnError(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), sendFlow(t, "item:30"), "12", map[string]string{}, &out)
	require.ErrorIs(t, err, ErrDryRunEndedEarly, out.String())

	assert.Contains(t, out.String(), "not run in a dry run: send a message to an item")
	assert.Contains(t, out.String(), "\nthe dry run ended early at a step it does not fake: ")
	assert.NotContains(t, out.String(), "this build cannot")
}

func TestDryRun_RemovesTheTemporaryFolderAfterAFailedRun(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)

	err := DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    fail(\"boom\")\n"), "12", map[string]string{}, &bytes.Buffer{})
	require.Error(t, err)

	left, readErr := os.ReadDir(temp)
	require.NoError(t, readErr)
	assert.Empty(t, left)
}

func TestDryRun_RemovesTheTemporaryFolderAfterASuccessfulRun(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    pass\n"), "12", map[string]string{}, &out), out.String())

	left, readErr := os.ReadDir(temp)
	require.NoError(t, readErr)
	assert.Empty(t, left)
}

func TestDryRun_TheCleanupStepsReadARemoteInsteadOfPrintingAGitError(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    fail(\"boom\")\n"), "12", map[string]string{}, &out)
	require.Error(t, err)

	assert.NotContains(t, out.String(), "could not read the branches of the remote")
	assert.NotContains(t, out.String(), "does not appear to be a git repository")
}

const dryGateAndStop = "def main(item):\n    g = gate(name = \"check\")\n    if not g.passed:\n        fail(\"the gate is red\")\n"

func TestDryRun_ADefaultRunPassesAWorkflowThatStopsAtARedGate(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, dryGateAndStop), "12", map[string]string{}, &out), out.String())
}

func TestDryRun_ARedGateRunEndsAWorkflowThatStopsAtARedGateWithAnError(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryFile(t, dryGateAndStop), "12", map[string]string{}, &out, WithFixture(fixtureOf(t, `{"gate:check": [{"passed": false}]}`)))

	require.Error(t, err)
	assert.Contains(t, out.String(), "the gate is red")
}

func TestDryRun_TheFirstGateIsRedAndTheRunWalksAFixRoundBeforeTheGatePasses(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	const text = "def main(item):\n    g = gate(name = \"check\")\n    if not g.passed:\n        agent(name = \"fix\", prompt = \"p.md\", model = \"sonnet\")\n        gate(name = \"check\")\n"

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFileWithPrompt(t, text), "12", nil, &out, WithFixture(fixtureOf(t, `{"gate:check": [{"passed": false}, {"passed": true}], "agent:fix": {}}`))), out.String())

	got := out.String()
	fix := strings.Index(got, "agent:fix")
	require.GreaterOrEqual(t, fix, 0, "no fix round ran:\n"+got)

	first := strings.Index(got, "gate:check#1")
	last := strings.LastIndex(got, "gate:check#")
	assert.Less(t, first, fix, "the fix round follows the red gate")
	assert.Greater(t, last, fix, "a gate follows the fix round")
}

// dryFileWithPrompt writes the workflow text beside a prompt file p.md and returns the workflow file.
func dryFileWithPrompt(t *testing.T, text string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.md"), []byte("Judge the change. Nothing else."), 0o600))

	flow := filepath.Join(dir, "workflow.star")
	require.NoError(t, os.WriteFile(flow, []byte(text), 0o600))
	copyLoopFiles(t, dir, text)

	return flow
}

func TestDryGate_StateIsTheHeadOfTheDryRunAndItsTree(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	head := rig.repo.must(t, "rev-parse", "HEAD")

	dir, state, err := newDryGate(rig.repo.dir, head, nil).State(t.Context(), "p", "i")

	require.NoError(t, err)
	assert.Equal(t, rig.repo.dir, dir)
	assert.Equal(t, gatepkg.State{Head: head, Tree: rig.repo.must(t, "rev-parse", "HEAD^{tree}"), Clean: true}, state)

	_, _, err = newDryGate(t.TempDir(), head, nil).State(t.Context(), "p", "i")
	require.Error(t, err, "a folder with no repository has no tree")
}

func TestDryGate_EveryRunPassesWithAPassedStepWhenNoFixtureScriptsIt(t *testing.T) {
	t.Parallel()

	gate := newDryGate(t.TempDir(), "h", nil)

	for range 2 {
		green, err := gate.Run(t.Context(), "p", "i", "", GateJob{})
		require.NoError(t, err)
		assert.True(t, green.Passed)
		assert.Equal(t, []GateStep{{Name: "command", Status: "pass"}}, green.Steps)
	}
}

func TestDryGate_AScriptedGateGivesRedThenGreen(t *testing.T) {
	t.Parallel()

	gate := newDryGate(t.TempDir(), "h", fixtureOf(t, `{"gate:check": [{"passed": false}, {"passed": true}]}`).start())
	job := GateJob{Call: "gate:check"}

	red, err := gate.Run(t.Context(), "p", "i", "", job)
	require.NoError(t, err)
	assert.False(t, red.Passed)
	assert.Equal(t, []GateStep{{Name: "command", Status: "fail", RC: 1}}, red.Steps)

	green, err := gate.Run(t.Context(), "p", "i", "", job)
	require.NoError(t, err)
	assert.True(t, green.Passed)
	assert.Equal(t, []GateStep{{Name: "command", Status: "pass"}}, green.Steps)

	_, err = gate.Run(t.Context(), "p", "i", "", job)
	require.ErrorContains(t, err, "gate:check call 3")
}

func TestDryGate_AGateCallWithNoNameIsNotScriptedAndPassesWithoutCountingACall(t *testing.T) {
	t.Parallel()

	script := fixtureOf(t, `{"gate:check": [{"passed": false}]}`).start()
	gate := newDryGate(t.TempDir(), "h", script)

	green, err := gate.Run(t.Context(), "p", "i", "", GateJob{})

	require.NoError(t, err)
	assert.True(t, green.Passed)
	require.ErrorContains(t, script.leftover(), "gate:check")
}

func TestDryGate_AGateCallWhoseKeyTheFileDoesNotListIsRefusedWithTheKeysOfTheFile(t *testing.T) {
	t.Parallel()

	gate := newDryGate(t.TempDir(), "h", fixtureOf(t, `{"gate:other": {}}`).start())

	_, err := gate.Run(t.Context(), "p", "i", "", GateJob{Call: "gate:check"})

	require.ErrorContains(t, err, "gate:check has no entry")
	require.ErrorContains(t, err, "[gate:other]")
	require.ErrorContains(t, err, "add the key gate:check to the fixture file")
}

func TestDryGate_AnObjectGateResultWithNoFieldPassesEveryCall(t *testing.T) {
	t.Parallel()

	gate := newDryGate(t.TempDir(), "h", fixtureOf(t, `{"gate:check": {}}`).start())

	for range 2 {
		green, err := gate.Run(t.Context(), "p", "i", "", GateJob{Call: "gate:check"})
		require.NoError(t, err)
		assert.True(t, green.Passed)
	}
}

// unmovedMarker is the name of the marker that the loop records at a fix with no commit.
var unmovedMarker = regexp.MustCompile(`^(DBOS\.patch-unmoved-fix-\d+)-[0-9a-f]{12}$`)

// remediationStepNames dry-runs the pipeline of the remediation example with the round settings of the example project, and returns the names of its steps in order.
func remediationStepNames(t *testing.T, options ...DryOption) []string {
	t.Helper()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryRoundFile, "12", nil, &out, append([]DryOption{dryPipeline, dryRound}, options...)...), out.String())

	var names []string

	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		fields := strings.Fields(line)
		require.GreaterOrEqual(t, len(fields), 3, line)
		assert.Equal(t, strconv.Itoa(len(names)+1), fields[1], line)

		// The marker of a fix with no commit ends with the commit of the dry repository, which differs between runs.
		names = append(names, unmovedMarker.ReplaceAllString(strings.TrimSuffix(fields[2], ":"), "$1"))
	}

	return names
}

// The pipeline of the example ends at the review: the round lands the approved head, so the step list of one item holds no merge.
func TestDryRun_TheStepListOfThePipelineOfTheExampleIsComplete(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{
		"origin", "claim", "item", "hold:start", "facts#1", "DBOS.patch-foreign-route", "pr_read:route#1", "DBOS.patch-parent-intake", "item_read:parent#1", "preflight:intake#1", "pr_read:intake#2", "DBOS.patch-remote-branch", "remote_branch:intake#1", "pr_history:history#1", "earlier_calls:spent-fix-scoped-1#1", "earlier_calls:spent-scoped-review-implement#2", "DBOS.patch-foreign-judgement", "item_read:origin#2", "DBOS.patch-claim-audit", "DBOS.patch-claim-unread", "DBOS.patch-commit-address", "command:commit-address#1", "DBOS.patch-domain-audit", "login#1",
		"agent:domain-audit#1/render", "agent:domain-audit#1/clear1", "phase", "DBOS.getResult", "agent:domain-audit#1/read1",
		"DBOS.patch-plan-question", "agent:plan#2/render", "agent:plan#2/clear1", "phase", "DBOS.getResult", "agent:plan#2/read1",
		"DBOS.patch-draft-text", "agent:implement#3/start", "agent:implement#3/render", "agent:implement#3/clear1", "phase", "DBOS.getResult", "agent:implement#3/read1", "agent:implement#3/commit",
		"agent:implement-sweep#4/start", "agent:implement-sweep#4/render", "agent:implement-sweep#4/clear1", "phase", "DBOS.getResult", "agent:implement-sweep#4/read1", "agent:implement-sweep#4/commit", "push:push-implement#1", "DBOS.patch-review-closing-line", "pr_open:draft#1", "DBOS.patch-scoped-draft-open", "pr_edit:draft-text-1#1", "earlier_reads:scope#1", "pr_closing:scope#1", "DBOS.patch-report-before-gate", "DBOS.patch-gate-when-ready",
		"DBOS.patch-base-fetch", "base_fetch:loop-base#1",
		"preflight:before-scoped-review-1#2", "pr_read:before-scoped-review-1#3",
		"agent:scoped-review-implement#5/render", "agent:scoped-review-implement#5/clear1", "phase", "DBOS.getResult", "agent:scoped-review-implement#5/read1",
		"command:candidate-lane-report#2", "gate:tip", "exclusive", "gate:stop", "DBOS.getResult", "gate:candidate-gate#1", "facts#2", "command:candidate-before-review-ancestor#3", "command:candidate-before-review-keywords#4",
		"host_job", "DBOS.getResult", "command:mutation#5", "preflight:before-review-1#3", "pr_read:before-review-1#4",
		"agent:candidate-review#6/render", "agent:candidate-review#6/clear1", "phase", "DBOS.getResult", "agent:candidate-review#6/read1", "pr_edit:closing-line#2", "pr_comment:approved#1", "DBOS.patch-answer-threads", "pr_feedback:threads-list#1",
		"worktree", "release",
	}, remediationStepNames(t))
}

// A project that sets vars.ci_wait adds one read of the CI after the checks before review and before the mutation run.
func TestDryRun_TheStepListOfThePipelineOfTheExampleWithACIWaitHoldsTheReadBeforeTheMutationRun(t *testing.T) {
	t.Parallel()

	ciWait := WithVars(with(dryRoundVars(nil), map[string]any{"ci_wait": map[string]any{"require": []any{}, "every": "1s", "rounds": json.Number("3")}}))

	assert.Equal(t, []string{
		"origin", "claim", "item", "hold:start", "facts#1", "DBOS.patch-foreign-route", "pr_read:route#1", "DBOS.patch-parent-intake", "item_read:parent#1", "preflight:intake#1", "pr_read:intake#2", "DBOS.patch-remote-branch", "remote_branch:intake#1", "pr_history:history#1", "earlier_calls:spent-fix-scoped-1#1", "earlier_calls:spent-scoped-review-implement#2", "DBOS.patch-foreign-judgement", "item_read:origin#2", "DBOS.patch-claim-audit", "DBOS.patch-claim-unread", "DBOS.patch-commit-address", "command:commit-address#1", "DBOS.patch-domain-audit", "login#1",
		"agent:domain-audit#1/render", "agent:domain-audit#1/clear1", "phase", "DBOS.getResult", "agent:domain-audit#1/read1",
		"DBOS.patch-plan-question", "agent:plan#2/render", "agent:plan#2/clear1", "phase", "DBOS.getResult", "agent:plan#2/read1",
		"DBOS.patch-draft-text", "agent:implement#3/start", "agent:implement#3/render", "agent:implement#3/clear1", "phase", "DBOS.getResult", "agent:implement#3/read1", "agent:implement#3/commit",
		"agent:implement-sweep#4/start", "agent:implement-sweep#4/render", "agent:implement-sweep#4/clear1", "phase", "DBOS.getResult", "agent:implement-sweep#4/read1", "agent:implement-sweep#4/commit", "push:push-implement#1", "DBOS.patch-review-closing-line", "pr_open:draft#1", "DBOS.patch-scoped-draft-open", "pr_edit:draft-text-1#1", "earlier_reads:scope#1", "pr_closing:scope#1", "DBOS.patch-report-before-gate", "DBOS.patch-gate-when-ready",
		"DBOS.patch-base-fetch", "base_fetch:loop-base#1",
		"preflight:before-scoped-review-1#2", "pr_read:before-scoped-review-1#3",
		"agent:scoped-review-implement#5/render", "agent:scoped-review-implement#5/clear1", "phase", "DBOS.getResult", "agent:scoped-review-implement#5/read1",
		"command:candidate-lane-report#2", "gate:tip", "exclusive", "gate:stop", "DBOS.getResult", "gate:candidate-gate#1", "facts#2", "command:candidate-before-review-ancestor#3", "command:candidate-before-review-keywords#4",
		"pr_checks:ci#1", "host_job", "DBOS.getResult", "command:mutation#5", "preflight:before-review-1#3", "pr_read:before-review-1#4",
		"agent:candidate-review#6/render", "agent:candidate-review#6/clear1", "phase", "DBOS.getResult", "agent:candidate-review#6/read1", "pr_edit:closing-line#2", "pr_comment:approved#1", "DBOS.patch-answer-threads", "pr_feedback:threads-list#1",
		"worktree", "release",
	}, remediationStepNames(t, ciWait))
}

// remediationRedGate scripts the pipeline of the remediation example: the gate of the candidate is red once, and every agent call takes the base result.
const remediationRedGate = `{
  "gate:candidate-gate": [{"passed": false}, {"passed": true}],
  "agent:domain-audit": {}, "agent:plan": {}, "agent:implement": {}, "agent:implement-sweep": {}, "agent:scoped-review-implement": {},
  "agent:fix-scoped-1": {}, "wait:unmoved-fix-1-answer": {"answer": "run the gate again"}, "agent:candidate-review": {}
}`

// A round that sets ledger_dir adds the step admit-implement between the plan and the implement agent. The commands after it count one more.
func TestDryRun_TheStepListOfThePipelineOfTheExampleWithALedgerFolderHoldsTheAdmitStepBeforeTheImplementAgent(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{
		"origin", "claim", "item", "hold:start", "facts#1", "DBOS.patch-foreign-route", "pr_read:route#1", "DBOS.patch-parent-intake", "item_read:parent#1", "preflight:intake#1", "pr_read:intake#2", "DBOS.patch-remote-branch", "remote_branch:intake#1", "pr_history:history#1", "earlier_calls:spent-fix-scoped-1#1", "earlier_calls:spent-scoped-review-implement#2", "DBOS.patch-foreign-judgement", "item_read:origin#2", "DBOS.patch-claim-audit", "DBOS.patch-claim-unread", "DBOS.patch-commit-address", "command:commit-address#1", "DBOS.patch-domain-audit", "login#1",
		"agent:domain-audit#1/render", "agent:domain-audit#1/clear1", "phase", "DBOS.getResult", "agent:domain-audit#1/read1",
		"DBOS.patch-plan-question", "agent:plan#2/render", "agent:plan#2/clear1", "phase", "DBOS.getResult", "agent:plan#2/read1",
		"command:admit-implement#2",
		"DBOS.patch-draft-text", "agent:implement#3/start", "agent:implement#3/render", "agent:implement#3/clear1", "phase", "DBOS.getResult", "agent:implement#3/read1", "agent:implement#3/commit",
		"agent:implement-sweep#4/start", "agent:implement-sweep#4/render", "agent:implement-sweep#4/clear1", "phase", "DBOS.getResult", "agent:implement-sweep#4/read1", "agent:implement-sweep#4/commit", "push:push-implement#1", "DBOS.patch-review-closing-line", "pr_open:draft#1", "DBOS.patch-scoped-draft-open", "pr_edit:draft-text-1#1", "earlier_reads:scope#1", "pr_closing:scope#1", "DBOS.patch-report-before-gate", "DBOS.patch-gate-when-ready",
		"DBOS.patch-base-fetch", "base_fetch:loop-base#1",
		"preflight:before-scoped-review-1#2", "pr_read:before-scoped-review-1#3",
		"agent:scoped-review-implement#5/render", "agent:scoped-review-implement#5/clear1", "phase", "DBOS.getResult", "agent:scoped-review-implement#5/read1",
		"command:candidate-lane-report#3", "gate:tip", "exclusive", "gate:stop", "DBOS.getResult", "gate:candidate-gate#1", "facts#2", "command:candidate-before-review-ancestor#4", "command:candidate-before-review-keywords#5",
		"host_job", "DBOS.getResult", "command:mutation#6", "preflight:before-review-1#3", "pr_read:before-review-1#4",
		"agent:candidate-review#6/render", "agent:candidate-review#6/clear1", "phase", "DBOS.getResult", "agent:candidate-review#6/read1", "pr_edit:closing-line#2", "pr_comment:approved#1", "DBOS.patch-answer-threads", "pr_feedback:threads-list#1",
		"worktree", "release",
	}, remediationStepNames(t, dryLedger))
}

func TestDryRun_TheStepListOfThePipelineOfTheExampleWithARedGateHoldsTheFixRound(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{
		"origin", "claim", "item", "hold:start", "facts#1", "DBOS.patch-foreign-route", "pr_read:route#1", "DBOS.patch-parent-intake", "item_read:parent#1", "preflight:intake#1", "pr_read:intake#2", "DBOS.patch-remote-branch", "remote_branch:intake#1", "pr_history:history#1", "earlier_calls:spent-fix-scoped-1#1", "earlier_calls:spent-scoped-review-implement#2", "DBOS.patch-foreign-judgement", "item_read:origin#2", "DBOS.patch-claim-audit", "DBOS.patch-claim-unread", "DBOS.patch-commit-address", "command:commit-address#1", "DBOS.patch-domain-audit", "login#1",
		"agent:domain-audit#1/render", "agent:domain-audit#1/clear1", "phase", "DBOS.getResult", "agent:domain-audit#1/read1",
		"DBOS.patch-plan-question", "agent:plan#2/render", "agent:plan#2/clear1", "phase", "DBOS.getResult", "agent:plan#2/read1",
		"DBOS.patch-draft-text", "agent:implement#3/start", "agent:implement#3/render", "agent:implement#3/clear1", "phase", "DBOS.getResult", "agent:implement#3/read1", "agent:implement#3/commit",
		"agent:implement-sweep#4/start", "agent:implement-sweep#4/render", "agent:implement-sweep#4/clear1", "phase", "DBOS.getResult", "agent:implement-sweep#4/read1", "agent:implement-sweep#4/commit", "push:push-implement#1", "DBOS.patch-review-closing-line", "pr_open:draft#1", "DBOS.patch-scoped-draft-open", "pr_edit:draft-text-1#1", "earlier_reads:scope#1", "pr_closing:scope#1", "DBOS.patch-report-before-gate", "DBOS.patch-gate-when-ready",
		"DBOS.patch-base-fetch", "base_fetch:loop-base#1",
		"preflight:before-scoped-review-1#2", "pr_read:before-scoped-review-1#3",
		"agent:scoped-review-implement#5/render", "agent:scoped-review-implement#5/clear1", "phase", "DBOS.getResult", "agent:scoped-review-implement#5/read1",
		"command:candidate-lane-report#2", "gate:tip", "exclusive", "gate:stop", "DBOS.getResult", "gate:candidate-gate#1", "preflight:before-fix-2#3", "pr_read:before-fix-2#4",
		"agent:fix-scoped-1#6/start", "agent:fix-scoped-1#6/render", "agent:fix-scoped-1#6/clear1", "phase", "DBOS.getResult", "agent:fix-scoped-1#6/read1", "agent:fix-scoped-1#6/commit", "DBOS.patch-scoped-draft",
		"DBOS.patch-unmoved-fix-1", "item_comment:unmoved-fix-1-note#1", "item_status:unmoved-fix-1-answer-hold#1", "wait:unmoved-fix-1-answer#1", "item_status:unmoved-fix-1-open#2",
		"command:candidate-lane-report#3", "gate:tip", "exclusive", "gate:stop", "DBOS.getResult", "gate:candidate-gate#2", "facts#2", "command:candidate-before-review-ancestor#4", "command:candidate-before-review-keywords#5",
		"host_job", "DBOS.getResult", "command:mutation#6", "preflight:before-review-2#4", "pr_read:before-review-2#5",
		"agent:candidate-review#7/render", "agent:candidate-review#7/clear1", "phase", "DBOS.getResult", "agent:candidate-review#7/read1", "pr_edit:closing-line#2", "pr_comment:approved#1", "DBOS.patch-answer-threads", "pr_feedback:threads-list#1",
		"worktree", "release",
	}, remediationStepNames(t, WithFixture(fixtureOf(t, remediationRedGate))))
}

func TestPrintDrySteps_FailsWhenTheStoreCannotOpenAndWhenTheClientIsClosed(t *testing.T) {
	t.Parallel()

	_, err := printDrySteps(t.Context(), Options{}, &bytes.Buffer{})
	require.Error(t, err)

	h := newHarness(t)

	client, err := OpenClient(t.Context(), h.opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	lines, last, err := dryLines(client)
	require.Error(t, err)
	assert.Empty(t, lines)
	assert.Equal(t, "the start", last)
}

func TestDryRun_ARefuseInTheFilePrintsTheErrorAndReturnsIt(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    fail(\"REFUSE: not today\")\n"), "12", map[string]string{}, &out)
	require.ErrorContains(t, err, "REFUSE: not today")
	assert.Contains(t, out.String(), "error: ")
	assert.Contains(t, out.String(), "REFUSE: not today")
}

func TestDryRun_RefusesAMissingFileAndASyntaxError(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.Error(t, DryRun(t.Context(), flowModules(), filepath.Join(t.TempDir(), "none.star"), "12", map[string]string{}, &out))
	require.Error(t, DryRun(t.Context(), flowModules(), dryFile(t, "def main(:\n"), "12", map[string]string{}, &out))
}

func TestDryRun_RefusesAStoppedContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.Error(t, DryRun(ctx, flowModules(), dryFile(t, defaultFlow), "12", map[string]string{}, &bytes.Buffer{}))
}

func TestDryRun_RefusesAnEnvironmentThatSetsDBOSVariables(t *testing.T) {
	t.Parallel()

	require.Error(t, DryRun(t.Context(), flowModules(), dryFile(t, defaultFlow), "12", map[string]string{"DBOS__APPVERSION": "x"}, &bytes.Buffer{}))
}

func TestDryRun_ARunThatEndsAtAStepItDoesNotFakeNamesTheStepOnTheLastLine(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), sendFlow(t, "item:30"), "12", map[string]string{}, &out)
	require.ErrorIs(t, err, ErrDryRunEndedEarly)

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	assert.Equal(t, "the dry run ended early at a step it does not fake: send a message to an item; the steps after it were not checked", lines[len(lines)-1])
}

func TestDryRun_AFullRunDoesNotReturnTheEndedEarlyError(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    pass\n"), "12", map[string]string{}, &out), out.String())
	assert.NotContains(t, out.String(), "ended early")
}

func TestDryFailure_AnAbsentErrorJoinedWithARealErrorIsAFailureAndPrintsBoth(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := dryFailure(&out, "step 3 x", fmt.Errorf("gather: %w", errors.Join(errNoItemList, errors.New("the child failed for real"))))

	require.Error(t, err)
	require.NotErrorIs(t, err, ErrDryRunEndedEarly)
	assert.Contains(t, out.String(), "the child failed for real")
	assert.Contains(t, out.String(), errNoItemList.Error())
	assert.Contains(t, out.String(), "the run stopped after step 3 x")
	assert.NotContains(t, out.String(), "not run in a dry run")
}

func TestDryFailure_SeveralAbsentErrorsAndNothingElseIsAPartialRun(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := dryFailure(&out, "step 3 x", errors.Join(errNoItemList, errNoHosts))

	require.ErrorIs(t, err, ErrDryRunEndedEarly)
	assert.Contains(t, out.String(), "the dry run ended early at a step it does not fake: ")
}

func TestDryRun_TheUsersGitConfigDoesNotRunInTheDryRepository(t *testing.T) {
	home := t.TempDir()
	hooks := filepath.Join(home, "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o750))
	require.NoError(t, exectest.Write(filepath.Join(hooks, "pre-commit"), "#!/bin/sh\nexit 1\n"))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\thooksPath = "+hooks+"\n[commit]\n\tgpgsign = true\n[init]\n\ttemplateDir = "+filepath.Join(home, "missing")+"\n"), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    pass\n"), "12", map[string]string{}, &out), out.String())
}

func TestDryRun_TheTemplateDirOfTheEnvironmentCopiesNothingIntoTheDryRepository(t *testing.T) {
	template := t.TempDir()
	hooks := filepath.Join(template, "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o750))
	require.NoError(t, exectest.Write(filepath.Join(hooks, "pre-commit"), "#!/bin/sh\nexit 1\n"))
	t.Setenv("GIT_TEMPLATE_DIR", template)

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    pass\n"), "12", map[string]string{}, &out), out.String())
}

func TestDryDeps_TheClockOfEachRunStartsAtTheFixedTime(t *testing.T) {
	t.Parallel()

	deps := dryDeps("/t", "h", "12", dryChoice{})

	assert.Equal(t, dryNow(), deps.Clock.Start)
	assert.Equal(t, "2030-01-02T03:04:05Z", dryNow().Format(time.RFC3339))
}

func TestDryRun_NowPrintsTheSameTextInTwoRuns(t *testing.T) {
	t.Parallel()

	file := dryFile(t, "def main(item):\n    fail(\"AT \" + now())\n")

	var first, second bytes.Buffer

	require.Error(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &first))
	require.Error(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &second))
	assert.Contains(t, first.String(), "AT 2030-01-02T03:04:05Z")
	assert.Equal(t, first.String(), second.String())
}

func TestDryDeps_EveryCollaboratorIsADryOne(t *testing.T) {
	t.Parallel()

	deps := dryDeps("/t", "h", "12", dryChoice{})

	assert.IsType(t, dryAgents{}, deps.Agents)
	assert.IsType(t, dryGate{}, deps.Gate)
	assert.IsType(t, dryLogins{}, deps.Logins)
	assert.IsType(t, dryLifecycle{}, deps.Lifecycle)
	assert.IsType(t, dryForge{}, deps.Forge)
	assert.IsType(t, dryTrees{}, deps.Trees)
	assert.IsType(t, dryBeats{}, deps.Beats)
	assert.IsType(t, dryCommands{}, deps.Commands)
	assert.IsType(t, dryItems{}, deps.Items)
	assert.IsType(t, dryWriter{}, deps.Writer)
	assert.IsType(t, dryReader{}, deps.Reader)
	assert.IsType(t, dryPreflight{}, deps.Preflight)
	assert.IsType(t, dryMerger{}, deps.Merge)
	assert.IsType(t, dryBatch{}, deps.Batch)
	assert.IsType(t, dryQueue{}, deps.Queue)
	assert.IsType(t, dryHosts{}, deps.Hosts)

	assert.Equal(t, []error{errNoCode}, deps.Kept, "a refused host command crosses a child run, so the dry run keeps that refusal and nothing else")
	assert.Nil(t, deps.Poll)
	assert.Equal(t, dryWait, deps.Clock.Watch, "a hand-off watch never sleeps real time in a dry run")
}

func TestDryLine_ShowsTheErrorOrTheResultOnOneLine(t *testing.T) {
	t.Parallel()

	assert.Contains(t, dryLine(1, dbos.StepInfo{StepName: "a", Error: assert.AnError}), "FAILED")
	assert.Equal(t, `step 2 b: map[k:1]`, dryLine(2, dbos.StepInfo{StepName: "b", Output: map[string]int{"k": 1}}))
	assert.Equal(t, "step 3 c: a b", dryLine(3, dbos.StepInfo{StepName: "c", Output: "a\n b"}))
	assert.Equal(t, "step 4 d: "+strings.Repeat("x", dryOutLimit)+"...", dryLine(4, dbos.StepInfo{StepName: "d", Output: strings.Repeat("x", 500)}))
	assert.Equal(t, "step 5 e: FAILED "+strings.Repeat("e", dryOutLimit)+"...", dryLine(5, dbos.StepInfo{StepName: "e", Error: errors.New(strings.Repeat("e", 500))}))
}

func TestDryRepo_FailsWhenTheFolderCannotBeMade(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := dryRepo(t.Context(), filepath.Join(file, "sub"), t.TempDir()+"/o")
	require.Error(t, err)

	_, err = dryRepo(t.Context(), t.TempDir()+"/ok", filepath.Join(file, "sub"))
	require.Error(t, err)

	_, err = dryRepo(t.Context(), t.TempDir()+"/ok", t.TempDir()+"/o")
	require.NoError(t, err)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = dryRepo(canceled, t.TempDir(), t.TempDir())
	require.Error(t, err)
}

func TestDryGate_ASubmitWithABasePointsTheRemoteBranchOfTheBaseAtTheParentOfTheHead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	head, err := dryRepo(t.Context(), dir, t.TempDir())
	require.NoError(t, err)

	gate := newDryGate(dir, head, nil)

	job, err := gate.Submit(t.Context(), "p", "i", "", "integration", "", "", model.Slot{})
	require.NoError(t, err)
	assert.Equal(t, "integration", job.Plan.Base)

	base, err := dryGit(t.Context(), dir, []string{"rev-parse", "refs/remotes/origin/integration"})
	require.NoError(t, err)
	parent, err := dryGit(t.Context(), dir, []string{"rev-parse", head + "^"})
	require.NoError(t, err)
	assert.Equal(t, parent, base)

	landing, err := newDryGate(filepath.Join(dir, "none"), head, nil).Submit(t.Context(), "p", "i", "", "", "", "", model.Slot{})
	require.NoError(t, err, "a gate with no base touches no repository")
	assert.Empty(t, landing.Plan.Base)

	_, err = newDryGate(dir, "no-such-commit", nil).Submit(t.Context(), "p", "i", "", "integration", "", "", model.Slot{})
	require.ErrorContains(t, err, "git exited")
}

func TestDryGate_TheTreeOfAResultIsTheTreeOfTheHeadOrAFixedTextWhenTheHeadIsNotInTheRepository(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	head, err := dryRepo(t.Context(), dir, t.TempDir())
	require.NoError(t, err)

	tree, err := dryGit(t.Context(), dir, []string{"rev-parse", head + "^{tree}"})
	require.NoError(t, err)

	result, err := newDryGate(dir, head, nil).Run(t.Context(), "p", "i", "", GateJob{})
	require.NoError(t, err)
	assert.Equal(t, tree, result.Tree)

	result, err = newDryGate(dir, "no-such-commit", nil).Run(t.Context(), "p", "i", "", GateJob{})
	require.NoError(t, err)
	assert.Equal(t, dryTree, result.Tree)
}

func TestDryRun_FailsWhenTheTemporaryFolderCannotBeMade(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "none"))

	require.Error(t, DryRun(t.Context(), flowModules(), dryFile(t, defaultFlow), "12", map[string]string{}, &bytes.Buffer{}))
}

func TestDryAgents_FailsWhenTheReviewFileCannotBeWritten(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{OutputFile: filepath.Join(file, "out.json"), Outputs: []string{"verdict"}})
	require.Error(t, err)
}

func TestDryAgents_WriteTheDeclaredOutputsOfTheRequestWhateverThePromptSays(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "outputs", "out.json")

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{Prompt: "Judge the change.", OutputFile: file, Outputs: []string{"verdict", "summary", "open"}})
	require.NoError(t, err)

	raw, err := os.ReadFile(file) //nolint:gosec // the test names its own output file
	require.NoError(t, err)
	assert.JSONEq(t, `{"verdict":"approve","summary":"0","open":""}`, string(raw), "a review approves with no open finding, and any other output is 0")
}

func TestDryAgents_TheUncausedOutputIsAnEmptyList(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "out.json")

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{OutputFile: file, Outputs: []string{"report", "uncaused"}})
	require.NoError(t, err)

	raw, err := os.ReadFile(file) //nolint:gosec // the test names its own output file
	require.NoError(t, err)
	assert.JSONEq(t, `{"report":"0","uncaused":"[]"}`, string(raw), "the text 0 is no JSON list, so a dry run would refuse in the filing of the workflow")
}

func TestDryAgents_TheHoldOutputIsEmpty(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "out.json")

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{OutputFile: file, Outputs: []string{"report", "hold"}})
	require.NoError(t, err)

	raw, err := os.ReadFile(file) //nolint:gosec // the test names its own output file
	require.NoError(t, err)
	assert.JSONEq(t, `{"report":"0","hold":""}`, string(raw), "the text 0 is a note, so a dry run would hold every item and refuse the note")
}

func TestDryAgents_TheOutputsOfTheReviewLedgerAreEmptyLists(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "out.json")

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{OutputFile: file, Outputs: []string{"findings", "resolved", "wontfix"}})
	require.NoError(t, err)

	raw, err := os.ReadFile(file) //nolint:gosec // the test names its own output file
	require.NoError(t, err)
	assert.JSONEq(t, `{"findings":"[]","resolved":"[]","wontfix":"[]"}`, string(raw), "the text 0 is no JSON list, so a dry run of a loop with a ledger would stop the item")
}

func TestDryAgents_WriteNoFileForACallWithNoDeclaredOutputs(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "out.json")

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{Prompt: "Write it to " + file + " as JSON", OutputFile: file})
	require.NoError(t, err)
	assert.NoFileExists(t, file)
}

func TestDryRun_AReviewPromptWithNoWriteInstructionStillGetsItsVerdict(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.md"), []byte("Judge the change. Nothing else."), 0o600))
	flow := filepath.Join(dir, "workflow.star")
	require.NoError(t, os.WriteFile(flow, []byte("def main(item):\n    r = agent(prompt = \"p.md\", model = \"sonnet\", outputs = [\"verdict\"])\n    if r.verdict !=\"approve\":\n        fail(\"not approved\")\n"), 0o600))

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), flow, "12", map[string]string{}, &out), out.String())
}

func TestDryRun_WithPassOneAFileThatCannotBeReadFailsTheRun(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), filepath.Join(t.TempDir(), "missing.star"), "round/integration", nil, &out, dryRound, WithPass(1))

	require.Error(t, err)
	assert.NotContains(t, out.String(), "host_up")
}

func TestDryRun_WithPassOneARoundWalksTheSecondPassAndStartsTheHostAndReadsTheQueue(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryRoundFile, "round/integration", nil, &out, dryRound, WithPass(1)), out.String())

	assert.Contains(t, out.String(), "host_up:round-host#1")
	assert.Contains(t, out.String(), "item_list:")
	assert.NotContains(t, out.String(), "FAILED")
}

func TestDryRun_APassBelowZeroOrAPassOfAnItemThatIsNoRoundIsRefusedBeforeAnyStep(t *testing.T) {
	t.Parallel()

	for name, call := range map[string]struct {
		item   string
		number int
	}{"below zero": {"round/integration", -1}, "no round item": {"12", 2}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			err := DryRun(t.Context(), flowModules(), dryRoundFile, call.item, nil, &out, dryRound, WithPass(call.number))

			require.ErrorIs(t, err, errNoSuchPass)
			assert.Empty(t, out.String())
		})
	}
}

func TestDryRun_ARoundRunsWithNoEnvironmentVariablesToTheEndOverTheEmptyDryQueue(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	// The round reads every setting from the project vars, so the run has no environment at all.
	require.NoError(t, DryRun(t.Context(), flowModules(), dryRoundFile, "round/integration", nil, &out, dryRound), out.String())

	// A dry run runs the round item as pass 0 and starts no pass after it: the pass records the base reds and asks for the next one.
	assert.Contains(t, out.String(), "round_pass:round-pass#1")
	assert.Contains(t, out.String(), "next_pass:round-next-0#1")
	assert.Contains(t, out.String(), "host_teardown:round-teardown#1")
	assert.NotContains(t, out.String(), "not run in a dry run")
	assert.NotContains(t, out.String(), "FAILED")
	assert.NotContains(t, out.String(), "env:")
}

func TestDryRun_TheSwarmExampleFilesItsBacklogAndChecksTheStopFileThenReadsTheEmptyOpenWorkToTheEnd(t *testing.T) {
	t.Parallel()

	env := map[string]string{"SWARM": "s1", "REPO": "o/r", "BASE": "integration", "OWNER_LOGIN": "owner", "OWNER_EMAIL": "owner@example.com"}

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), filepath.Join("..", "..", "examples", "swarm", "workflow.star"), "12", env, &out), out.String())

	for _, step := range []string{"item_create:create-1#1", "command:stop-0#1", "item_list:q-0-items#1", "pr_list:q-0-pulls#1", "run_read:q-0-runs#1", "item_comment:report#1"} {
		assert.Contains(t, out.String(), step)
	}
}

func TestDryRun_TheQueueExampleReadsTheOpenWorkOverTheEmptyDryQueueToTheEnd(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), filepath.Join("..", "..", "examples", "queue", "workflow.star"), "12", map[string]string{"BASE": "main", "OWNER_LOGIN": "owner"}, &out), out.String())

	for _, step := range []string{"item_list:q-0-items#1", "pr_list:q-0-pulls#1", "pr_list:q-0-all-pulls#2", "pr_merged:q-0-merged#1", "run_read:q-0-runs#1"} {
		assert.Contains(t, out.String(), step)
	}
}

// absentSteps reads the source files of the package, type-checks them, and returns the step text of every absent-collaborator error that the engine can return.
// A literal whose step the type checker cannot read as a constant text fails the test, so no form of the literal hides from the scan.
func absentSteps(t *testing.T) []string {
	t.Helper()

	names, err := filepath.Glob("*.go")
	require.NoError(t, err)

	fset := token.NewFileSet()

	var files []*ast.File

	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		parsed, parseErr := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, parseErr)

		files = append(files, parsed)
	}

	steps, unreadable, checkErr := scanAbsentSteps(fset, files)
	require.Error(t, checkErr, "control: the type check meets the imports that the scan refuses")
	assert.Empty(t, unreadable, "an absentError literal has a step that the scan cannot read as a constant text")

	return steps
}

// onlyThisPackage is the importer of the scan. It refuses every import: the step of an absentError is a constant of the package itself, so the scan needs no other package.
type onlyThisPackage struct{}

func (onlyThisPackage) Import(path string) (*types.Package, error) {
	return nil, errors.New("the scan reads one package only, not " + path)
}

// scanAbsentSteps type-checks the files and returns the step text of each absentError literal, with the positions of the literals whose step is not a constant text.
// The checker reports an error for each use of an imported name. The scan ignores them, because the literals and their constants do not use an imported name.
// It also returns the first error of the checker, which the caller asserts: the importer refuses every import, so a check of a real file has one.
func scanAbsentSteps(fset *token.FileSet, files []*ast.File) (steps, unreadable []string, checkErr error) {
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: onlyThisPackage{}, Error: func(error) {}}
	_, checkErr = conf.Check("flow", fset, files, info)

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}

			named, isNamed := info.TypeOf(lit).(*types.Named)
			if !isNamed || named.Obj().Name() != "absentError" {
				return true
			}

			if text, read := absentStepOf(info, named, lit); read {
				steps = append(steps, text)
			} else {
				unreadable = append(unreadable, fset.Position(lit.Pos()).String())
			}

			return true
		})
	}

	return steps, unreadable, checkErr
}

// absentStepOf returns the step text of one absentError literal, keyed or positional, when the step is a constant text.
func absentStepOf(info *types.Info, named *types.Named, lit *ast.CompositeLit) (string, bool) {
	fields, isStruct := named.Underlying().(*types.Struct)
	if !isStruct {
		return "", false
	}

	for i, element := range lit.Elts {
		value := element

		if pair, keyed := element.(*ast.KeyValueExpr); keyed {
			key, isKey := pair.Key.(*ast.Ident)
			if !isKey || key.Name != "step" {
				continue
			}

			value = pair.Value
		} else if i >= fields.NumFields() || fields.Field(i).Name() != "step" {
			continue
		}

		known := info.Types[value].Value
		if known == nil || known.Kind() != constant.String {
			return "", false
		}

		return constant.StringVal(known), true
	}

	return "", false
}

// dryBody is a workflow body that reaches one absent-collaborator error, and the step row that the body must record. A body that becomes a no-op records no row.
type dryBody struct{ body, row string }

// dryWalked maps the step of each absent-collaborator error to a body that reaches it. A dry run must walk each body to the end.
// A new absent-collaborator error has no row here, so the test below fails until the dry run serves it or dryUnserved says why it does not.
var dryWalked = map[string]dryBody{
	"merge the pull requests":                     {`merge(members = [struct(item = "1", head = "h", closes = [])], base = "main", repo = "o/r", name = "b")`, "merge:b"},
	"merge a batch of pull requests":              {`hand_off(prs = [struct(item = "1", head = "h", closes = [])], base = "main", repo = "o/r", ` + ownWork + `name = "b")`, "batch:b"},
	"prove a landing":                             {`landing_proof(base = "main", start = struct(commit = "c", tree = "t"), end = struct(commit = "c", tree = "t"), landed = [], name = "p")`, "landing_proof:p"},
	"write the forge for a round":                 {`round_sync(base = "round-i", trunk = "main", name = "rs")`, "round_sync:rs"},
	"stop the build host":                         {"host_up(name = \"up\")\nhost_teardown(name = \"stop\")", "host_teardown:stop"},
	"read the issues that a pull request closes":  {`pr_closing(pr = 41, name = "c")`, "pr_closing:c"},
	"read the tip of a base":                      {`base_tip(base = "main", members = [], name = "t")`, "base_tip:t"},
	"read the open items of the project":          {`item_list(name = "q")`, "item_list:q"},
	"read the open pull requests of the project":  {`pr_list(name = "q")`, "pr_list:q"},
	"read the merged pull requests":               {`pr_merged(base = "main", name = "q")`, "pr_merged:q"},
	"read the state of an issue":                  {`issue_state(number = 7, name = "i")`, "issue_state:i"},
	"read the state of a pull request":            {`pr_state(pr = 41, name = "s")`, "pr_state:s"},
	"read the comments and the parent of an item": {`item_read(name = "r")`, "item_read:r"},
}

// dryHead is the start of a workflow body that holds the head of the dry repository: the head of the dry gate.
const dryHead = "g = gate(name = \"g\")\nmembers = [struct(item = \"1\", head = g.head, closes = [])]\n"

// dryUnserved lists the steps that the dry run leaves out on purpose, with the reason.
var dryUnserved = map[string]string{
	"send a message to an item": "no other run exists in a dry run, so there is nobody to send to",
}

func TestDryRun_EveryAbsentCollaboratorErrorOfTheEngineIsWalkedOrNamedAsLeftOut(t *testing.T) {
	t.Parallel()

	steps := absentSteps(t)
	require.NotEmpty(t, steps, "control: the scan finds the absent-collaborator errors")

	for _, step := range steps {
		_, walked := dryWalked[step]
		_, unserved := dryUnserved[step]

		assert.NotEqual(t, walked, unserved, "the absent-collaborator error %q has no row in dryWalked or dryUnserved, or has both", step)
	}

	assert.Contains(t, steps, "merge a batch of pull requests", "control: the scan reads the error of the batch merge")
}

func TestDryRun_EveryWalkedAbsentCollaboratorErrorRunsToTheEndInADryRun(t *testing.T) {
	t.Parallel()

	for step, walk := range dryWalked {
		t.Run(step, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			err := DryRun(t.Context(), flowModules(), dryFile(t, "def main(item):\n    "+strings.ReplaceAll(walk.body, "\n", "\n    ")+"\n"), "12", map[string]string{}, &out)

			require.NoError(t, err, out.String())
			assert.NotContains(t, out.String(), "not run in a dry run")
			assert.Contains(t, out.String(), walk.row, "the body records its own step row")
		})
	}
}

// dryHeadRun runs a body over the dry head and returns the text of the run.
func dryHeadRun(t *testing.T, body string, options ...DryOption) string {
	t.Helper()

	var out bytes.Buffer

	file := dryFile(t, "def main(item):\n    "+strings.ReplaceAll(dryHead+body, "\n", "\n    ")+"\n")
	require.NoError(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out, options...), out.String())

	return out.String()
}

const dryMergeOver = "out = merge(members = members, base = \"main\", repo = \"o/r\", name = \"b\", gate = g)\n"

func TestDryRun_AGreenGateOverAMergeOfTheDryHeadLandsTheItem(t *testing.T) {
	t.Parallel()

	text := dryHeadRun(t, dryMergeOver+"if out.merged != [\"1\"]:\n    fail(\"the member is not merged: \" + str(out.merged))\nif len(out.rejected) != 0:\n    fail(\"a member is rejected\")\n")

	assert.Contains(t, text, "merge:b")
	assert.NotContains(t, text, "not run in a dry run")
}

func TestDryRun_ARedGateOverAMergeOfTheDryHeadLandsNoItemAndRejectsIt(t *testing.T) {
	t.Parallel()

	text := dryHeadRun(t, dryMergeOver+"if len(out.merged) != 0:\n    fail(\"a red gate merged a member\")\nif len(out.rejected) != 1:\n    fail(\"the member is not rejected: \" + str(out.rejected))\n",
		WithFixture(fixtureOf(t, `{"gate:g": [{"passed": false}]}`)))

	assert.Contains(t, text, "merge:b")
	assert.NotContains(t, text, "not run in a dry run")
}

func TestDryRun_AHandOffOfTheDryHeadEndsAtItsFirstReadWithTheItemMerged(t *testing.T) {
	t.Parallel()

	text := dryHeadRun(t, "out = hand_off(prs = members, base = \"main\", repo = \"o/r\", "+ownWork+"name = \"h\")\nif out.merged != [\"1\"]:\n    fail(\"the member is not merged: \" + str(out.merged))\n")

	assert.Contains(t, text, "batch:h")
}

func TestDryRun_AMergeOrAHandOffOverAHeadThatTheDryRepositoryLacksMergesNoMemberAndWalksOn(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    members = [struct(item = \"1\", head = \"h\", closes = [])]\n    g = gate(name = \"g\")\n" +
		"    out = merge(members = members, base = \"main\", repo = \"o/r\", name = \"b\", gate = g)\n" +
		"    if len(out.merged) != 0:\n        fail(\"a member that is not in the repository is merged\")\n"

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())
	assert.Contains(t, out.String(), "merge:b")
}

func TestDryFakes_AnswerWithoutTouchingAnything(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	lost, err := dryBeats{}.Beat(ctx, "p", "o")
	require.NoError(t, err)
	assert.Empty(t, lost)

	renewed, err := dryBeats{}.Renewed(ctx, "p", "o", "1")
	require.NoError(t, err)
	assert.True(t, renewed.IsZero())

	assert.Equal(t, dryOwner, dryLifecycle{}.Owner("key"))
	require.NoError(t, dryLifecycle{}.Release(ctx, "p", "1", "o"))
	require.NoError(t, dryWriter{}.SetStatus(ctx, "p", "1", ""))
	require.NoError(t, dryWriter{}.Comment(ctx, "p", "1", "k", "t"))

	comments, err := dryReader{}.Comments(ctx, "p", "1")
	require.NoError(t, err)
	assert.Empty(t, comments)

	parent, err := dryReader{}.Parent(ctx, "p", "1")
	require.NoError(t, err)
	assert.Empty(t, parent)

	id, created, err := dryWriter{}.Create(ctx, "p", "k", trackerstore.NewItem{})
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "dry-1", id)

	dir, err := dryTrees{dir: "/t"}.Ensure(ctx, "p", "1", "", "")
	require.NoError(t, err)
	assert.Equal(t, "/t", dir)

	out, err := dryCommands{}.Run(ctx, CommandRequest{})
	require.NoError(t, err)
	assert.Equal(t, CommandOutput{}, out)
}

func TestDryTrees_HeadsReadsTheBranchesOfTheBareRemoteOfTheDryRun(t *testing.T) {
	t.Parallel()

	dir, remote := filepath.Join(t.TempDir(), "tree"), filepath.Join(t.TempDir(), "remote")
	head, err := dryRepo(t.Context(), dir, remote)
	require.NoError(t, err)

	_, err = dryGit(t.Context(), dir, []string{"push", "-q", remoteName, "HEAD:refs/heads/item-1"})
	require.NoError(t, err)

	heads, err := dryTrees{dir: dir}.Heads(t.Context(), "p")

	require.NoError(t, err)
	assert.Contains(t, heads, head+"\trefs/heads/item-1")
}

func countStep(names []string, prefix string) int {
	n := 0

	for _, name := range names {
		if strings.HasPrefix(name, prefix+"#") && strings.HasSuffix(name, "/render") {
			n++
		}
	}

	return n
}

func TestDryRun_AFixtureThatRejectsTheFirstReviewSendsTheItemToAFixRoundAndTheSecondReviewApproves(t *testing.T) {
	t.Parallel()

	names := reviewStepNames(t, WithFixture(fixtureOf(t, `{"agent:review": [{"outputs": {"verdict": "changes"}}, {"outputs": {"verdict": "approve"}}], "agent:fix": {}}`)))

	assert.Equal(t, 2, countStep(names, "agent:review"), names)
	assert.Equal(t, 1, countStep(names, "agent:fix"), names)
}

// reviewStepNames dry-runs a small workflow that reviews, fixes on the verdict changes and reviews again, and returns its step names.
func reviewStepNames(t *testing.T, options ...DryOption) []string {
	t.Helper()

	const flow = "def main(item):\n    r = agent(name = \"review\", prompt = \"p.md\", model = \"sonnet\", outputs = [\"verdict\"])\n    if r.verdict == \"changes\":\n        agent(name = \"fix\", prompt = \"p.md\", model = \"sonnet\")\n        agent(name = \"review\", prompt = \"p.md\", model = \"sonnet\", outputs = [\"verdict\"])\n"

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFileWithPrompt(t, flow), "12", nil, &out, options...), out.String())

	var names []string

	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		names = append(names, strings.TrimSuffix(strings.Fields(line)[2], ":"))
	}

	return names
}

func TestDryRun_WithNoFixtureTheReviewApprovesAtOnceAndNoFixRoundRuns(t *testing.T) {
	t.Parallel()

	names := reviewStepNames(t)

	assert.Equal(t, 1, countStep(names, "agent:review"), names)
	assert.Zero(t, countStep(names, "agent:fix"), names)
}

func TestDryRun_TheDryItemCarriesEveryFieldThatAWorkflowCanRead(t *testing.T) {
	t.Parallel()

	fields, err := dryItems{item: "7"}.Fields(context.Background(), "p", "7")
	require.NoError(t, err)

	for _, name := range model.ItemFields() {
		assert.Contains(t, fields, name)
	}
}

func TestDryRun_AProjectWithNoReviewSkillInItsVarsReportsNoSkillAndTheExampleRefusesIt(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	vars := with(roundVars(map[string]any{
		"base": "integration", "owner": "owner", "lane_cap": json.Number("3"), "fix_rounds": json.Number("5"), "label": "beehest-round",
	}), map[string]any{"mutation_command": []any{"sh", "scripts/mutation-pr.sh"}})

	err := DryRun(t.Context(), flowModules(), dryRoundFile, "12", nil, &out, dryPipeline, WithVars(vars))

	require.ErrorContains(t, err, "vars.review_skill")
}

func TestDryRun_ASkillThatTheProjectNamesIsOneOfTheSkillsThatTheFakeAgentReports(t *testing.T) {
	t.Parallel()

	file := dryFile(t, "def main(item):\n    project = facts()\n    a = agent(model = \"m\", prompt = \"a.md\", name = \"a\")\n    if project.vars[\"review_skill\"] not in a.skills:\n        fail(\"REFUSE: the skill did not load\")\n")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "a.md"), []byte("hello\n"), 0o600))

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out, WithVars(map[string]any{"review_skill": "lint-pass"})), out.String())
	assert.NotContains(t, out.String(), "REFUSE")
}

func TestDryRun_AnImplementRunnerWithNoSkillLineIsRefusedAsARealRunRefusesIt(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	vars := with(roundVars(map[string]any{
		"base": "integration", "owner": "owner", "owner_email": "owner@example.com", "merge": false,
		"lane_cap": json.Number("3"), "fix_rounds": json.Number("5"), "label": "beehest-round",
		"steps": map[string]any{"implement": map[string]any{"runner": "oc", "family": "other"}},
	}), map[string]any{"mutation_command": []any{"sh", "scripts/mutation-pr.sh"}, "review_skill": exampleSkill})

	err := DryRun(t.Context(), flowModules(), dryRoundFile, "12", nil, &out, dryPipeline, WithVars(vars), WithRunnerSkillLoads(map[string]bool{"oc": false}))

	require.ErrorContains(t, err, "runner oc of step implement has no line that loads a skill before the first turn", out.String())
	assert.NotContains(t, out.String(), "agent:", "no agent step ran")
}

func TestDryRun_PRReviewWritesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    pr_review(head = \"0123456789abcdef0123456789abcdef01234567\", event = \"comment\", text = \"x\", key = \"k\", name = \"r\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "pr_review:r#1")
}

func TestDryFakes_TheQueueTheHostsTheMergerAndTheBatchHostAnswerFromFixedValues(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	items, err := dryQueue{}.ItemList(ctx, "p", "")
	require.NoError(t, err)
	assert.Empty(t, items)

	pulls, err := dryQueue{}.OpenPulls(ctx, "p", "main")
	require.NoError(t, err)
	assert.Empty(t, pulls)

	state, err := dryQueue{}.PullState(ctx, "p", 3)
	require.NoError(t, err)
	assert.Equal(t, "OPEN", state)

	issue, found, err := dryQueue{}.IssueState(ctx, "p", 3)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "OPEN", issue)

	closing, err := dryQueue{}.PullClosing(ctx, "p", 3)
	require.NoError(t, err)
	assert.Empty(t, closing)

	started, chosen, err := dryHosts{}.Up(ctx, "p", "c", nil)
	require.NoError(t, err)
	assert.True(t, started)
	assert.Equal(t, "c", chosen)

	absent, err := dryHosts{}.Absent(ctx, "p", "c")
	require.NoError(t, err)
	assert.False(t, absent, "a dry run has no host to start before a gate")

	sized, err := dryHosts{}.Sized("p", "c")
	require.NoError(t, err)
	assert.False(t, sized)

	deferred, chosen, err := dryHosts{}.Defer(ctx, "p", "c")
	require.NoError(t, err)
	assert.False(t, deferred)
	assert.Equal(t, "c", chosen)

	require.NoError(t, dryHosts{}.Teardown(ctx, "p", "c"))

	proof, err := dryHosts{}.LostProof(ctx, "p", "c", "j")
	require.NoError(t, err)
	assert.Empty(t, proof.Kind)
	assert.Equal(t, noHostReader, proof.Note)

	assert.Equal(t, []host.Candidate{{Name: "c", Ready: true}, {Name: "d", Ready: true}}, dryHosts{}.Candidates(ctx, "p", []string{"c", "d"}))

	require.NoError(t, dryHosts{}.StartCleanup(ctx, "p", "c"))
	require.NoError(t, dryHosts{}.CheckCredentials(ctx, "p"))

	merged, err := dryMerger{}.Merge(ctx, "p", "1", "h", MergeSettings{})
	require.NoError(t, err)
	assert.Equal(t, merge.Done, merged.Stop)
	assert.Equal(t, []string{dryMergeLine}, merged.Lines)

	handed, err := dryMerger{}.HandOver(ctx, "p", "1", "h", MergeSettings{})
	require.NoError(t, err)
	assert.Equal(t, merge.Done, handed.Stop)
	assert.Equal(t, []string{dryReadyLine}, handed.Lines)

	polled, err := dryMerger{}.Poll(ctx, "p", "1", "h", MergeSettings{}, true)
	require.NoError(t, err)
	assert.Equal(t, merge.Done, polled.Stop)
	assert.Equal(t, []string{dryMergeLine}, polled.Lines)

	awaited, err := dryMerger{}.Await(ctx, "p", "1", "h", MergeSettings{}, merge.StageStart)
	require.NoError(t, err)
	assert.Equal(t, merge.Done, awaited.Stop)
	assert.Equal(t, []string{dryMergeLine}, awaited.Lines)

	require.NoError(t, dryMerger{}.Disarm(ctx, "p", "1", "h", MergeSettings{}))

	dir := filepath.Join(t.TempDir(), "tree")
	head, err := dryRepo(ctx, dir, filepath.Join(t.TempDir(), "origin.git"))
	require.NoError(t, err)

	batch := dryBatch{tree: dir, head: head}

	proved, err := batch.Prove(ctx, "p", "main", landing.Tip{}, landing.Tip{}, nil)
	require.NoError(t, err)
	assert.Empty(t, proved)

	base, err := dryGit(ctx, dir, []string{"rev-parse", head + "~1"})
	require.NoError(t, err)

	tree, err := dryGit(ctx, dir, []string{"rev-parse", base + "^{tree}"})
	require.NoError(t, err)

	tip, err := batch.Tip(ctx, "p", "1", "main")
	require.NoError(t, err)
	assert.Equal(t, landing.Tip{Commit: base, Tree: tree}, tip, "the tip is the base commit with its own tree")
	assert.NotEqual(t, head, tip.Commit, "the tip is not the dry head")

	_, err = dryBatch{tree: t.TempDir(), head: head}.Tip(ctx, "p", "1", "main")
	require.Error(t, err, "a folder that is no repository has no tip")

	_, err = dryBatch{tree: dir, head: "no-such-commit"}.Tip(ctx, "p", "1", "main")
	require.Error(t, err, "a head that the repository lacks has no tip")

	now := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)

	intent, err := batch.Intent(ctx, "p", "1", "o/r", "main", "tree", now)
	require.NoError(t, err)
	assert.Equal(t, merge.Intent{PR: dryPull, Head: head, Base: "main", BaseTipTree: "tree", State: issueOpen, Time: now}, intent)

	standing, err := batch.Pull(ctx, "p", "1", "o/r", "")
	require.NoError(t, err)
	assert.Equal(t, review.Standing{Number: dryPull, Head: head, Merged: true}, standing)

	require.NoError(t, batch.Draft(ctx, "p", "1", "o/r"))

	skipped, err := batch.Post(ctx, "p", "1", "o/r", nil)
	require.NoError(t, err)
	assert.Equal(t, "a dry run posts no status", skipped)

	git, err := batch.Git(ctx, "p", "1")
	require.NoError(t, err)
	assert.NotNil(t, git.Exec)
}

func TestDryRun_TheScanReadsEveryFormOfAnAbsentCollaboratorErrorAndNamesTheOnesItCannotRead(t *testing.T) {
	t.Parallel()

	const source = `package flow

type absentError struct{ message, step string }

const named = "step three"

var (
	keyed      = &absentError{message: "m", step: "step one"}
	positional = &absentError{"m", "step two"}
	constant   = &absentError{message: "m", step: named}
	joined     = &absentError{"m", "step " + "four"}
	computed   = &absentError{"m", compute()}
	missing    = absentError{message: "m"}
)
`

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "probe.go", source, 0)
	require.NoError(t, err)

	steps, unreadable, checkErr := scanAbsentSteps(fset, []*ast.File{file})

	require.Error(t, checkErr, "control: the undefined call of the source is a checker error")

	assert.ElementsMatch(t, []string{"step one", "step two", "step three", "step four"}, steps)
	assert.Len(t, unreadable, 2, "a step that is computed or missing is named, not skipped")
}

func TestDryRun_ShowsTheAdmissionKeysOfTheHostBeforeTheSteps(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, bodyFlow("x = 1\n")), "12", map[string]string{}, &out, WithHostAdmission("target_load = 1.5")), out.String())
	require.True(t, strings.HasPrefix(out.String(), "host admission keys: target_load = 1.5\n"), out.String())

	out.Reset()

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, bodyFlow("x = 1\n")), "12", map[string]string{}, &out), out.String())
	require.NotContains(t, out.String(), "host admission keys", "a host with no key prints no line")
}

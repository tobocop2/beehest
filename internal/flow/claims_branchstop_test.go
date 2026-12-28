package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// clearBranchLine is the result of branch_stop when no branch on the remote stops the item.
const clearBranchLine = "True|UNCHANGED|0|OK: no branch on the remote stops the item."

// branchStopRun runs branch_stop with the arguments over a remote whose heads and whose lane the test sets.
func branchStopRun(t *testing.T, fake *readsFake, args string, trees func(*fakeTrees)) claimOutcome {
	t.Helper()

	h, w := readsHarness(t, fake)
	h.trees.heads = branchHeads

	if trees != nil {
		trees(h.trees)
	}

	engine := h.engine(t)
	text := "load(\"@beehest//claims.star\", \"branch_stop\")\n" + bodyFlow(`c = branch_stop(`+args+`)
item_comment(id = "1", key = "k", text = "|".join([str(c.ok), c.stop, str(c.code), c.reason]))
`)

	result, err := engine.RunFile(testItem, testProject, writeFlow(t, text), modeOff())
	require.NoError(t, err)
	require.Len(t, w.notes, 1)

	return claimOutcome{line: strings.TrimPrefix(w.notes[0], testProject+"|1|"+testRun+":k|"), steps: stepNames(t, engine), stop: result.Stopped}
}

func TestBranchStop_StopsWithTheTextOfClaimStopAndReadsNoPullRequest(t *testing.T) {
	t.Parallel()

	noForge := noPullFake()
	noForge.err = errFake

	got := branchStopRun(t, noForge, `name = "a"`, nil)

	assert.Equal(t, branchRun(t, noPullFake(), `name = "a", `+ownerLogins, nil).line, got.line)
	require.NotNil(t, got.stop)
	assert.Equal(t, "claim_stop:a", got.stop.Step)
	assert.Equal(t, 13, got.stop.RC)
	assert.Empty(t, noForge.asked, "a project with no forge has no pull request to read")
}

func TestBranchStop_WithPullsNamesOnlyAnOpenPullRequestOnTheBranch(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		state, head string
		draft       bool
		start       string
		names       bool
	}{
		"a_draft_on_the_branch":              {state: "OPEN", head: headsTip, draft: true, start: "False|DRAFT|8|STOP: the branch", names: true},
		"a_ready_request_on_the_branch":      {state: "OPEN", head: headsTip, start: "False|BRANCH|13|STOP: the branch", names: true},
		"a_request_that_only_names_the_item": {state: "OPEN", head: "fedcba", start: "False|BRANCH|13|STOP: the branch"},
		"a_closed_draft_on_the_branch":       {state: "CLOSED", head: headsTip, draft: true, start: "False|BRANCH|13|STOP: the branch"},
	} {
		got := branchStopRun(t, pullFake(func(f *model.PullFacts) { f.State, f.Head, f.Draft = tc.state, tc.head, tc.draft }), `name = "a", pulls = True`, nil)

		assert.True(t, strings.HasPrefix(got.line, tc.start), "%s: %s", name, got.line)
		assert.Equal(t, tc.names, strings.Contains(got.line, "#7 is open on it."), "%s: %s", name, got.line)
	}
}

func TestBranchStop_IsClearAndReadsNoPullRequestWhenNoOtherCommitIsOnTheBranch(t *testing.T) {
	t.Parallel()

	for name, trees := range map[string]func(*fakeTrees){
		"the_run_starts_with_the_commits": func(f *fakeTrees) { f.held = true },
		"no_branch_on_the_remote":         func(f *fakeTrees) { f.heads = "fedcba\trefs/heads/main\n" },
		"the_remote_cannot_be_read":       func(f *fakeTrees) { f.headsErr = errFake },
	} {
		fake := pullFake(nil)
		got := branchStopRun(t, fake, `name = "a", pulls = True`, trees)

		assert.Equal(t, clearBranchLine, got.line, name)
		assert.Nil(t, got.stop, name)
		assert.Empty(t, fake.asked, name)
	}
}

// pushingExample runs a shipped example that pushes the branch of its item, over a remote that holds that branch. The next run starts with its commits when held is set.
func pushingExample(t *testing.T, folder string, held bool, pulls *readsFake) (*agentRig, ItemResult, error) {
	t.Helper()

	rig := startGateRig(t, "approve", noOwnCommit)
	rig.h.gate.results = []GateResult{{Passed: true, Head: rig.head}}
	rig.h.facts = func(string) model.Project {
		return model.Project{Name: testProject, BaseBranch: "main", Vars: map[string]any{"model": "m", "runner": ""}}
	}
	rig.h.preflight = pulls
	rig.h.trees.heads, rig.h.trees.held = branchHeads, held
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if match := outputLine.FindStringSubmatch(request.Prompt); match != nil && verdictPath(request.Prompt) != "" {
			rig.put(match[1], `{"verdict":"approve"}`)
		}

		return costing(1)
	}

	copied := filepath.Join(t.TempDir(), "example")
	require.NoError(t, os.CopyFS(copied, os.DirFS(filepath.Join("..", "..", filepath.FromSlash(folder)))))

	result, err := rig.h.engine(t).RunFile(testItem, testProject, filepath.Join(copied, "workflow.star"), modeOff())

	return rig, result, err
}

func TestExamples_ANewRunStopsBeforeAnyAgentWhenTheBranchOfTheItemHoldsOtherCommits(t *testing.T) {
	t.Parallel()

	for _, folder := range []string{"examples/local", "examples/opencode-local", "examples/local-model-cli", "internal/cli/initfiles"} {
		t.Run(folder, func(t *testing.T) {
			t.Parallel()

			rig, result, err := pushingExample(t, folder, false, noPullFake())

			require.NoError(t, err)
			require.NotNil(t, result.Stopped, "the run stops")
			assert.Equal(t, "claim_stop:start", result.Stopped.Step)
			assert.Equal(t, 13, result.Stopped.RC)
			assert.Contains(t, result.Stopped.Output, "The last one is "+headsTip+".")
			assert.Empty(t, rig.h.agents.seen(), "no agent is paid")
		})
	}
}

func TestExamples_TheStopOfTheExampleWithAForgeNamesTheDraftOnTheBranch(t *testing.T) {
	t.Parallel()

	draft := pullFake(func(f *model.PullFacts) { f.Draft, f.Head = true, headsTip })
	rig, result, err := pushingExample(t, "examples/opencode-local", false, draft)

	require.NoError(t, err)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, 8, result.Stopped.RC)
	assert.Contains(t, result.Stopped.Output, "#7 is open on it.")
	assert.Empty(t, rig.h.agents.seen())
}

func TestExamples_ANewRunGoesOnWhenItStartsWithTheCommitsOfTheBranch(t *testing.T) {
	t.Parallel()

	for _, folder := range []string{"examples/local", "examples/opencode-local", "internal/cli/initfiles"} {
		t.Run(folder, func(t *testing.T) {
			t.Parallel()

			rig, result, err := pushingExample(t, folder, true, noPullFake())

			require.NoError(t, err)
			assert.Nil(t, result.Stopped)
			assert.NotEmpty(t, rig.h.agents.seen())
		})
	}

	// The fake agent writes no commit message, so the run of this example ends after the implement step.
	rig, result, err := pushingExample(t, "examples/local-model-cli", true, noPullFake())

	require.ErrorContains(t, err, "the agent wrote no output file")
	assert.Nil(t, result.Stopped)
	assert.NotEmpty(t, rig.h.agents.seen())
}

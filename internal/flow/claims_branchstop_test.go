package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

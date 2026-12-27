package flow

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// branchHeads is the output of git ls-remote for a remote that holds the branch of the test item, and keptName the name that a stop gives that branch.
const (
	branchHeads = "fedcba\trefs/heads/" + testItem + "-other\n0123456789abcdef0123456789abcdef01234567\trefs/heads/" + testItem + "\n"
	keptName    = testItem + "-kept-01234567"
)

// branchRun runs claim_stop with the arguments over a remote whose heads and whose lane the test sets.
func branchRun(t *testing.T, fake *readsFake, args string, trees func(*fakeTrees)) claimOutcome {
	t.Helper()

	h, w := readsHarness(t, fake)
	h.trees.heads = branchHeads

	if trees != nil {
		trees(h.trees)
	}

	engine := h.engine(t)
	text := "load(\"@beehest//claims.star\", \"claim_stop\")\n" + bodyFlow(`c = claim_stop(`+args+`)
item_comment(id = "1", key = "k", text = "|".join([str(c.ok), c.stop, str(c.code), c.reason]))
`)

	result, err := engine.RunFile(testItem, testProject, writeFlow(t, text), modeOff())
	require.NoError(t, err)
	require.Len(t, w.notes, 1)

	return claimOutcome{line: strings.TrimPrefix(w.notes[0], testProject+"|1|"+testRun+":k|"), steps: stepNames(t, engine), stop: result.Stopped}
}

// noPullFake is a fake with no pull request for the item.
func noPullFake() *readsFake {
	return &readsFake{facts: map[string]model.PullFacts{}, issues: map[string][]string{}}
}

func TestClaimStop_ABranchWithCommitsThatTheNextRunLacksStopsWithTheCommandsThatKeepThem(t *testing.T) {
	t.Parallel()

	got := branchRun(t, noPullFake(), `name = "a", `+ownerLogins, nil)

	require.NotNil(t, got.stop)
	assert.Equal(t, "claim_stop:a", got.stop.Step)
	assert.Equal(t, 13, got.stop.RC)
	assert.True(t, strings.HasPrefix(got.line, "False|BRANCH|13|STOP: the branch '"+testItem+"' on the remote holds commits"), got.line)
	assert.Contains(t, got.line, "fetch --no-recurse-submodules origin '"+testItem+"':'"+testItem+"' && beehest run '"+testItem+"'")
	assert.Contains(t, got.line, "push --atomic '--force-with-lease=refs/heads/"+testItem+":")
	assert.Contains(t, got.line, "' origin 'FETCH_HEAD:refs/heads/"+keptName+"' ':refs/heads/"+testItem+"' && beehest run")
}

func TestClaimStop_AnOpenPullRequestOnSuchABranchIsNeverOfferedForASetAside(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		draft bool
		want  string
	}{
		"a_draft":         {draft: true, want: "False|DRAFT|8|STOP: the branch"},
		"a_ready_request": {want: "False|BRANCH|13|STOP: the branch"},
	} {
		got := branchRun(t, pullFake(func(f *model.PullFacts) { f.Draft = tc.draft }), `name = "a", `+ownerLogins, nil)

		assert.True(t, strings.HasPrefix(got.line, tc.want), "%s: %s", name, got.line)
		assert.Contains(t, got.line, "#7 is open on it.", name)
		assert.NotContains(t, got.line, "--atomic", "%s: a set-aside would close the pull request", name)
	}
}

func TestClaimStop_ABranchThatTheNextRunStartsWithIsNoStopEvenUnderAnOwnDraft(t *testing.T) {
	t.Parallel()

	held := func(f *fakeTrees) { f.held = true }
	draft := func(f *model.PullFacts) { f.Draft = true }

	assert.Equal(t, noPullLine, branchRun(t, noPullFake(), `name = "a", `+ownerLogins, held).line)
	assert.Equal(t, clearLine, branchRun(t, pullFake(draft), `name = "a", `+ownerLogins, held).line)

	gone := func(f *fakeTrees) { f.heads = "fedcba\trefs/heads/main\n" }

	assert.Equal(t, noPullLine, branchRun(t, noPullFake(), `name = "a", `+ownerLogins, gone).line)
	assert.True(t, strings.HasPrefix(branchRun(t, pullFake(draft), `name = "a", `+ownerLogins, gone).line, "False|DRAFT|8|"), "a draft with no branch still stops")
}

func TestDryTrees_HoldsSayThatTheNextRunHasTheCommitsOfTheBranch(t *testing.T) {
	t.Parallel()

	place, err := dryTrees{dir: "dry"}.Holds(t.Context(), testProject, testItem, "", "abc")

	require.NoError(t, err)
	assert.Equal(t, model.BranchPlace{Lane: "dry", Held: true}, place, "a dry run pushes to a remote of its own, and its next run goes on from each branch there")
}

func TestClaimStop_ARemoteThatCannotBeReadIsNoStop(t *testing.T) {
	t.Parallel()

	for name, trees := range map[string]func(*fakeTrees){
		"the_branches": func(f *fakeTrees) { f.headsErr = errFake },
		"the_clone":    func(f *fakeTrees) { f.holdsErr = errFake },
	} {
		got := branchRun(t, noPullFake(), `name = "a", `+ownerLogins, trees)

		assert.Equal(t, noPullLine, got.line, name)
		assert.Nil(t, got.stop, name)
	}
}

func TestRemoteBranch_AnItemIDThatIsNoItemIsRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow(`remote_branch(id = "no item")`+"\n")), modeOff())

	require.ErrorContains(t, err, ErrBadItem.Error())

	_, err = walkBody(t, newHarness(t), "remote_branch(id = len([1]))\n")

	require.ErrorContains(t, err, "want string")
}

func TestRemoteBranch_ARunThatEndsDuringTheReadIsAnErrorAndNoUnreadBranch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.trees.heads, h.trees.headsErr = branchHeads, errFake
	s := &script{e: h.engine(t), in: ItemInput{Item: testItem, Project: testProject}}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := s.readRemoteBranch(ctx, testItem)

	require.ErrorIs(t, err, errFake)
	assert.ErrorContains(t, err, "read the branch of item "+testItem+" on the remote")
}

func TestClaimStop_ReadsTheRemoteOnlyAtTheStartOfAnItemOfTheOwner(t *testing.T) {
	t.Parallel()

	for name, args := range map[string]string{
		"no_own_logins": `name = "a"`,
		"own_draft_set": `name = "a", own_draft = 7, ` + ownerLogins,
	} {
		got := branchRun(t, pullFake(nil), args, nil)

		assert.Equal(t, clearLine, got.line, name)
		assert.NotContains(t, strings.Join(got.steps, " "), "remote_branch", name)
	}
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow/workflowtest"
)

const (
	gated  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	moved  = "ffffffffffffffffffffffffffffffffffffffff"
	number = 5
)

// shipForge is the forge fake of the merge scripts: one open pull request on the branch "item", and the writes it saw.
// A method it does not define panics, so a test shows every call the merge makes.
type shipForge struct {
	forge.Forge

	view     func(call int) model.PullRequest
	views    int
	typed    int
	children []model.PullRequest
	// committers are the committers the forge reports. Nil means one unnamed committer, as the pull request has one commit.
	committers []model.Committer
	// reviews are the reviews the forge reports. Nil means none.
	reviews []model.Review
	// reviewsErr fails the read of the reviews.
	reviewsErr error
	writes     []string
	// tipTree is the tree of the tip of the base after the merge.
	tipTree string
	// readied is true after a SetDraft call marked the pull request ready.
	readied bool
	// refsErr fails the read of the closing references.
	refsErr error
	// checks are the checks the forge reports. Nil means one check that passed.
	checks []model.Check
}

func (f *shipForge) SetDraft(_ context.Context, pr int, draft bool) error {
	f.writes = append(f.writes, fmt.Sprintf("SetDraft %d %t", pr, draft))
	f.readied = !draft

	return nil
}

// BranchPulls gives the open pull request on the branches item and 12.
func (*shipForge) BranchPulls(_ context.Context, branch string) ([]model.PullRequest, error) {
	if branch != "item" && branch != "12" {
		return nil, nil
	}

	return []model.PullRequest{pullIn(number, "OPEN", false)}, nil
}

func (f *shipForge) PRList(_ context.Context, _ int, args ...string) ([]model.PullRequest, error) {
	if slices.Contains(args, "--base") {
		return f.children, nil
	}

	return nil, nil
}

func (f *shipForge) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	f.views++

	return f.view(f.views), nil
}

// PullRead serves the facts of the view with the number of this typed read, so the first typed read agrees with the first view and a later one with a later view.
func (f *shipForge) PullRead(_ context.Context, pr int) (model.PullFacts, error) {
	f.typed++

	return pullFactsOf(pr, f.view(f.typed), nil)
}

func (*shipForge) PullCounts(context.Context, int) (commits, files int, err error) { return 1, 1, nil }

func (f *shipForge) Committers(context.Context, int) ([]model.Committer, error) {
	if f.committers == nil {
		return []model.Committer{{}}, nil
	}

	return f.committers, nil
}

func (f *shipForge) PRChecks(context.Context, int) ([]model.Check, error) {
	if f.checks != nil {
		return slices.Clone(f.checks), nil
	}

	return []model.Check{{Name: "ci", Bucket: model.CheckPass}}, nil
}

func (*shipForge) OpenChangeRequests(context.Context, int) ([]model.ChangeRequest, error) {
	return nil, nil
}

func (*shipForge) UnresolvedThreads(context.Context, int) ([]model.ReviewThread, error) {
	return nil, nil
}

func (*shipForge) ReviewThreads(context.Context, int) ([]model.Thread, error) {
	return nil, nil
}

func (*shipForge) StackID(context.Context, int) (string, error) { return "", nil }

func (f *shipForge) Reviews(context.Context, int) ([]model.Review, error) {
	return f.reviews, f.reviewsErr
}

func (*shipForge) Compare(context.Context, string, string) (model.Comparison, error) {
	return model.Comparison{Status: "ahead", AheadBy: 1}, nil
}

func (*shipForge) CanWriteCI(context.Context) (model.CIWrite, error) { return model.CIWriteNo, nil }

func (*shipForge) IssueState(context.Context, int) (string, error) {
	return "", errFake
}

func (f *shipForge) ClosingRefs(context.Context, int) (model.ClosingRefs, error) {
	if f.refsErr != nil {
		return model.ClosingRefs{}, f.refsErr
	}

	return model.ClosingRefs{BaseBranch: "main", DefaultBranch: "main"}, nil
}

func (*shipForge) BranchRef(context.Context, string) (string, bool, error) {
	return strings.Repeat("c", 40), true, nil
}

// CommitTree gives the tree of the tip of the base after the merge: tipTree. Any other commit has the tree "gated-tree".
func (f *shipForge) CommitTree(_ context.Context, commit string) (string, error) {
	if commit == strings.Repeat("c", 40) {
		return f.tipTree, nil
	}

	return "gated-tree", nil
}

// TreeBlobs lists one file for the gated tree and one more for any other tree.
func (*shipForge) TreeBlobs(_ context.Context, tree string) (map[string]string, error) {
	if tree == "gated-tree" {
		return map[string]string{"a.go": "1"}, nil
	}

	return map[string]string{"a.go": "2"}, nil
}

func (f *shipForge) SetBase(_ context.Context, pr int, base string) error {
	f.writes = append(f.writes, fmt.Sprintf("SetBase %d %s", pr, base))

	return nil
}

func (f *shipForge) MergePR(_ context.Context, pr int, sha string) error {
	f.writes = append(f.writes, fmt.Sprintf("MergePR %d %s", pr, sha))

	return nil
}

// MergeAndDeleteBranch records the call and moves each child onto the base of the pull request, as the forge does when it deletes the branch.
func (f *shipForge) MergeAndDeleteBranch(_ context.Context, pr int, sha string) error {
	f.writes = append(f.writes, fmt.Sprintf("MergeAndDeleteBranch %d %s", pr, sha))

	base := "integration"
	for i := range f.children {
		f.children[i].BaseRefName = &base
	}

	return nil
}

// pullOf decodes a pull request of the default shape with the keys of over replaced.
func pullOf(t *testing.T, over map[string]any) model.PullRequest {
	t.Helper()

	row := map[string]any{
		"number": number, "state": "OPEN", "isDraft": false, "baseRefName": "integration", "headRefName": "item",
		"headRefOid": gated, "mergeable": "MERGEABLE", "body": "text", "author": map[string]any{"login": "dev"},
		"files":   []any{map[string]any{"path": "a.go"}},
		"commits": []any{commit("dev@x", "dev", "fix", "")},
	}
	for key, value := range over {
		row[key] = value
	}

	text, err := json.Marshal(row)
	require.NoError(t, err)

	view, err := model.Decode[model.PullRequest]("test", string(text))
	require.NoError(t, err)

	return view
}

func commit(email, login, headline, body string) map[string]any {
	author := map[string]any{"email": email, "login": login}

	return map[string]any{"oid": strings.Repeat("b", 40), "messageHeadline": headline, "messageBody": body, "authors": []any{author}}
}

// shipping returns the pulls over a forge whose pull request has the keys of over replaced, with the settings of the example.
func shipping(t *testing.T, over map[string]any) (pulls, *shipForge, flow.MergeSettings) {
	t.Helper()

	f := &shipForge{}
	view := pullOf(t, over)
	f.view = func(int) model.PullRequest { return view }

	p := pulls{
		projects: map[string]config.Project{"p": {Project: model.Project{Repo: "o/r"}}},
		forge:    func(model.Project) (forge.Forge, error) { return f, nil },
		runners:  []string{"bee-1"},
	}

	return p, f, flow.MergeSettings{
		Repo: "o/r", Base: "integration", Hold: "hold", Logins: []string{"me"}, Emails: []string{"me@x"},
		ForbidText: exampleForbidText(t),
	}
}

// exampleForbidText reads the `forbid_text` patterns of the batch_merge call of the remediation example. The batch library passes them on unchanged.
func exampleForbidText(t *testing.T) []string {
	t.Helper()

	text, err := os.ReadFile("../../examples/remediation/workflow.star")
	require.NoError(t, err)

	patterns, err := workflowtest.Constant("workflow.star", text, "ATTRIBUTION")
	require.NoError(t, err)

	require.NotEmpty(t, patterns, "the example holds its attribution patterns in ATTRIBUTION")

	calls, err := workflowtest.CallsTo("workflow.star", text, "batch_merge")
	require.NoError(t, err)
	require.Len(t, calls, 2, "the example gates the hand-off round with one batch_merge call and lands the round with the other")
	require.Equal(t, workflowtest.Literals(calls[0].Args["forbid_text"]), workflowtest.Literals(calls[1].Args["forbid_text"]), "both calls forbid the same text")

	return append(patterns, workflowtest.Literals(calls[1].Args["forbid_text"])...)
}

// walkExampleMerge visits the merge calls that land the round of the example: the batch_merge call of the example,
// and the merge call of the batch library that lands each gated union under the guards of the merge.
func walkExampleMerge(t *testing.T, visit func(map[string]syntax.Expr)) {
	t.Helper()

	for _, site := range []struct{ path, function string }{
		{"../../examples/remediation/workflow.star", "batch_merge"},
		{"../../internal/workflow/lib/batch.star", "merge"},
	} {
		text, err := os.ReadFile(site.path)
		require.NoError(t, err)

		calls, err := workflowtest.CallsTo(filepath.Base(site.path), text, site.function)
		require.NoError(t, err)

		for _, call := range calls {
			visit(call.Args)
		}
	}
}

func TestMerge_AGatedTreeReachesTheMergeAndATipWithAnotherTreeStopsTheRunWithTheDifferingPaths(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	settings.GatedTree = "gated-tree"
	f.tipTree = "other-tree"

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, strings.Join(result.Lines, "\n"), "a.go")
	assert.Equal(t, []string{"MergePR 5 " + gated}, f.writes, "the merge happened, and the stop comes after it")
}

func TestMerge_AGatedTreeThatTheTipHoldsPasses(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	settings.GatedTree = "gated-tree"
	f.tipTree = "gated-tree"

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
}

func TestMerge_TheDraftTheRunOpenedIsMarkedReadyAndMergedOnlyAfterItsNewChecks(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	draft, ready := pullOf(t, map[string]any{"isDraft": true}), pullOf(t, nil)
	f.view = func(int) model.PullRequest {
		if f.readied {
			return ready
		}

		return draft
	}
	settings.OwnDraft = number
	settings.Intent = &merge.Intent{PR: number, Head: gated, Base: settings.Base, State: "OPEN", Time: time.Now(), Draft: true, Checks: []string{"https://x/run/1"}}
	f.checks = []model.Check{{Name: "ci", Bucket: model.CheckPass, Link: "https://x/run/1"}}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Readied, result.Reason, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{fmt.Sprintf("SetDraft %d false", number)}, f.writes)

	f.checks = []model.Check{{Name: "ci", Bucket: model.CheckPending}}
	result, err = p.Await(t.Context(), "p", "item", gated, settings, merge.StageStart)

	require.NoError(t, err)
	assert.Equal(t, merge.Readied, result.Reason, "a check still runs")

	f.checks = []model.Check{{Name: "ci", Bucket: model.CheckPass, Link: "https://x/run/2"}}
	result, err = p.Await(t.Context(), "p", "item", gated, settings, merge.StageStart)

	require.NoError(t, err)
	assert.Equal(t, merge.Readied, result.Reason, "CI still has time to start")

	result, err = p.Await(t.Context(), "p", "item", gated, settings, merge.StageRun)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))

	settings.Intent, settings.OwnDraft = nil, 0
	result, err = p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{fmt.Sprintf("SetDraft %d false", number), fmt.Sprintf("MergePR %d %s", number, gated)}, f.writes)
}

func TestAwait_ACheckThatTheProjectNamesMayStaySkipped(t *testing.T) {
	t.Parallel()

	const link = "https://x/run/1"

	for name, allowed := range map[string]any{"bot job": []any{"bot job"}, "another": []any{"docs"}, "none": nil} {
		p, f, settings := shipping(t, nil)
		f.checks = []model.Check{{Name: "ci", Workflow: "CI", Bucket: model.CheckPass, Link: link}, {Name: "bot job", Workflow: "CI", Bucket: model.CheckSkipping, Link: link}}
		settings.Intent = &merge.Intent{PR: number, Head: gated, Base: settings.Base, State: "OPEN", Time: time.Now(), Draft: true, Checks: []string{link, link}}
		p.projects["p"] = config.Project{Project: model.Project{Repo: "o/r", BaseBranch: "main", Vars: map[string]any{model.AllowNoChecksVar: allowed}}}

		result, err := p.Await(t.Context(), "p", "item", gated, settings, merge.StageRun)

		require.NoError(t, err, name)
		assert.Equal(t, name == "bot job", result.Stop == merge.Done, "%s: %s", name, strings.Join(result.Lines, "\n"))
	}
}

type noTreeForge struct{ forge.Forge }

func TestOpened_AForgeWithoutTreesOrLogsGivesAnErrorNotAPanic(t *testing.T) {
	t.Parallel()

	none := opened{noTreeForge{}}

	_, treeErr := none.CommitTree(t.Context(), "x")
	_, blobErr := none.TreeBlobs(t.Context(), "x")
	_, logErr := none.FailedLog(t.Context(), "x")

	for _, err := range []error{treeErr, blobErr, logErr} {
		require.ErrorIs(t, err, forge.ErrNoCapability)
	}
}

type historyForge struct{ forge.Forge }

func (historyForge) Compare(context.Context, string, string) (model.Comparison, error) {
	return model.Comparison{Status: "ahead", AheadBy: 1}, nil
}

func TestOpened_AncestryIsPassedThroughOrGivesAnError(t *testing.T) {
	t.Parallel()

	_, err := opened{noTreeForge{}}.Compare(t.Context(), "x", "main")
	require.ErrorIs(t, err, forge.ErrNoCapability)

	got, err := opened{historyForge{}}.Compare(t.Context(), "x", "main")
	require.NoError(t, err)
	assert.True(t, got.Contains())
}

type queueForge struct {
	forge.Forge
	called string
}

func (q *queueForge) AutoMergePR(_ context.Context, pr int, sha string) error {
	q.called = fmt.Sprintf("%d %s", pr, sha)

	return nil
}

func (q *queueForge) DisableAutoMergePR(_ context.Context, pr int) error {
	q.called = fmt.Sprintf("off %d", pr)

	return nil
}

func TestPulls_PollJudgesTheQueuedMergeWithTheRequestOfTheMerge(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)

	result, err := p.Poll(t.Context(), "p", "item", gated, settings, true)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, strings.Join(result.Lines, "\n"), "may still be armed", "the last read of an open pull request disarms, and this forge cannot")
	assert.Empty(t, f.writes)
}

func TestPulls_DisarmOfAForgeThatCannotQueueIsAnErrorThatSaysSo(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)

	err := p.Disarm(t.Context(), "p", "item", gated, settings)

	require.ErrorContains(t, err, "may still be armed")
	assert.Empty(t, f.writes)
}

// armedForge is a ship forge that can queue a merge and records the calls that turn it off.
type armedForge struct {
	*shipForge
	off []int
}

func (*armedForge) AutoMergePR(context.Context, int, string) error { return nil }

func (a *armedForge) DisableAutoMergePR(_ context.Context, pr int) error {
	a.off = append(a.off, pr)

	return nil
}

func TestPulls_DisarmTurnsOffTheQueuedMergeOfThePullRequestOfTheItem(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	armed := &armedForge{shipForge: f}
	p.forge = func(model.Project) (forge.Forge, error) { return armed, nil }

	require.NoError(t, p.Disarm(t.Context(), "p", "item", gated, settings))
	assert.Equal(t, []int{number}, armed.off)
}

func TestPulls_DisarmOfAProjectThatIsNotKnownIsAnError(t *testing.T) {
	t.Parallel()

	p, _, settings := shipping(t, nil)

	require.Error(t, p.Disarm(t.Context(), "unknown", "item", gated, settings))
}

func TestOpened_ADisableIsPassedThroughOrGivesAnError(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, opened{noTreeForge{}}.DisableAutoMergePR(t.Context(), 5), forge.ErrNoCapability)

	queue := &queueForge{}

	require.NoError(t, opened{queue}.DisableAutoMergePR(t.Context(), 5))
	assert.Equal(t, "off 5", queue.called)
}

type markForge struct{ forge.Forge }

func (markForge) ReadyMarks(_ context.Context, pr int) ([]string, error) {
	return []string{"reviewer", fmt.Sprintf("pr%d", pr)}, nil
}

func TestOpened_TheReadyMarksArePassedThroughOrGiveAnError(t *testing.T) {
	t.Parallel()

	marks, err := opened{noTreeForge{}}.ReadyMarks(t.Context(), 5)
	require.ErrorIs(t, err, forge.ErrNoCapability)
	assert.Nil(t, marks)

	marks, err = opened{markForge{}}.ReadyMarks(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, []string{"reviewer", "pr5"}, marks)
}

func TestOpened_AQueuedMergeIsPassedThroughOrGivesAnError(t *testing.T) {
	t.Parallel()

	err := opened{noTreeForge{}}.AutoMergePR(t.Context(), 5, "x")
	require.ErrorIs(t, err, forge.ErrNoCapability)

	queue := &queueForge{}

	require.NoError(t, opened{queue}.AutoMergePR(t.Context(), 5, "x"))
	assert.Equal(t, "5 x", queue.called)
}

type logForge struct{ forge.Forge }

func (logForge) FailedLog(context.Context, string) (string, error) { return "log text", nil }

func TestOpened_ALogOfTheForgeIsPassedThrough(t *testing.T) {
	t.Parallel()

	text, err := opened{logForge{}}.FailedLog(t.Context(), "link")

	require.NoError(t, err)
	assert.Equal(t, "log text", text)
}

func TestMerge_M13_OwnWorkWithoutAnApprovalIsRefusedWithNoWriteCall(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"commits": []any{commit("me@x", "linked", "fix", "")}})

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.OwnWork, result.Stop)
	assert.Empty(t, f.writes)
}

func TestMerge_M13_OwnWorkWithTheAnswerOfAPersonIsMergedAtThePin(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"commits": []any{commit("me@x", "linked", "fix", "")}})
	settings.Answered = []string{"ann"}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"MergePR 5 " + gated}, f.writes)
}

func TestMerge_M13_OwnWorkWithATrustedReviewOfTheHeadIsMergedAtThePin(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"commits": []any{commit("me@x", "linked", "fix", "")}})
	f.reviews = []model.Review{{User: model.Account{Login: "ann"}, State: model.ReviewApproved, CommitID: gated, AuthorAssociation: model.AssociationMember}}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"MergePR 5 " + gated}, f.writes)
}

func TestMerge_M13_OwnWorkWithAReviewOfAStrangerIsRefusedWithNoWriteCall(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"commits": []any{commit("me@x", "linked", "fix", "")}})
	f.reviews = []model.Review{{User: model.Account{Login: "eve"}, State: model.ReviewApproved, CommitID: gated, AuthorAssociation: model.AssociationContributor}}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.OwnWork, result.Stop)
	assert.Empty(t, f.writes)
}

func TestMerge_ARunnerOfTheConfigIsAnOwnIdentity(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"author": map[string]any{"login": "bee-1"}})

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.OwnWork, result.Stop)
	assert.Empty(t, f.writes)
}

func TestMerge_M31_AHeldPullRequestIsNotMerged(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"labels": []any{map[string]any{"name": "hold"}}})

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, strings.Join(result.Lines, "\n"), "has the label hold")
	assert.Empty(t, f.writes)
}

func TestMerge_M08_ABodyWithAnAttributionLineIsRefusedWithItsLineNumber(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"body": "a\nb\nGenerated with [Claude Code]"})

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "  line 3 matches pattern 4 of forbid_text", result.Lines[len(result.Lines)-1])
	assert.Empty(t, f.writes)
}

func TestMerge_M19_C18_AHeadThatMovesBeforeTheMergeCallIsRefusedAndNothingIsMerged(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	f.view = func(call int) model.PullRequest {
		if call > 1 {
			return pullOf(t, map[string]any{"headRefOid": moved})
		}

		return pullOf(t, nil)
	}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Empty(t, f.writes)
}

func TestMerge_C19_AChildOfThePullRequestMovesOntoTheBaseWithTheMergeThatDeletesTheBranch(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	f.children = []model.PullRequest{pullOf(t, map[string]any{"number": 7, "baseRefName": "item", "isCrossRepository": false})}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)
	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + gated}, f.writes, "the engine writes no SetBase")
	assert.Equal(t, "integration", model.Deref(f.children[0].BaseRefName))
}

func TestMerge_ARepoThatIsNotTheRepositoryOfTheProjectIsRefusedAndNothingIsRead(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	settings.Repo = "someone/else"

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, []string{"REFUSE: the step names the repository someone/else, and the project p uses o/r. Set `repo` to o/r."}, result.Lines)
	assert.Equal(t, result.Lines, result.Refusal, "the whole refusal is the cause")
	assert.Zero(t, f.views)
	assert.Empty(t, f.writes)
}

// shippingDraft is shipping with a draft that reads as ready after the ready mark.
func shippingDraft(t *testing.T) (pulls, *shipForge, flow.MergeSettings) {
	t.Helper()

	p, f, settings := shipping(t, map[string]any{"isDraft": true})
	draft, ready := f.view(1), pullOf(t, nil)
	f.view = func(int) model.PullRequest {
		if f.readied {
			return ready
		}

		return draft
	}

	return p, f, settings
}

func TestHandOver_ACanceledLaneRunIsMarkedReadyOnlyWithCIOnce(t *testing.T) {
	t.Parallel()

	for _, once := range []bool{true, false} {
		p, f, settings := shippingDraft(t)
		f.checks = []model.Check{{Name: "lint", Workflow: "ci", Bucket: "cancel"}}
		p.projects["p"] = config.Project{Project: model.Project{Repo: "o/r", BaseBranch: "main", Vars: map[string]any{model.CIOnceVar: once}}}

		result, err := p.HandOver(t.Context(), "p", "item", gated, settings)

		require.NoError(t, err)

		if once {
			assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
			assert.Equal(t, []string{"SetDraft 5 false"}, f.writes)
			assert.Empty(t, result.Notes, "a lane whose Actions runs are canceled by design is no warning")

			continue
		}

		assert.Equal(t, merge.Refused, result.Stop, "control: without the setting a canceled run is a failed check")
		assert.Empty(t, f.writes)
	}
}

func TestHandOver_ADraftThatPassesTheGuardsIsMarkedReadyAndNotMerged(t *testing.T) {
	t.Parallel()

	p, f, settings := shippingDraft(t)

	result, err := p.HandOver(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"SetDraft 5 false"}, f.writes)
}

func TestHandOver_AHeldDraftAndARepoOfAnotherProjectAreRefusedWithNoWrite(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"isDraft": true, "labels": []any{map[string]any{"name": "hold"}}})

	result, err := p.HandOver(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, strings.Join(result.Refusal, "\n"), "has the label hold")

	settings.Repo = "someone/else"
	result, err = p.HandOver(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Contains(t, strings.Join(result.Refusal, "\n"), "the step names the repository someone/else")
	assert.Empty(t, f.writes)
}

func TestMerge_TheRepoOfTheProjectMatchesWithoutRegardToCase(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	settings.Repo = "O/R"

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"MergePR 5 " + gated}, f.writes)
}

func TestMerge_APatternThatIsNotValidIsAnErrorAndNothingIsRead(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	settings.ForbidText = []string{"(unclosed"}

	_, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.ErrorContains(t, err, "(unclosed")
	assert.Zero(t, f.views)
}

func TestMerge_AnItemWithNoPullRequestAndAProjectWithNoForgeAreErrors(t *testing.T) {
	t.Parallel()

	p, _, settings := shipping(t, nil)
	p.forge = func(model.Project) (forge.Forge, error) { return &shipForge{}, nil }

	_, err := p.Merge(t.Context(), "p", "other", gated, settings)
	require.Error(t, err)

	p = pulls{projects: map[string]config.Project{"p": {Project: model.Project{Name: "p"}}}, forge: newAdapters(nil, nil, nil).forge}

	_, err = p.Merge(t.Context(), "p", "item", gated, settings)
	require.ErrorIs(t, err, forge.ErrNoForge)
}

func TestNewLife_TheRunnersOfTheConfigAreTheOwnRunnersOfTheMerger(t *testing.T) {
	t.Parallel()

	life := newLife(config.Config{Runners: []model.Runner{{Name: "bee-1"}, {Name: "bee-2"}}}, newAdapters(nil, nil, nil), worktrees{})

	assert.Equal(t, []string{"bee-1", "bee-2"}, life.runners)
}

func TestMerge_TheValuesRowTheExampleHoldsEverySettingAndNoIdentity(t *testing.T) {
	t.Parallel()

	var landings, unions int

	walkExampleMerge(t, func(ship map[string]syntax.Expr) {
		if ship["members"] != nil {
			// The one merge call of the batch library lands a green union, or posts the failure of a red member, with the base, the repository and the
			// guards that batch_merge was given, each read from the state of the call under its own name, and it takes no integration pull request.
			unions++

			for _, name := range []string{"base", "repo", "hold", "own", "forbid_text"} {
				assert.Equal(t, []string{name}, workflowtest.Literals(ship[name]), "%s of the union merge is the %s that batch_merge was given", name, name)
			}

			assert.NotNil(t, ship["gate"], "gate is set on the call that lands one union")
			assert.Nil(t, ship["integration"], "the call that lands one union takes no integration")

			return
		}

		// The base, the repository, the logins and the address come from the project file, so the example names none of them.
		assert.NotNil(t, ship["base"], "base is set in the example")
		assert.NotNil(t, ship["repo"], "repo is set in the example")
		assert.Empty(t, workflowtest.Literals(ship["base"]), "base is the round base, read from vars.round.base")
		assert.Empty(t, workflowtest.Literals(ship["repo"]), "repo is the repository of the project")

		landings++

		for _, name := range []string{"hold", "own", "forbid_text", "integration"} {
			assert.NotNil(t, ship[name], "%s is set on the landing call", name)
		}

		assert.Equal(t, []string{"hold"}, workflowtest.Literals(ship["hold"]))

		for _, text := range workflowtest.Literals(ship["own"]) {
			assert.NotContains(t, text, "@", "the file holds no address")
		}
	})
	assert.Equal(t, 2, landings, "the example has two batch_merge calls: the gate of a hand-off round and the landing of the round")
	assert.Equal(t, 1, unions, "the batch library has one merge call of one gated union")
}

func TestMerge_AProjectWithNoCIMergesOnlyWhenItsVarsAllowIt(t *testing.T) {
	t.Parallel()

	for _, allowed := range []bool{true, false} {
		p, f, settings := shipping(t, nil)
		f.checks = []model.Check{{Name: model.ContextGate, Bucket: model.CheckPass}}
		p.projects["p"] = config.Project{Project: model.Project{Repo: "o/r", BaseBranch: "main", Vars: map[string]any{model.AllowNoChecksVar: allowed}}}

		result, err := p.Merge(t.Context(), "p", "item", gated, settings)

		require.NoError(t, err)
		assert.Equal(t, allowed, result.Stop == merge.Done, strings.Join(result.Lines, "\n"))
		assert.Equal(t, allowed, len(f.writes) > 0)
	}
}

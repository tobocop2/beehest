package gitlab_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const discussionsPath = "/merge_requests/7/discussions"

func joined(call []string) string { return strings.Join(call, " ") }

func TestRequests_AReadAWriteAndAListHaveTheExactArgumentsOfGlabApi(t *testing.T) {
	t.Parallel()

	read := &fakeGlab{}
	read.on(`{"default_branch":"main"}`, projectOnly)

	_, err := newForge(t, read).DefaultBranch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"api", projectRead, "--hostname", "gitlab.com"}, read.Calls[0])

	write := &fakeGlab{}
	write.on(`{}`, discussionsPath)

	require.NoError(t, newForge(t, write).PostComment(t.Context(), 7, "hello"))
	assert.Equal(t, []string{"api", projectRead + discussionsPath, "--hostname", "gitlab.com", "--method", "POST", "--raw-field", "body=hello"}, write.Calls[0])

	list := &fakeGlab{}
	list.on(`[]`, discussionsPath)

	_, err = newForge(t, list).Comments(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []string{"api", projectRead + discussionsPath + "?per_page=100", "--hostname", "gitlab.com", "--paginate"}, list.Calls[0])
}

func TestRequests_AListThatHasAQueryAlreadyAddsThePageSizeWithAnAmpersand(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[]`, "/merge_requests?")

	_, err := newForge(t, run).Search(t.Context(), model.SearchRequest{Kind: model.SearchPulls, Involves: "alice"})
	require.NoError(t, err)
	assert.Contains(t, joined(run.Calls[0]), "&per_page=100 --hostname")
	assert.Equal(t, 1, strings.Count(joined(run.Calls[0]), "?"))
}

func TestRequests_AFailureThatPrintsNoStatusIsNeverAMissingBranch(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"default_branch":"main"}`, projectOnly)
	run.fail("", "/repository/branches/gone")

	_, found, err := newForge(t, run).BranchRef(t.Context(), "gone")
	require.ErrorContains(t, err, "cannot read the branch gone")
	assert.False(t, found)
}

func TestMergePR_RefusesAPinThatIsNotExactlyFortyHexDigits(t *testing.T) {
	t.Parallel()

	for _, sha := range []string{commitA[:39], commitA + "0", strings.ToUpper(commitA)} {
		run := &fakeGlab{}

		require.ErrorContains(t, newForge(t, run).MergePR(t.Context(), 7, sha), "without the full commit id")
		assert.Empty(t, run.Calls, sha)
	}
}

func TestReviewComments_CarryThePathAndBothLinesOfAnInlineNote(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[{"notes":[{"id":1,"body":"rename","author":{"username":"bob"},"position":{"new_path":"a.go","new_line":5,"old_line":3}}]}]`, discussionsPath)

	got, err := newForge(t, run).ReviewComments(t.Context(), 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "a.go", got[0].Path)
	require.NotNil(t, got[0].Line)
	require.NotNil(t, got[0].OriginalLine)
	assert.Equal(t, 5, *got[0].Line)
	assert.Equal(t, 3, *got[0].OriginalLine)
}

func TestUnresolvedThreads_KeepTheOpenThreadWithItsPathLineAndLink(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[{"notes":[{"id":1,"resolvable":true,"resolved":true,"author":{"username":"alice"}}]},`+
		`{"notes":[{"id":2,"resolvable":true,"resolved":false,"author":{"username":"bob"},"position":{"new_path":"a.go","new_line":4}}]}]`, discussionsPath)

	got, err := newForge(t, run).UnresolvedThreads(t.Context(), 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].First)
	assert.Equal(t, "bob", got[0].First.Author.Login)
	assert.Equal(t, "https://gitlab.com/group/sub/project/-/merge_requests/7#note_2", got[0].First.URL)
	require.NotNil(t, got[0].Path)
	assert.Equal(t, "a.go", *got[0].Path)
	require.NotNil(t, got[0].Line)
	assert.Equal(t, 4, *got[0].Line)
}

func TestLists_AskForTheBranchAndTheWordsOfTheCaller(t *testing.T) {
	t.Parallel()

	byBranch := &fakeGlab{}
	byBranch.on(`[]`, listPath)

	_, err := newForge(t, byBranch).BranchPulls(t.Context(), "feat")
	require.NoError(t, err)
	assert.Contains(t, joined(byBranch.Calls[0]), "source_branch=feat")
	assert.NotContains(t, joined(byBranch.Calls[0]), "target_branch")

	bySearch := &fakeGlab{}
	bySearch.on(`[]`, listPath)

	_, err = newForge(t, bySearch).SearchPulls(t.Context(), "adapters")
	require.NoError(t, err)
	assert.Contains(t, joined(bySearch.Calls[0]), "search=adapters")
	assert.Contains(t, joined(bySearch.Calls[0]), "in=title%2Cdescription")
}

func TestOwnPulls_ADraftMergeRequestIsADraft(t *testing.T) {
	t.Parallel()

	run := ownRun()
	run.on(rows(strings.Replace(row(7, "feat", "main", 4, ""), `"draft":false`, `"draft":true`, 1)), listPath)

	got, err := newForge(t, run).OwnPulls(t.Context(), "alice")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, got[0].Draft)
}

func TestPRView_KeepsTheTimesTheBodyAndThePathOfEachRead(t *testing.T) {
	t.Parallel()

	run := sevenRun()
	run.on(`{"approved_by":[{"user":{"username":"carol"},"approved_at":"2026-02-02T00:00:00Z"}]}`, mrPath+"/approvals")
	run.on(`[{"notes":[{"id":1,"body":"talk","author":{"username":"bob"},"created_at":"2026-02-01T00:00:00Z"}]}]`, discussionsPath)
	run.on(`[{"id":"c1","title":"one","message":"one\n\nthe body","committed_date":"2026-02-01T00:00:00Z","author_email":"a@x.org"}]`, mrPath+"/commits")
	run.on(`[{"new_path":"a.go"}]`, mrPath+"/diffs")

	got, err := newForge(t, run).PRView(t.Context(), 7, "reviews", "comments", "commits", "files", "updatedAt")
	require.NoError(t, err)
	require.Len(t, got.Reviews, 1)
	require.NotNil(t, got.Reviews[0].SubmittedAt)
	assert.Equal(t, "2026-02-02T00:00:00Z", *got.Reviews[0].SubmittedAt)
	require.Len(t, got.Comments, 1)
	require.NotNil(t, got.Comments[0].CreatedAt)
	assert.Equal(t, "2026-02-01T00:00:00Z", *got.Comments[0].CreatedAt)
	require.Len(t, got.Commits, 1)
	assert.Equal(t, "one", got.Commits[0].MessageHeadline)
	assert.Equal(t, "the body", got.Commits[0].MessageBody)
	require.Len(t, got.Files, 1)
	assert.Equal(t, "a.go", got.Files[0].Path)
}

func TestPRView_ReadsAFieldOnceHoweverOftenTheCallerNamesIt(t *testing.T) {
	t.Parallel()

	run := sevenRun()
	run.on(`{"approved_by":[]}`, mrPath+"/approvals")

	_, err := newForge(t, run).PRView(t.Context(), 7, "reviews", "reviews")
	require.NoError(t, err)

	reads := 0

	for _, call := range run.Calls {
		if strings.Contains(joined(call), "/approvals") {
			reads++
		}
	}

	assert.Equal(t, 1, reads)
}

func TestPullRead_CarriesTheLabelsOfTheMergeRequest(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"iid":7,"state":"opened","source_branch":"feat","target_branch":"main","sha":"`+commitA+`","author":{"username":"alice"},"labels":["bug"],"draft":false,"assignees":[],"reviewers":[]}`, mrSeven)

	got, err := newForge(t, run).PullRead(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []string{"bug"}, got.Labels)
}

func TestAlerts_AskGitLabWithAPostOfAQueryForTheFirstHundredFindings(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(pipelineAnswer(commitA, `[]`, "false"), "graphql")

	_, err := newForge(t, run).OpenAlerts(t.Context(), 7, commitA)
	require.NoError(t, err)
	assert.Contains(t, joined(run.Calls[0]), "--method POST")
	assert.Contains(t, joined(run.Calls[0]), "query=")
	assert.Contains(t, joined(run.Calls[0]), "securityReportFindings(first: 100)")
}

func TestAlerts_AnAnswerWithOneErrorIsRefused(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"errors":[{"message":"bad"}]}`, "graphql")

	_, err := newForge(t, run).OpenAlerts(t.Context(), 7, commitA)

	var refused *forge.Error

	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Error(), "bad")
}

package model_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestNotAuthorError_TheTextIsTheReason(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "its author is \"dev\", not the owner", (&model.NotAuthorError{Reason: "its author is \"dev\", not the owner"}).Error())
}

func TestReviewThread_WhereNamesPathLineAuthorAndLink(t *testing.T) {
	t.Parallel()

	path, line := "a.go", 4

	tests := []struct {
		name   string
		thread model.ReviewThread
		want   string
	}{
		{"all_parts", model.ReviewThread{Path: &path, Line: &line, First: &model.ThreadComment{Author: model.Account{Login: "gz"}, URL: "https://x/c/1"}}, "a.go:4 gz https://x/c/1"},
		{"no_parts", model.ReviewThread{}, "null:null null null"},
		{"no_link", model.ReviewThread{First: &model.ThreadComment{Author: model.Account{Login: "gz"}}}, "null:null gz null"},
		{"no_author", model.ReviewThread{First: &model.ThreadComment{URL: "https://x/c/1"}}, "null:null null https://x/c/1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.thread.Where())
		})
	}
}

func TestReviewThread_LocatorNamesLineAndLinkAndNotPathOrAuthor(t *testing.T) {
	t.Parallel()

	path, line := "a.go", 4

	tests := []struct {
		name   string
		thread model.ReviewThread
		want   string
	}{
		{"all_parts", model.ReviewThread{Path: &path, Line: &line, First: &model.ThreadComment{Author: model.Account{Login: "gz"}, URL: "https://x/c/1"}}, "line 4 https://x/c/1"},
		{"no_parts", model.ReviewThread{}, "line null null"},
		{"no_link", model.ReviewThread{Line: &line, First: &model.ThreadComment{Author: model.Account{Login: "gz"}}}, "line 4 null"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.thread.Locator())
		})
	}
}

func TestChangeRequest_ShowsNineCharactersOfTheCommit(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "u@abc", model.ChangeRequest{Login: "u", Commit: "abc"}.String())
	assert.Equal(t, "u@012345678", model.ChangeRequest{Login: "u", Commit: "0123456789ab"}.String())
	assert.Equal(t, "u@012345678", model.ChangeRequest{Login: "u", Commit: "012345678"}.String())
	assert.Equal(t, "a@1,b@2", model.JoinChangeRequests([]model.ChangeRequest{{Login: "a", Commit: "1"}, {Login: "b", Commit: "2"}}))
	assert.Empty(t, model.JoinChangeRequests(nil))
}

func TestOrNull(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "null", model.OrNull(""))
	assert.Equal(t, "x", model.OrNull("x"))
}

func TestPullRequest_FactsReadsStateHeadBaseAuthorAndAssigneesAndLeavesAnAbsentFieldEmpty(t *testing.T) {
	t.Parallel()

	state, head, base := "OPEN", "abc", "main"
	view := model.PullRequest{Number: 4, State: &state, HeadRefOid: &head, BaseRefName: &base, Author: model.Account{Login: "dev"}, Assignees: []model.Account{{Login: "a"}, {Login: "b"}}}

	assert.Equal(t, model.PullFacts{Number: 4, State: "OPEN", Head: "abc", Base: "main", Author: "dev", Assignees: []string{"a", "b"}}, view.Facts())
	assert.Equal(t, model.PullFacts{}, model.PullRequest{}.Facts())
}

func TestPullFacts_CheckNamesEveryMissingFieldAndKeepsTheFactsItHas(t *testing.T) {
	t.Parallel()

	require.NoError(t, model.PullFacts{State: "OPEN", Head: "abc", Base: "main"}.Check())

	err := model.PullFacts{Number: 4, Head: "abc"}.Check()

	var hole *model.IncompletePull

	require.ErrorAs(t, err, &hole)
	assert.Equal(t, []string{"state", "base"}, hole.Missing)
	assert.Equal(t, model.PullFacts{Number: 4, Head: "abc"}, hole.Facts)
	assert.Equal(t, "cannot read pull request 4: the read has no state, base", err.Error())
}

func TestIsRepoPart(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]bool{"": false, ".": false, "..": false, "...": true, ".a": true, "a-b_c.1": true, "A9": true, "a b": false, "a/b": false, "é": false, "a;": false} {
		assert.Equal(t, want, model.IsRepoPart(text), text)
	}
}

func TestPullRequestOpen_ReadsTheFieldsOfTheList(t *testing.T) {
	t.Parallel()

	var full model.PullRequest
	require.NoError(t, json.Unmarshal([]byte(`{"number":7,"title":"t","isDraft":true,"baseRefName":"main","headRefName":"21","reviewDecision":"APPROVED","author":{"login":"ann"},"labels":[{"name":"hold"},{"name":"bug"}],"isCrossRepository":true}`), &full))

	other := true

	assert.Equal(t, model.OpenPull{Number: 7, Branch: "21", Base: "main", Author: "ann", Draft: true, Title: "t", Labels: []string{"hold", "bug"}, ReviewDecision: "APPROVED", CrossRepository: &other}, full.Open())
	assert.Equal(t, model.OpenPull{}, model.PullRequest{}.Open(), "a list that lacks the fields gives empty values")
}

func TestHeadsHere_KeepsThePullRequestsOfThisRepositoryAndRefusesAnAnswerThatLeavesItOut(t *testing.T) {
	t.Parallel()

	here, other := false, true
	rows := []model.PullRequest{{Number: 9, CrossRepository: &here}, {Number: 8, CrossRepository: &other}, {Number: 7, CrossRepository: &here}}

	got, err := model.HeadsHere(rows)

	require.NoError(t, err)
	assert.Equal(t, []model.PullRequest{rows[0], rows[2]}, got)

	_, err = model.HeadsHere(append(rows, model.PullRequest{Number: 6}))

	require.ErrorIs(t, err, model.ErrHeadUnknown)
	require.ErrorContains(t, err, "pull request 6")

	none, err := model.HeadsHere(nil)

	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestOpenPullCheck_NamesEachMissingField(t *testing.T) {
	t.Parallel()

	require.NoError(t, model.OpenPull{Number: 1, Branch: "21", Base: "main", CrossRepository: new(bool)}.Check())

	err := model.OpenPull{Number: 0, CrossRepository: new(bool)}.Check()

	var incomplete *model.IncompletePull

	require.ErrorAs(t, err, &incomplete)
	assert.Equal(t, []string{"number", "branch", "base"}, incomplete.Missing)

	err = model.OpenPull{Number: 4, Base: "main"}.Check()

	require.ErrorIs(t, err, model.ErrHeadUnknown)
	assert.NotErrorAs(t, err, &incomplete, "a caller that goes on with incomplete rows stops for this one")
}

func TestProtection_Missing(t *testing.T) {
	t.Parallel()

	both := []string{model.ContextGate, model.ContextReview}
	reviewed := model.Protection{PullRequest: true, RequiredStatuses: both, Approvals: 1, DismissStale: true}

	tests := []struct {
		name       string
		protection model.Protection
		reviewed   bool
		want       []string
	}{
		{"nothing_lacks", reviewed, true, nil},
		{"empty_protection", model.Protection{}, false, []string{"a pull request", model.ContextGate, model.ContextReview}},
		{"no_pull_request", model.Protection{RequiredStatuses: both}, false, []string{"a pull request"}},
		{"no_gate", model.Protection{PullRequest: true, RequiredStatuses: []string{model.ContextReview}}, false, []string{model.ContextGate}},
		{"no_review", model.Protection{PullRequest: true, RequiredStatuses: []string{model.ContextGate, "ci"}}, false, []string{model.ContextReview}},
		{"approvals_ignored_without_a_reviewer", model.Protection{PullRequest: true, RequiredStatuses: both}, false, nil},
		{"no_approvals_with_a_reviewer", model.Protection{PullRequest: true, RequiredStatuses: both, DismissStale: true}, true, []string{"at least one approval"}},
		{"no_stale_rule_with_a_reviewer", model.Protection{PullRequest: true, RequiredStatuses: both, Approvals: 1}, true, []string{"the dismissal of stale approvals"}},
		{"thread_rule_is_never_named", model.Protection{PullRequest: true, RequiredStatuses: both, Approvals: 1, DismissStale: true, ThreadResolution: false}, true, nil},
		{"all_lacking_with_a_reviewer", model.Protection{}, true, []string{"a pull request", model.ContextGate, model.ContextReview, "at least one approval", "the dismissal of stale approvals"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, tt.protection.Missing(tt.reviewed))
		})
	}
}

func TestRequiredContexts_NamesTheGateThenTheReviewAndHandsOutACopy(t *testing.T) {
	t.Parallel()

	got := model.RequiredContexts()
	assert.Equal(t, []string{model.ContextGate, model.ContextReview}, got)

	got[0] = "changed"
	assert.Equal(t, model.ContextGate, model.RequiredContexts()[0], "a caller that edits the list does not change the next read")
}

func TestReviewEvents_ListsTheThreeEventsOfAReviewInOrder(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []model.ReviewEvent{"approve", "request_changes", "comment"}, model.ReviewEvents())
}

func TestThread_ReviewKeepsTheLocatorAndTheFirstCommentWithNoText(t *testing.T) {
	t.Parallel()

	row := model.Thread{
		ID: "t1", Path: "a.go", Line: 12,
		Comments: []model.ThreadNote{{Author: "alice", URL: "u1", Text: "SECRET"}, {Author: "bob", URL: "u2"}},
	}.Review()

	require.NotNil(t, row.Path)
	assert.Equal(t, "a.go", *row.Path)
	require.NotNil(t, row.Line)
	assert.Equal(t, 12, *row.Line)
	assert.Equal(t, &model.ThreadComment{Author: model.Account{Login: "alice"}, URL: "u1"}, row.First, "the first comment decides, and no comment text goes into the row")
}

func TestThread_ReviewKeepsNullForWhatTheForgeDoesNotName(t *testing.T) {
	t.Parallel()

	row := model.Thread{ID: "t1"}.Review()

	assert.Nil(t, row.Path)
	assert.Nil(t, row.Line)
	assert.Nil(t, row.First)
}

func TestLogin_ABotSuffixMarksABotAndTheKeyIgnoresCaseAndTheSuffix(t *testing.T) {
	t.Parallel()

	assert.True(t, model.IsBotLogin("coderabbitai[bot]"))
	assert.False(t, model.IsBotLogin("coderabbitai"))
	assert.False(t, model.IsBotLogin("[bot]x"))
	assert.Equal(t, "coderabbitai", model.LoginKey("CodeRabbitAI[bot]"))
	assert.Equal(t, "alice-h", model.LoginKey("Alice-H"))
}

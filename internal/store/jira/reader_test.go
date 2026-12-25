package jira_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/jira"
	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
)

func TestItem_ReturnsIDTitleBodyAndSeverityOfTheKey(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	got, err := built.Item(t.Context(), item)

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": item, "title": "A finding", "body": "The body.", "severity": "P1"}, got)
}

func TestItem_GivesAnUnknownSeverityAndAnEmptyBodyForAnIssueWithNeither(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: item, Summary: "Plain"})

	got, err := built.Item(t.Context(), item)

	require.NoError(t, err)
	assert.Equal(t, "P?", got["severity"])
	assert.Empty(t, got["body"])
}

func TestItem_RefusesAKeyThatIsNotAKeyOfTheProject(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	for _, id := range []string{"5", "OTHER-5", "PROJ-0", "PROJ-05", "PROJ-5/comment", "proj-5", ""} {
		_, err := built.Item(t.Context(), id)
		require.ErrorContains(t, err, "is not an issue of the project PROJ", id)
	}

	assert.Empty(t, fake.Calls(), "a key that is refused sends no call")
}

func TestItem_RefusesAnUnknownIssue(t *testing.T) {
	t.Parallel()

	_, built := open(t)

	_, err := built.Item(t.Context(), "PROJ-9")

	require.ErrorContains(t, err, "answered 404")
}

func TestItem_RefusesAnIssueWithNoSummary(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("GET /rest/api/2/issue/{key}", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusOK, map[string]any{"key": item, "fields": map[string]any{}})
	})

	_, err := built.Item(t.Context(), item)

	require.ErrorContains(t, err, "no readable title")
}

func TestItemList_AsksForTheOpenNonEpicIssuesOfTheProjectInKeyOrder(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: "PROJ-10", Summary: "ten"})
	fake.Add(jiratest.Issue{Key: "PROJ-9", Summary: "nine"})
	fake.Add(jiratest.Issue{Key: "PROJ-2", Summary: "done", Done: true})
	fake.Add(jiratest.Issue{Key: "PROJ-3", Summary: "an epic", Type: "Epic"})

	got, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Equal(t, []string{"PROJ-9", "PROJ-10"}, ids(got))
	assert.Equal(t, []string{"project = PROJ AND statusCategory != Done AND issuetype != Epic ORDER BY key ASC"}, fake.JQLs())
}

func ids(items []model.Item) []string {
	list := make([]string, len(items))
	for i, one := range items {
		list[i] = one.ID
	}

	return list
}

func TestItemList_AddsTheLabelAsAClause(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: "PROJ-1", Summary: "tagged", Labels: []string{"round"}})
	fake.Add(jiratest.Issue{Key: "PROJ-2", Summary: "plain"})

	got, err := built.ItemList(t.Context(), "round")

	require.NoError(t, err)
	assert.Equal(t, []string{"PROJ-1"}, ids(got))
	assert.Equal(t, `project = PROJ AND statusCategory != Done AND issuetype != Epic AND labels = "round" ORDER BY key ASC`, fake.JQLs()[0])
}

func TestItemList_EscapesTheQuotesOfALabel(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	_, err := built.ItemList(t.Context(), `a"b\c`)

	require.NoError(t, err)
	assert.Contains(t, fake.JQLs()[0], `labels = "a\"b\\c"`)
}

func TestItemList_RefusesALabelWithAControlCharacter(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	_, err := built.ItemList(t.Context(), "a\nb")

	require.ErrorContains(t, err, "control character")
	assert.Empty(t, fake.Calls())
}

func TestItemList_AddsTheConfiguredFilterInParentheses(t *testing.T) {
	t.Parallel()

	fake, built := open(t, func(set *jira.Settings) { set.JQL = "component = api OR component = web" })

	_, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Equal(t, "project = PROJ AND statusCategory != Done AND issuetype != Epic AND (component = api OR component = web) ORDER BY key ASC", fake.JQLs()[0])
}

func TestItemList_FollowsTheNextPageTokenUntilItIsAbsent(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.PageSize = 2

	for i := 1; i <= 5; i++ {
		fake.Add(jiratest.Issue{Key: fmt.Sprintf("PROJ-%d", i), Summary: "row"})
	}

	got, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Equal(t, []string{"PROJ-1", "PROJ-2", "PROJ-3", "PROJ-4", "PROJ-5"}, ids(got))
	assert.Len(t, fake.JQLs(), 3, "three pages")
}

// pager answers every search with the same page token and one row.
func pager(next func(call int) string) func(http.ResponseWriter, *http.Request) {
	calls := 0

	return func(w http.ResponseWriter, _ *http.Request) {
		calls++

		jiratest.Reply(w, http.StatusOK, map[string]any{
			"issues":        []any{map[string]any{"key": "PROJ-1", "fields": map[string]any{"summary": "row"}}},
			"nextPageToken": next(calls),
		})
	}
}

func TestItemList_RefusesATokenThatRepeats(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/search/jql", pager(func(int) string { return "same" }))

	_, err := built.ItemList(t.Context(), "")

	require.ErrorContains(t, err, `answered the page token "same" twice`)
}

func TestItemList_RefusesMorePagesThanTheCap(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/search/jql", pager(func(call int) string { return fmt.Sprintf("page-%d", call) }))

	_, err := built.ItemList(t.Context(), "")

	require.ErrorContains(t, err, "more than 50 pages")
	assert.Len(t, fake.Calls(), 51, "the account call and 50 pages")
}

func TestItemList_ReadsHoldSeverityAndAssigneeFromTheRow(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: "PROJ-1", Summary: "held", Labels: []string{"hold", "P2"}, Assignee: "acct-9", Parent: "PROJ-7"})

	got, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, model.Item{
		ID: "PROJ-1", Severity: model.SeverityP2, Hold: true, Parent: "PROJ-7", Assignee: "acct-9", HeldBy: "acct-9", Title: "held",
		Labels: []string{"hold", "P2"},
	}, got[0])
}

func TestItemList_MarksAnIssueOfTheCallerOwner(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	got, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Equal(t, model.AssociationOwner, got[0].Association)
}

func TestItemList_MarksAnIssueOfAnotherAccountForeign(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: item, Summary: "from outside", Creator: "acct-other"})

	got, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Equal(t, model.AssociationNone, got[0].Association)
}

func TestItemList_MarksAnIssueWithNoCreatorForeign(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: item, Summary: "no creator"})

	got, err := built.ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Empty(t, got[0].Association, "an empty association counts as foreign")
}

func TestItemList_RefusesARowWhoseKeyIsNotOfTheProject(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/search/jql", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusOK, map[string]any{"issues": []any{map[string]any{"key": "OTHER-1", "fields": map[string]any{"summary": "x"}}}})
	})

	_, err := built.ItemList(t.Context(), "")

	require.ErrorContains(t, err, "is not an issue of the project PROJ")
}

func TestItemList_RefusesARowWithNoSummary(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/search/jql", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusOK, map[string]any{"issues": []any{map[string]any{"key": item, "fields": map[string]any{}}}})
	})

	_, err := built.ItemList(t.Context(), "")

	require.ErrorContains(t, err, "no readable title")
}

func TestItemList_RefusesAnAnswerOfAccountWithoutAnID(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("GET /rest/api/2/myself", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusOK, map[string]any{"displayName": "nobody"})
	})

	_, err := built.ItemList(t.Context(), "")

	require.ErrorContains(t, err, "has no account id")
}

func TestItemList_ReadsTheAccountOnce(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	for range 2 {
		_, err := built.ItemList(t.Context(), "")
		require.NoError(t, err)
	}

	mine := 0

	for _, call := range fake.Calls() {
		if strings.HasSuffix(call.Path, "/myself") {
			mine++
		}
	}

	assert.Equal(t, 1, mine)
}

func TestComments_ReturnsBodiesOldestFirstWithoutMarkerLines(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: item, Summary: "s", Comments: []jiratest.Comment{
		{Body: "first\n\nbeehest-key: run-1:a", Author: jiratest.Caller},
		{Body: "second\n\nbeehest-key: run-1:b", Author: "acct-other"},
		{Body: "third", Author: ""},
	}})

	got, err := built.Comments(t.Context(), item)

	require.NoError(t, err)
	assert.Equal(t, []model.ItemComment{
		{Text: "first", Association: model.AssociationOwner, Engine: true},
		{Text: "second", Association: model.AssociationNone},
		{Text: "third", Association: ""},
	}, got)
}

func TestComments_AdvancesByTheRowsTheServerReturned(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.PageSize = 2

	var rows []jiratest.Comment
	for i := range 5 {
		rows = append(rows, jiratest.Comment{Body: fmt.Sprintf("c%d", i), Author: jiratest.Caller})
	}

	fake.Add(jiratest.Issue{Key: item, Summary: "s", Comments: rows})

	got, err := built.Comments(t.Context(), item)

	require.NoError(t, err)
	assert.Len(t, got, 5)

	var starts []string

	for _, call := range fake.Calls() {
		if strings.HasSuffix(call.Path, "/comment") {
			starts = append(starts, call.Query)
		}
	}

	require.Len(t, starts, 3)
	assert.Contains(t, starts[0], "startAt=0")
	assert.Contains(t, starts[1], "startAt=2")
	assert.Contains(t, starts[2], "startAt=4")
}

func TestComments_GivesAnEmptyListForAnIssueWithNoComment(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	got, err := built.Comments(t.Context(), item)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestComments_RefusesAKeyThatIsNotOfTheProject(t *testing.T) {
	t.Parallel()

	_, built := open(t)

	_, err := built.Comments(t.Context(), "5")

	require.ErrorContains(t, err, "is not an issue of the project PROJ")
}

func TestComments_RefusesMoreCommentPagesThanTheCap(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("GET /rest/api/2/issue/{key}/comment", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusOK, map[string]any{
			"startAt": 0, "maxResults": 1, "total": 1000000,
			"comments": []any{map[string]any{"body": "x", "author": map[string]any{"accountId": "a"}}},
		})
	})

	_, err := built.Comments(t.Context(), item)

	require.ErrorContains(t, err, "more than 50 pages")
}

func TestComments_RefusesWhenTheAccountCannotBeRead(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())
	down(fake)

	_, err := built.Comments(t.Context(), item)

	require.ErrorContains(t, err, "answered 500")
}

func TestParent_ReturnsTheKeyOfTheParent(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: item, Summary: "child", Parent: "PROJ-2"})

	got, err := built.Parent(t.Context(), item)

	require.NoError(t, err)
	assert.Equal(t, "PROJ-2", got)
}

func TestParent_GivesEmptyTextForAnIssueWithNoParent(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	got, err := built.Parent(t.Context(), item)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestParent_RefusesAnIssueThatDoesNotExist(t *testing.T) {
	t.Parallel()

	_, built := open(t)

	got, err := built.Parent(t.Context(), "PROJ-9")

	require.ErrorContains(t, err, "answered 404")
	assert.Empty(t, got, "an issue that cannot be read has no known parent")
}

func TestParent_RefusesAKeyThatIsNotOfTheProject(t *testing.T) {
	t.Parallel()

	_, built := open(t)

	_, err := built.Parent(t.Context(), "OTHER-1")

	require.ErrorContains(t, err, "is not an issue of the project PROJ")
}

func TestAuthor_SaysHowTheCreatorOfTheIssueStandsToTheAccountOfTheToken(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())
	fake.Add(jiratest.Issue{Key: "PROJ-2", Summary: "from outside", Creator: "acct-other"})
	fake.Add(jiratest.Issue{Key: "PROJ-3", Summary: "no creator"})

	for key, want := range map[string]model.Association{item: model.AssociationOwner, "PROJ-2": model.AssociationNone, "PROJ-3": ""} {
		got, err := built.Author(t.Context(), key)

		require.NoError(t, err)
		assert.Equal(t, want, got, key)
	}
}

func TestAuthor_RefusesAKeyOfAnotherProjectAnIssueThatIsNotThereAndAFailedRead(t *testing.T) {
	t.Parallel()

	_, built := open(t)

	_, err := built.Author(t.Context(), "OTHER-1")
	require.ErrorContains(t, err, "is not an issue of the project PROJ")

	got, err := built.Author(t.Context(), "PROJ-9")
	require.ErrorContains(t, err, "answered 404")
	assert.Empty(t, got, "an issue that cannot be read has no known author")
}

func TestAuthor_RefusesWhenTheAccountOfTheTokenCannotBeRead(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())
	down(fake)

	got, err := built.Author(t.Context(), item)

	require.ErrorContains(t, err, "answered 500")
	assert.Empty(t, got)
}

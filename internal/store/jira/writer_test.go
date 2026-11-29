package jira_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/jira"
	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
)

func TestCreate_FilesAnIssueOnceForAKey(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	plan := store.NewItem{Title: "Plan", Body: "The plan."}

	first, created, err := built.Create(t.Context(), "run-1:plan", plan)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "PROJ-1", first)

	again, created, err := built.Create(t.Context(), "run-1:plan", plan)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first, again)

	assert.Equal(t, 1, fake.Count())

	filed, _ := fake.Issue(first)
	assert.Equal(t, "The plan.\n\nbeehest-key: run-1:plan", filed.Description)
	assert.Equal(t, "Task", filed.Type)
}

func TestCreate_FilesTheConfiguredIssueType(t *testing.T) {
	t.Parallel()

	fake, built := open(t, func(set *jira.Settings) { set.IssueType = "Bug" })

	got, _, err := built.Create(t.Context(), "k", store.NewItem{Title: "t"})
	require.NoError(t, err)

	filed, _ := fake.Issue(got)
	assert.Equal(t, "Bug", filed.Type)
}

func TestCreate_ReturnsTheFirstIssueOfAKeyThatTheSearchFinds(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: "PROJ-3", Summary: "one", Description: "text\n\nbeehest-key: run-1:plan"})
	fake.Add(jiratest.Issue{Key: "PROJ-4", Summary: "two", Description: "beehest-key: run-1:plan"})
	fake.Add(jiratest.Issue{Key: "PROJ-5", Summary: "other key", Description: "beehest-key: run-1:plan10"})

	got, created, err := built.Create(t.Context(), "run-1:plan", store.NewItem{Title: "Plan"})

	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "PROJ-3", got)
	assert.Equal(t, 3, fake.Count())
}

func TestCreate_IgnoresASearchRowWhoseLineIsNotTheMarker(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: "PROJ-3", Summary: "words only", Description: "a beehest-key: run-1:plan inside a sentence"})

	got, created, err := built.Create(t.Context(), "run-1:plan", store.NewItem{Title: "Plan"})

	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "PROJ-2", got)
}

func TestCreate_SendsTheParentLabelsAndAssignee(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	got, created, err := built.Create(t.Context(), "k", store.NewItem{Title: "Child", Severity: "P2", Operator: true, Parent: "PROJ-1", Assignee: "acct-7"})

	require.NoError(t, err)
	assert.True(t, created)

	filed, _ := fake.Issue(got)
	assert.Equal(t, "PROJ-1", filed.Parent)
	assert.Equal(t, "acct-7", filed.Assignee)
	assert.ElementsMatch(t, []string{"P2", "operator"}, filed.Labels)
}

func TestCreate_RefusesAKeyWithAControlCharacter(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	_, _, err := built.Create(t.Context(), "run\n1", store.NewItem{Title: "t"})

	require.ErrorContains(t, err, "control character")
	assert.Empty(t, fake.Calls())
}

func TestCreate_RefusesAFailedSearchAndAFailedFiling(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	down(fake)

	_, _, err := built.Create(t.Context(), "k", store.NewItem{Title: "t"})
	require.ErrorContains(t, err, "answered 500")

	fake, built = open(t)
	fake.Override("POST /rest/api/2/issue", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad"}})
	})

	_, _, err = built.Create(t.Context(), "k", store.NewItem{Title: "t"})
	require.ErrorContains(t, err, "answered 400")
}

func TestCreate_RefusesAnAnswerWithAKeyOfAnotherProject(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/issue", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusCreated, map[string]any{"id": "1", "key": "OTHER-1", "self": "x"})
	})

	_, _, err := built.Create(t.Context(), "k", store.NewItem{Title: "t"})

	require.ErrorContains(t, err, "is not an issue of the project PROJ")
}

func TestCreate_RefusesASearchRowWithAKeyOfAnotherProject(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/search/jql", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusOK, map[string]any{"issues": []any{map[string]any{"key": "OTHER-1", "fields": map[string]any{"description": "beehest-key: k"}}}})
	})

	_, _, err := built.Create(t.Context(), "k", store.NewItem{Title: "t"})

	require.ErrorContains(t, err, "is not an issue of the project PROJ")
}

func TestSetStatus_ClosedRunsTheTransitionOfTheConfiguredName(t *testing.T) {
	t.Parallel()

	fake, built := open(t, func(set *jira.Settings) { set.ClosedTransition = "  done " })
	fake.Add(finding())

	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusClosed))

	got, _ := fake.Issue(item)
	assert.True(t, got.Done)
}

func TestSetStatus_ClosedOnADoneIssueRunsNoTransition(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	done := finding()
	done.Done = true
	fake.Add(done)

	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusClosed))

	for _, call := range fake.Calls() {
		assert.NotEqual(t, "POST", call.Method, "no write on a done issue: %s", call.Path)
	}
}

func TestSetStatus_RefusesWhenNoTransitionHasTheNameAndListsTheOnesThereAre(t *testing.T) {
	t.Parallel()

	fake, built := open(t, func(set *jira.Settings) { set.ClosedTransition = "Resolve" })
	fake.Also = []string{"Start"}
	fake.Add(finding())

	err := built.SetStatus(t.Context(), item, store.StatusClosed)

	require.ErrorContains(t, err, `offers 0 transitions named "Resolve"`)
	require.ErrorContains(t, err, "It offers: Done, Start")

	got, _ := fake.Issue(item)
	assert.False(t, got.Done)
}

func TestSetStatus_RefusesWhenTwoTransitionsHaveTheName(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Also = []string{"done"}
	fake.Add(finding())

	err := built.SetStatus(t.Context(), item, store.StatusClosed)

	require.ErrorContains(t, err, `offers 2 transitions named "Done"`)

	got, _ := fake.Issue(item)
	assert.False(t, got.Done)
}

func TestSetStatus_OpenOnADoneIssueNeedsTheReopenTransition(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	done := finding()
	done.Done = true
	fake.Add(done)

	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusOpen))

	got, _ := fake.Issue(item)
	assert.False(t, got.Done)

	fake, built = open(t, func(set *jira.Settings) { set.ReopenTransition = "" })
	fake.Add(done)

	err := built.SetStatus(t.Context(), item, store.StatusOpen)
	require.ErrorContains(t, err, "has no `reopen_transition` to reopen it")

	err = built.SetStatus(t.Context(), item, store.StatusHold)
	require.ErrorContains(t, err, "has no `reopen_transition` to reopen it")
}

func TestSetStatus_HoldAddsTheLabelOnce(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusHold))
	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusHold))

	got, _ := fake.Issue(item)
	assert.Equal(t, 1, strings.Count(strings.Join(got.Labels, ","), "hold"))
}

func TestSetStatus_HoldOnADoneIssueReopensItFirst(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	done := finding()
	done.Done = true
	fake.Add(done)

	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusHold))

	got, _ := fake.Issue(item)
	assert.False(t, got.Done)
	assert.Contains(t, got.Labels, "hold")
}

func TestSetStatus_OpenRemovesTheHoldLabel(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	held := finding()
	held.Labels = []string{"hold", "P1"}
	fake.Add(held)

	require.NoError(t, built.SetStatus(t.Context(), item, store.StatusOpen))

	got, _ := fake.Issue(item)
	assert.Equal(t, []string{"P1"}, got.Labels)
}

func TestSetStatus_RefusesAStatusThatIsNotOne(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	err := built.SetStatus(t.Context(), item, store.Status("paused"))

	require.ErrorContains(t, err, `the status "paused" is not one of open, closed and hold`)
}

func TestSetStatus_RefusesAKeyThatIsNotOfTheProjectAndAFailedRead(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	require.ErrorContains(t, built.SetStatus(t.Context(), "5", store.StatusClosed), "is not an issue of the project PROJ")
	require.ErrorContains(t, built.SetStatus(t.Context(), "PROJ-9", store.StatusClosed), "answered 404")

	fake.Add(finding())
	fake.Override("GET /rest/api/2/issue/{key}/transitions", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"gone"}})
	})

	require.Error(t, built.SetStatus(t.Context(), item, store.StatusClosed))
}

func TestComment_AddsOneCommentForAKey(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	require.NoError(t, built.Comment(t.Context(), item, "note", "first"))
	require.NoError(t, built.Comment(t.Context(), item, "note", "first"))
	require.NoError(t, built.Comment(t.Context(), item, "other", "second"))

	got, _ := fake.Issue(item)
	require.Len(t, got.Comments, 2)
	assert.Equal(t, "first\n\nbeehest-key: note", got.Comments[0].Body)
	assert.Equal(t, jiratest.Caller, got.Comments[0].Author)
}

func TestComment_RefusesAKeyThatIsNotOfTheProjectAndAFailedWrite(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	require.ErrorContains(t, built.Comment(t.Context(), "5", "k", "x"), "is not an issue of the project PROJ")

	fake.Add(finding())
	fake.Override("POST /rest/api/2/issue/{key}/comment", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"no"}})
	})

	require.ErrorContains(t, built.Comment(t.Context(), item, "k", "x"), "answered 400")
}

func TestCreate_FindsItsOwnIssueInsideTheSearchLag(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Lag = true

	first, created, err := built.Create(t.Context(), "run-1:plan", store.NewItem{Title: "Plan"})
	require.NoError(t, err)
	assert.True(t, created)

	again, created, err := built.Create(t.Context(), "run-1:plan", store.NewItem{Title: "Plan"})
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first, again)
	assert.Equal(t, 1, fake.Count())
}

func TestCreate_FilesASecondIssueWhenAnotherStoreFiledTheKeyInsideTheSearchLag(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Lag = true

	_, _, err := built.Create(t.Context(), "run-1:plan", store.NewItem{Title: "Plan"})
	require.NoError(t, err)

	restarted, err := jira.New(settingsFor(fake.URL), jiratest.Token)
	require.NoError(t, err)

	_, created, err := restarted.Create(t.Context(), "run-1:plan", store.NewItem{Title: "Plan"})
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, 2, fake.Count())
}

// searchBodies returns the bodies of the searches that the fake received.
func searchBodies(fake *jiratest.Server) []string {
	var bodies []string

	for _, one := range fake.Calls() {
		if strings.HasSuffix(one.Path, "/search/jql") {
			bodies = append(bodies, one.Body)
		}
	}

	return bodies
}

func TestCreate_ReconcilesOnlyTheLastFiftyIssuesItFiled(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	for i := range 52 {
		_, _, err := built.Create(t.Context(), "k"+strconv.Itoa(i), store.NewItem{Title: "t"})
		require.NoError(t, err)
	}

	_, _, err := built.Create(t.Context(), "k-last", store.NewItem{Title: "t"})
	require.NoError(t, err)

	bodies := searchBodies(fake)

	var sent struct {
		Reconcile []int64 `json:"reconcileIssues"`
	}

	require.NoError(t, json.Unmarshal([]byte(bodies[len(bodies)-1]), &sent))
	require.Len(t, sent.Reconcile, 50)
	assert.Equal(t, int64(10003), sent.Reconcile[0])
	assert.Equal(t, int64(10052), sent.Reconcile[49])
}

func TestCreate_SendsNoReconcileIdsBeforeItFiledAnIssue(t *testing.T) {
	t.Parallel()

	fake, built := open(t)

	_, _, err := built.Create(t.Context(), "k", store.NewItem{Title: "t"})
	require.NoError(t, err)

	assert.NotContains(t, searchBodies(fake)[0], "reconcileIssues")
}

func TestCreate_RefusesAnAnswerWithNoIssueId(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Override("POST /rest/api/2/issue", func(w http.ResponseWriter, _ *http.Request) {
		jiratest.Reply(w, http.StatusCreated, map[string]any{"key": "PROJ-1", "self": "x"})
	})

	_, _, err := built.Create(t.Context(), "k", store.NewItem{Title: "t"})

	require.ErrorContains(t, err, "has no issue id")
}

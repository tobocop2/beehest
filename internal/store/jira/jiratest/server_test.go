package jiratest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/jira"
)

const project = "PROJ"

// call sends one raw request to the fake with the right account, and returns the status and the body.
func call(t *testing.T, fake *Server, method, path, body string) (int, string) {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), method, fake.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", basic())
	request.Header.Set("Content-Type", "application/json")

	answer, err := http.DefaultClient.Do(request)
	require.NoError(t, err)

	defer answer.Body.Close()

	raw, err := io.ReadAll(answer.Body)
	require.NoError(t, err)

	return answer.StatusCode, string(raw)
}

func newAdapter(t *testing.T, fake *Server) *jira.Store {
	t.Helper()

	built, err := jira.New(jira.Settings{
		Site: fake.URL, Project: project, Email: Email, ClosedTransition: "Done", ReopenTransition: "Reopen", IssueType: "Task",
	}, Token)
	require.NoError(t, err)

	return built
}

func TestFake_EveryRequestTheAdapterSendsMatchesTheDocument(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	built := newAdapter(t, fake)
	ctx := t.Context()

	fake.Add(Issue{Key: "PROJ-1", Summary: "first", Description: "body", Creator: Caller, Labels: []string{"P1"}})

	id, created, err := built.Create(ctx, "run-1:plan", store.NewItem{Title: "t", Body: "b", Severity: "P2", Operator: true, Parent: "PROJ-1", Assignee: "acct-2"})
	require.NoError(t, err)
	require.True(t, created)

	_, err = built.Item(ctx, id)
	require.NoError(t, err)
	_, err = built.ItemList(ctx, "operator")
	require.NoError(t, err)
	_, err = built.Comments(ctx, id)
	require.NoError(t, err)
	_, err = built.Parent(ctx, id)
	require.NoError(t, err)
	require.NoError(t, built.Comment(ctx, id, "k", "text"))

	for _, status := range []store.Status{store.StatusHold, store.StatusClosed, store.StatusOpen} {
		require.NoError(t, built.SetStatus(ctx, id, status))
	}

	assert.Empty(t, fake.Violations())
	assert.GreaterOrEqual(t, len(fake.Calls()), 12)
}

func TestFake_EveryResponseMatchesTheDocument(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.Also = []string{"Start"}
	fake.Add(Issue{Key: "PROJ-1", Summary: "first", Creator: Caller, Comments: []Comment{{Body: "c", Author: Caller}}})

	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/rest/api/2/myself", "", 200},
		{"GET", "/rest/api/2/issue/PROJ-1", "", 200},
		{"GET", "/rest/api/2/issue/PROJ-9", "", 404},
		{"PUT", "/rest/api/2/issue/PROJ-1", `{"update":{"labels":[{"add":"hold"}]}}`, 204},
		{"PUT", "/rest/api/2/issue/PROJ-1", `{"update":{"labels":[{"remove":"hold"}]}}`, 204},
		{"POST", "/rest/api/2/issue", `{"fields":{"project":{"key":"PROJ"},"summary":"s","issuetype":{"name":"Task"}}}`, 201},
		{"GET", "/rest/api/2/issue/PROJ-1/comment?startAt=0&maxResults=1", "", 200},
		{"POST", "/rest/api/2/issue/PROJ-1/comment", `{"body":"hello"}`, 201},
		{"GET", "/rest/api/2/issue/PROJ-1/transitions", "", 200},
		{"POST", "/rest/api/2/issue/PROJ-1/transitions", `{"transition":{"id":"31"}}`, 204},
		{"GET", "/rest/api/2/issue/PROJ-1/transitions", "", 200},
		{"POST", "/rest/api/2/issue/PROJ-1/transitions", `{"transition":{"id":"41"}}`, 204},
		{"POST", "/rest/api/2/search/jql", `{"jql":"project = PROJ","maxResults":1}`, 200},
	} {
		status, body := call(t, fake, test.method, test.path, test.body)

		assert.Equal(t, test.status, status, "%s %s: %s", test.method, test.path, body)
	}

	assert.Empty(t, fake.Violations())
}

func TestFake_AnAnswerThatBreaksTheDocumentIsAViolation(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.Override("GET /rest/api/2/myself", func(w http.ResponseWriter, _ *http.Request) {
		Reply(w, http.StatusOK, map[string]any{"accountId": 5})
	})

	status, _ := call(t, fake, "GET", "/rest/api/2/myself", "")

	assert.Equal(t, http.StatusInternalServerError, status)
	require.Len(t, fake.Violations(), 1)
	assert.Empty(t, fake.Violations(), "a violation is read once")
}

func TestFake_ARequestThatBreaksTheDocumentIsAViolation(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)

	status, _ := call(t, fake, "POST", "/rest/api/2/issue", `{"fields":"not an object"}`)
	assert.Equal(t, http.StatusBadRequest, status)

	status, _ = call(t, fake, "DELETE", "/rest/api/2/issue/PROJ-1", "")
	assert.Equal(t, http.StatusNotFound, status)

	violations := fake.Violations()
	require.Len(t, violations, 2)
	assert.Contains(t, violations[0], "breaks the document")
	assert.Contains(t, violations[1], "no operation of the document matches")
}

func TestFake_ACallWithTheWrongAccountIsRefusedWithoutAViolation(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)

	request, err := http.NewRequestWithContext(t.Context(), "GET", fake.URL+"/rest/api/2/myself", nil)
	require.NoError(t, err)

	answer, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	require.NoError(t, answer.Body.Close())

	assert.Equal(t, http.StatusUnauthorized, answer.StatusCode)
	assert.Empty(t, fake.Violations())
}

func TestFake_ACutBodyIsAViolation(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), "POST", "/rest/api/2/issue", errReader{})

	fake.serve(recorder, request)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Len(t, fake.Violations(), 1)
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("cut") }

func TestFake_AHandlerRefusesABodyThatIsNotJSON(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()

	assert.False(t, read(recorder, httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader("{")), &struct{}{}))
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.True(t, read(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader("{}")), &struct{}{}))
}

func TestFake_ReplyAnswers500ForABodyThatCannotBeEncoded(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()

	Reply(recorder, http.StatusOK, make(chan int))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
}

func TestFake_PagesAndFaultsFollowTheirSettings(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.PageSize = 1
	fake.Add(Issue{Key: "PROJ-1", Summary: "a", Comments: []Comment{{Body: "1"}, {Body: "2"}}})
	fake.Add(Issue{Key: "PROJ-2", Summary: "b"})

	_, body := call(t, fake, "GET", "/rest/api/2/issue/PROJ-1/comment?maxResults=5", "")

	var page struct{ Comments []json.RawMessage }

	require.NoError(t, json.Unmarshal([]byte(body), &page))
	assert.Len(t, page.Comments, 1)

	_, body = call(t, fake, "POST", "/rest/api/2/search/jql", `{"jql":"project = PROJ","maxResults":50}`)
	assert.Regexp(t, `"nextPageToken":"page-1"`, body)
	assert.Equal(t, []string{"project = PROJ"}, fake.JQLs())

	fake.Fault = &Fault{Status: http.StatusTeapot, Header: http.Header{"X-Why": {"test"}}, Body: "short"}
	status, body := call(t, fake, "GET", "/rest/api/2/myself", "")
	assert.Equal(t, http.StatusTeapot, status)
	assert.Equal(t, "short", body)
}

// stubTB records what the fake asks of its test. Fatalf records the text and returns, so the code under test must return after it.
type stubTB struct {
	testing.TB

	cleanups []func()
	errors   []string
	fatal    string
}

func (*stubTB) Helper() {}

func (s *stubTB) Cleanup(clean func()) { s.cleanups = append(s.cleanups, clean) }

func (s *stubTB) Errorf(format string, args ...any) {
	s.errors = append(s.errors, fmt.Sprintf(format, args...))
}

func (s *stubTB) Fatalf(format string, args ...any) {
	s.fatal = fmt.Sprintf(format, args...)
}

func TestFake_ADocumentThatCannotBeReadStopsTheTest(t *testing.T) {
	t.Parallel()

	stub := &stubTB{}

	assert.Nil(t, start(stub, project, []byte("{")))
	assert.Contains(t, stub.fatal, "read the document")
}

func TestFake_AViolationThatTheTestDidNotTakeFailsTheTestAtTheEnd(t *testing.T) {
	t.Parallel()

	stub := &stubTB{}
	fake := start(stub, project, subset)

	status, _ := call(t, fake, "DELETE", "/rest/api/2/issue/PROJ-1", "")
	assert.Equal(t, http.StatusNotFound, status)

	for _, clean := range stub.cleanups {
		clean()
	}

	require.Len(t, stub.errors, 1)
	assert.Contains(t, stub.errors[0], "no operation of the document matches")
}

func TestFake_AHandlerDoesNotRunOnABodyThatIsNotJSON(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ran := false

	decoded(recorder, httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader("{")), func(struct{}) { ran = true })

	assert.False(t, ran)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestFake_ASearchSkipsEpicsAndIssuesWithoutTheLabel(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.Add(Issue{Key: "PROJ-1", Summary: "epic", Type: "Epic", Labels: []string{"x"}})
	fake.Add(Issue{Key: "PROJ-2", Summary: "plain"})
	fake.Add(Issue{Key: "PROJ-3", Summary: "labeled", Labels: []string{"x"}})

	_, body := call(t, fake, "POST", "/rest/api/2/search/jql", `{"jql":"project = PROJ AND issuetype != Epic AND labels = \"x\"","maxResults":50}`)

	assert.Contains(t, body, `"key":"PROJ-3"`)
	assert.NotContains(t, body, `"key":"PROJ-1"`)
	assert.NotContains(t, body, `"key":"PROJ-2"`)
}

func TestFake_AnOpenSearchSkipsADoneIssue(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.Add(Issue{Key: "PROJ-1", Summary: "closed", Done: true})
	fake.Add(Issue{Key: "PROJ-2", Summary: "open"})

	_, body := call(t, fake, "POST", "/rest/api/2/search/jql", `{"jql":"project = PROJ AND statusCategory != Done","maxResults":50}`)

	assert.Contains(t, body, `"key":"PROJ-2"`)
	assert.NotContains(t, body, `"key":"PROJ-1"`)
}

func TestFake_ADocumentThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, (&Server{}).loadRouter([]byte("{")), "read the document")
}

func TestFake_TheFakeCountsAndFindsItsIssues(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.Add(Issue{Key: "PROJ-1", Summary: "a"})

	found, held := fake.Issue("PROJ-1")
	assert.True(t, held)
	assert.Equal(t, "Task", found.Type)

	_, held = fake.Issue("PROJ-9")
	assert.False(t, held)
	assert.Equal(t, 1, fake.Count())
}

func TestFake_TheSubsetRecordsTheSourceAndTheSha256(t *testing.T) {
	t.Parallel()

	var doc struct {
		URL     string                    `json:"x-beehest-source-url"`
		Version string                    `json:"x-beehest-source-version"`
		SHA     string                    `json:"x-beehest-source-sha256"`
		Date    string                    `json:"x-beehest-source-date"`
		Paths   map[string]map[string]any `json:"paths"`
	}

	require.NoError(t, json.Unmarshal(subset, &doc))

	assert.Equal(t, "https://dac-static.atlassian.com/cloud/jira/platform/swagger.v3.json", doc.URL)
	assert.NotEmpty(t, doc.Version)
	assert.Regexp(t, `^[0-9a-f]{64}$`, doc.SHA)
	assert.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, doc.Date)

	operations := 0
	for _, methods := range doc.Paths {
		operations += len(methods)
	}

	assert.Len(t, doc.Paths, 6)
	assert.Equal(t, 9, operations, "the subset holds the nine operations that the adapter calls and no other")
}

func TestFake_AnIssueFiledInsideTheLagIsInASearchOnlyWhenItIsReconciled(t *testing.T) {
	t.Parallel()

	fake := NewServer(t, project)
	fake.Add(Issue{Key: "PROJ-1", Summary: "seeded"})
	fake.Lag = true

	status, body := call(t, fake, "POST", "/rest/api/2/issue", `{"fields":{"project":{"key":"PROJ"},"summary":"new","issuetype":{"name":"Task"}}}`)
	require.Equal(t, http.StatusCreated, status)
	assert.JSONEq(t, `{"id":"10002","key":"PROJ-2"}`, body)

	_, body = call(t, fake, "POST", "/rest/api/2/search/jql", `{"jql":"project = PROJ","maxResults":50}`)
	assert.Contains(t, body, `"key":"PROJ-1"`)
	assert.NotContains(t, body, `"key":"PROJ-2"`)

	_, body = call(t, fake, "POST", "/rest/api/2/search/jql", `{"jql":"project = PROJ","maxResults":50,"reconcileIssues":[10002]}`)
	assert.Contains(t, body, `"key":"PROJ-2"`)
}

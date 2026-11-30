package trellotest_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/trello"
	"github.com/tobocop2/beehest/internal/store/trello/trellotest"
)

const marked = "beehest-key: "

// board makes a fake with five cards: an open card, a card of another member, an epic, a card in the closed list and a card that no createCard action names.
func board(t *testing.T) *trellotest.Fake {
	t.Helper()

	fake := trellotest.New(t)
	fake.AddCard(trellotest.Card{ShortLink: "abc12345", Name: "Fix the parser", Desc: "It fails.", Labels: []string{"P1", "hold"}, Members: []string{trellotest.Me}, Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "def67890", Name: "Second card", Labels: []string{"bug"}, Members: []string{trellotest.Other}, Creator: trellotest.Other})
	fake.AddCard(trellotest.Card{ShortLink: "ghi00000", Name: "epic: plan", Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "jkl11111", Name: "Done card", List: "l-done", Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "mno22222", Name: "Moved in"})

	return fake
}

func open(t *testing.T, fake *trellotest.Fake) *trello.Store {
	t.Helper()

	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: fake.Doer(), BaseURL: fake.BaseURL()})
	require.NoError(t, err)

	return got
}

// send calls the fake with or without the right header and returns the status and the body.
func send(t *testing.T, fake *trellotest.Fake, method, path string, query url.Values, auth bool) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, fake.BaseURL()+path+"?"+query.Encode(), nil)
	require.NoError(t, err)

	if auth {
		req.Header.Set("Authorization", fmt.Sprintf(`OAuth oauth_consumer_key=%q, oauth_token=%q`, trellotest.Key, trellotest.Token))
	}

	resp, err := fake.Doer().Do(req)
	require.NoError(t, err)

	defer func() { require.NoError(t, resp.Body.Close()) }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, string(body)
}

func TestFake_EveryRequestIsInThePublishedDescription(t *testing.T) {
	t.Parallel()

	spec, err := trellotest.LoadSpec(trellotest.SpecFile)
	require.NoError(t, err)

	fake := board(t)
	fake.AddComment("abc12345", trellotest.Comment{Text: "first"})
	got := open(t, fake)

	_, err = got.ItemList(t.Context(), "P1")
	require.NoError(t, err)
	_, err = got.Item(t.Context(), "tr-abc12345")
	require.NoError(t, err)
	_, err = got.Comments(t.Context(), "tr-abc12345")
	require.NoError(t, err)
	require.NoError(t, got.Comment(t.Context(), "tr-abc12345", "run-1:note", "a note"))
	require.NoError(t, got.SetStatus(t.Context(), "tr-abc12345", store.StatusClosed))

	requests := fake.Requests()
	require.GreaterOrEqual(t, len(requests), 10)

	for _, one := range requests {
		assert.NoError(t, spec.CheckRequest(one), "%s %s", one.Method, one.Path)
	}
}

func TestFake_EveryDecodedFieldIsInThePublishedDescription(t *testing.T) {
	t.Parallel()

	spec, err := trellotest.LoadSpec(trellotest.SpecFile)
	require.NoError(t, err)

	for name, shape := range trello.Shapes() {
		raw, marshalErr := json.Marshal(shape) // a zero value has a key for each field that the store decodes
		require.NoError(t, marshalErr)

		var decoded any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.Empty(t, spec.CheckValue(name, decoded), name)
	}

	fake := board(t)
	fake.AddComment("abc12345", trellotest.Comment{Text: "first"})

	answers := []struct {
		schema string
		path   string
		query  url.Values
	}{
		{"Card", "/cards/abc12345", nil},
		{"Card", "/boards/b1/cards", nil},
		{"Label", "/boards/b1/labels", url.Values{"fields": {"name"}, "limit": {"1000"}}},
		{"TrelloList", "/boards/b1/lists", url.Values{"fields": {"name"}}},
		{"Member", "/members/me", url.Values{"fields": {"id"}}},
		{"Action", "/boards/b1/actions", url.Values{"filter": {"createCard"}, "limit": {"1000"}, "page": {"0"}}},
		{"Action", "/cards/abc12345/actions", url.Values{"filter": {"commentCard"}, "page": {"0"}}},
	}

	for _, one := range answers {
		status, body := send(t, fake, http.MethodGet, one.path, one.query, true)
		require.Equal(t, http.StatusOK, status, one.path)

		var decoded any
		require.NoError(t, json.Unmarshal([]byte(body), &decoded), one.path)
		assert.Empty(t, spec.CheckValue(one.schema, decoded), one.path)
	}
}

func TestSpec_HasTheRecordedSha256(t *testing.T) {
	t.Parallel()

	have, recorded, err := trellotest.Hashes(trellotest.SpecFile, trellotest.SourceFile)

	require.NoError(t, err)
	assert.NotEmpty(t, recorded)
	assert.Equal(t, recorded, have)
}

func TestSpec_RefusesAFileThatIsMissingOrBroken(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.json")
	require.NoError(t, os.WriteFile(broken, []byte("{"), 0o600))

	_, err := trellotest.LoadSpec(filepath.Join(dir, "none.json"))
	require.ErrorContains(t, err, "read the description")

	_, err = trellotest.LoadSpec(broken)
	require.ErrorContains(t, err, "decode the description")

	_, _, err = trellotest.Hashes(filepath.Join(dir, "none.json"), trellotest.SourceFile)
	require.ErrorContains(t, err, "read the description")

	_, _, err = trellotest.Hashes(trellotest.SpecFile, filepath.Join(dir, "none"))
	require.ErrorContains(t, err, "read the source")

	_, recorded, err := trellotest.Hashes(trellotest.SpecFile, broken)
	require.NoError(t, err)
	assert.Empty(t, recorded, "a source with no sha256 line records no hash")
}

func TestSpec_RefusesARequestThatTheDescriptionLacks(t *testing.T) {
	t.Parallel()

	spec, err := trellotest.LoadSpec(trellotest.SpecFile)
	require.NoError(t, err)

	tests := []struct {
		name    string
		request trellotest.Request
		want    string
	}{
		{"a route that is not there", trellotest.Request{Method: http.MethodGet, Path: "/nowhere/at/all"}, "no route"},
		{"a method that the route lacks", trellotest.Request{Method: http.MethodDelete, Path: "/members/me"}, "no DELETE operation"},
		{"a query parameter that the route lacks", trellotest.Request{Method: http.MethodGet, Path: "/boards/b1/cards", Query: url.Values{"fields": {"name"}}}, `"fields"`},
		{"a route with a literal segment that differs", trellotest.Request{Method: http.MethodGet, Path: "/cards/abc/attachmentz/zzz"}, "no route"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, spec.CheckRequest(tc.request), tc.want)
		})
	}

	require.NoError(t, spec.CheckRequest(trellotest.Request{Method: http.MethodPut, Path: "/cards/abc", Query: url.Values{"idList": {"l"}}}))
}

func TestSpec_ReportsAFieldThatTheDescriptionLacks(t *testing.T) {
	t.Parallel()

	spec, err := trellotest.LoadSpec(trellotest.SpecFile)
	require.NoError(t, err)

	problems := spec.CheckValue("Card", map[string]any{"shortLink": "a", "nonsense": "x"})
	require.Equal(t, []string{"Card.nonsense is not in the description"}, problems)

	problems = spec.CheckValue("Label", []any{map[string]any{"id": "a", "name": "x", "weight": 1}})
	require.Equal(t, []string{"Label.weight is not in the description"}, problems)
}

func TestFake_RefusesACallWithNoKeyAndAnswersFailureWhenToldTo(t *testing.T) {
	t.Parallel()

	fake := board(t)

	status, _ := send(t, fake, http.MethodGet, "/cards/abc12345", nil, false)
	assert.Equal(t, http.StatusUnauthorized, status)

	fake.Fail(http.StatusServiceUnavailable)

	status, body := send(t, fake, http.MethodGet, "/cards/abc12345", nil, true)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, "failed", strings.TrimSpace(body))

	fake.Fail(0)

	status, _ = send(t, fake, http.MethodGet, "/cards/abc12345", nil, true)
	assert.Equal(t, http.StatusOK, status)
}

func TestFake_ServesTheRoutesAndAnswersAMissingThingWith404Or400(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.AddComment("abc12345", trellotest.Comment{ID: "a-1", Date: "2026-02-02T00:00:00.000Z", Creator: trellotest.Other, Text: "kept"})
	fake.AddCard(trellotest.Card{ShortLink: "pqr33333", Untitled: true})

	tests := []struct {
		name   string
		method string
		path   string
		query  url.Values
		status int
	}{
		{"a card", http.MethodGet, "/cards/abc12345", url.Values{"fields": {"name"}}, http.StatusOK},
		{"a card that is not there", http.MethodGet, "/cards/zzz", nil, http.StatusNotFound},
		{"a card with no name", http.MethodGet, "/cards/pqr33333", nil, http.StatusOK},
		{"a move to a list", http.MethodPut, "/cards/abc12345", url.Values{"idList": {"l-done"}}, http.StatusOK},
		{"a move of a card that is not there", http.MethodPut, "/cards/zzz", url.Values{"idList": {"l-done"}}, http.StatusNotFound},
		{"a move to a list that is not there", http.MethodPut, "/cards/abc12345", url.Values{"idList": {"nowhere"}}, http.StatusBadRequest},
		{"the members", http.MethodGet, "/boards/b1/members", nil, http.StatusOK},
		{"the account of the token", http.MethodGet, "/members/me", nil, http.StatusOK},
		{"another account", http.MethodGet, "/members/someone", nil, http.StatusNotFound},
		{"a field that a member lacks", http.MethodGet, "/members/me", url.Values{"fields": {"nothing"}}, http.StatusOK},
		{"the actions of a board with a wrong filter", http.MethodGet, "/boards/b1/actions", url.Values{"filter": {"all"}}, http.StatusBadRequest},
		{"the comments of a card", http.MethodGet, "/cards/abc12345/actions", url.Values{"filter": {"commentCard"}, "page": {"0"}}, http.StatusOK},
		{"the comments of a card that is not there", http.MethodGet, "/cards/zzz/actions", url.Values{"filter": {"commentCard"}, "page": {"0"}}, http.StatusNotFound},
		{"a comment", http.MethodPost, "/cards/abc12345/actions/comments", url.Values{"text": {"hello"}}, http.StatusOK},
		{"a comment with no text", http.MethodPost, "/cards/abc12345/actions/comments", nil, http.StatusBadRequest},
		{"a comment on a card that is not there", http.MethodPost, "/cards/zzz/actions/comments", url.Values{"text": {"x"}}, http.StatusNotFound},
	}

	for _, tc := range tests {
		status, _ := send(t, fake, tc.method, tc.path, tc.query, true)
		assert.Equal(t, tc.status, status, tc.name)
	}

	assert.Equal(t, 3, fake.Moves(), "Moves counts the PUT requests, whatever the fake answered")
}

func TestFake_ServesCommentsNewestFirstInPagesAndAnEndlessFakeNeverEnds(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.PageSize(2)

	for index := range 3 {
		fake.AddComment("abc12345", trellotest.Comment{Text: "c" + strconv.Itoa(index)})
	}

	query := func(page string) url.Values { return url.Values{"filter": {"commentCard"}, "page": {page}} }

	_, first := send(t, fake, http.MethodGet, "/cards/abc12345/actions", query("0"), true)
	_, second := send(t, fake, http.MethodGet, "/cards/abc12345/actions", query("1"), true)
	_, third := send(t, fake, http.MethodGet, "/cards/abc12345/actions", query("2"), true)

	assert.Contains(t, first, "c2")
	assert.Contains(t, first, "c1")
	assert.Contains(t, second, "c0")
	assert.JSONEq(t, "[]", third)

	fake.Endless()

	_, again := send(t, fake, http.MethodGet, "/cards/abc12345/actions", query("40"), true)
	assert.Equal(t, 2, strings.Count(again, `"type":"commentCard"`), "an endless fake repeats a full page for any page number")
}

func TestFake_AListGivesTheStatusOfACardAndTheCountOfItsComments(t *testing.T) {
	t.Parallel()

	fake := board(t)
	listID := fake.AddList("Review")
	probe := trellotest.Probe{Fake: fake}

	assert.NotEmpty(t, listID)
	assert.Equal(t, store.StatusOpen, probe.Status("tr-abc12345"))
	assert.Equal(t, store.StatusClosed, probe.Status("tr-jkl11111"))
	assert.Equal(t, store.StatusOpen, probe.Status("tr-nothing"))
	assert.Zero(t, probe.Comments("tr-abc12345"))

	fake.AddComment("abc12345", trellotest.Comment{Text: marked + "x"})
	assert.Equal(t, 1, probe.Comments("tr-abc12345"))
}

func TestFake_LoadReadsTheFilesOfItsBlockAndNoOtherFile(t *testing.T) {
	t.Parallel()

	key, err := trellotest.Load("key")
	require.NoError(t, err)
	assert.Equal(t, trellotest.Key, key)

	token, err := trellotest.Load("token")
	require.NoError(t, err)
	assert.Equal(t, trellotest.Token, token)

	_, err = trellotest.Load("other")
	require.ErrorContains(t, err, `no credential file "other"`)
}

func TestFake_RefusesAPageOrALimitThatIsNotANumber(t *testing.T) {
	t.Parallel()

	fake := board(t)

	status, _ := send(t, fake, http.MethodGet, "/boards/b1/actions", url.Values{"filter": {"createCard"}, "limit": {"many"}, "page": {"0"}}, true)
	assert.Equal(t, http.StatusBadRequest, status)

	status, _ = send(t, fake, http.MethodGet, "/boards/b1/actions", url.Values{"filter": {"createCard"}, "limit": {"10"}, "page": {"first"}}, true)
	assert.Equal(t, http.StatusBadRequest, status)

	status, _ = send(t, fake, http.MethodGet, "/cards/abc12345/actions", url.Values{"filter": {"commentCard"}, "page": {"first"}}, true)
	assert.Equal(t, http.StatusBadRequest, status)
}

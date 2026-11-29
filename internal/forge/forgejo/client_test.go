package forgejo

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestNew_RefusesABadURLOrRepo(t *testing.T) {
	t.Parallel()

	for _, address := range []string{"http://git.example", "https://", "https://git.example/sub", "https://git.example?x=1", "https://user@git.example", "://bad", "git.example"} {
		_, err := New(address, testRepo, testToken, nil)
		require.Error(t, err, address)
		assert.Contains(t, err.Error(), "https address with no path", address)
	}

	_, err := New("https://git.example", "name", testToken, nil)
	require.ErrorContains(t, err, "owner/name")

	_, err = New("https://git.example", testRepo, "", nil)
	require.ErrorContains(t, err, "needs a token")
}

func TestNew_AcceptsAnHTTPSAddressAndGivesAClientATimeout(t *testing.T) {
	t.Parallel()

	for _, address := range []string{"https://git.example", "https://git.example/", "https://git.example:3000"} {
		f, err := New(address, testRepo, testToken, nil)
		require.NoError(t, err, address)
		assert.Equal(t, requestTimeout, f.client.Timeout)
	}

	f, err := New("https://git.example:3000/", testRepo, testToken, nil)
	require.NoError(t, err)
	assert.Equal(t, "https://git.example:3000/owner/name.git", f.CloneURL())
}

func TestCall_SendsTheTokenAndTheJSONBody(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST /api/v1/x": ok(`{}`)})

	_, err := f.call(t.Context(), http.MethodPost, "x", url.Values{"a": {"b"}}, map[string]string{"k": "v"})
	require.NoError(t, err)

	got := inst.last(t)
	assert.Equal(t, "token "+testToken, got.auth)
	assert.Equal(t, "a=b", got.query)
	assert.JSONEq(t, `{"k":"v"}`, got.body)
}

func TestCall_ABodyThatCannotBeEncodedIsAnErrorBeforeAnyRequest(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)

	_, err := f.call(t.Context(), http.MethodPost, "x", nil, make(chan int))
	require.ErrorContains(t, err, "cannot encode")
	assert.Empty(t, inst.requests())
}

func TestCall_AnInvalidMethodIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.call(t.Context(), "BAD METHOD", "x", nil, nil)
	require.ErrorContains(t, err, "cannot build the request")
}

func TestCall_AServerThatIsGoneIsAnError(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)
	inst.http.Close()

	_, err := f.call(t.Context(), http.MethodGet, "x", nil, nil)
	require.ErrorContains(t, err, "cannot send")
}

func TestCall_ACutAnswerIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/x": func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		if _, err := w.Write([]byte("{")); err != nil {
			return
		}
	}})

	_, err := f.call(t.Context(), http.MethodGet, "x", nil, nil)
	require.ErrorContains(t, err, "cannot read the answer")
}

func TestCall_AStatusOutsideTheSuccessRangeIsAStatusError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET /api/v1/bad":   answer(http.StatusInternalServerError, "boom"),
		"GET /api/v1/empty": answer(http.StatusNotFound, ""),
		"GET /api/v1/moved": answer(http.StatusMultipleChoices, ""),
	})

	_, err := f.call(t.Context(), http.MethodGet, "bad", nil, nil)
	require.EqualError(t, err, "GET bad answered 500: boom")
	assert.True(t, answered(err, http.StatusInternalServerError))
	assert.False(t, answered(err, http.StatusNotFound))

	_, err = f.call(t.Context(), http.MethodGet, "empty", nil, nil)
	require.EqualError(t, err, "GET empty answered 404")
	assert.True(t, answered(err, http.StatusNotFound))

	_, err = f.call(t.Context(), http.MethodGet, "moved", nil, nil)
	assert.True(t, answered(err, http.StatusMultipleChoices))

	assert.False(t, answered(context.Canceled, http.StatusNotFound))
}

func TestGetJSON_ARefusalNamesTheReadAndABadAnswerIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET /api/v1/good":  ok(`{"n":3}`),
		"GET /api/v1/null":  ok(`null`),
		"GET /api/v1/shape": ok(`[1]`),
	})

	var out struct {
		N int `json:"n"`
	}

	require.NoError(t, getJSON(t.Context(), f, "good", nil, "the number", &out))
	assert.Equal(t, 3, out.N)

	require.ErrorContains(t, getJSON(t.Context(), f, "null", nil, "the number", &out), "cannot read the number")
	require.ErrorContains(t, getJSON(t.Context(), f, "shape", nil, "the number", &out), "cannot read the number")
	require.ErrorContains(t, getJSON(t.Context(), f, "missing", nil, "the number", &out), "cannot read the number")
}

// numbers is a JSON list of count numbers.
func numbers(count int) string {
	items := make([]string, count)
	for i := range items {
		items[i] = strconv.Itoa(i)
	}

	return "[" + strings.Join(items, ",") + "]"
}

func TestGetPages_JoinsEveryPageAndKeepsTheQuery(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/list": func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			ok(numbers(pageSize))(w, r)

			return
		}

		ok(numbers(3))(w, r)
	}})

	rows, err := getPages[int](t.Context(), f, "list", url.Values{"state": {"open"}}, "the list")
	require.NoError(t, err)
	assert.Len(t, rows, pageSize+3)
	assert.Equal(t, "limit=50&page=2&state=open", inst.last(t).query)
}

func TestGetPages_ARunawayListIsRefusedNeverCut(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/list": ok(numbers(pageSize))})

	_, err := getPages[int](t.Context(), f, "list", nil, "the list")
	require.ErrorIs(t, err, model.ErrMorePages)
}

func TestGetPages_AFailedPageIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := getPages[int](t.Context(), f, "list", nil, "the list")
	require.ErrorContains(t, err, "cannot read the list")
}

func TestEscapePath_EscapesEachPartAndKeepsTheSlashes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a%20b/c%3Fd", escapePath("a b/c?d"))
}

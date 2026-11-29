package trello_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/trello"
	"github.com/tobocop2/beehest/internal/store/trello/trellotest"
)

// everyCall runs each read and write of the store and returns the error of each, by name.
func everyCall(t *testing.T, got *trello.Store) map[string]error {
	t.Helper()

	ctx := t.Context()
	_, itemErr := got.Item(ctx, first)
	_, listErr := got.ItemList(ctx, "")
	_, commentsErr := got.Comments(ctx, first)

	return map[string]error{
		"Item":      itemErr,
		"ItemList":  listErr,
		"Comments":  commentsErr,
		"Comment":   got.Comment(ctx, first, "k", "text"),
		"SetStatus": got.SetStatus(ctx, first, store.StatusClosed),
	}
}

func TestClient_SendsTheKeyAndTokenInTheHeaderOnly(t *testing.T) {
	t.Parallel()

	fake := board(t)
	got := open(t, fake)

	for name, err := range everyCall(t, got) {
		require.NoError(t, err, name)
	}

	want := fmt.Sprintf(`OAuth oauth_consumer_key=%q, oauth_token=%q`, trellotest.Key, trellotest.Token)
	requests := fake.Requests()
	require.NotEmpty(t, requests)

	for _, one := range requests {
		assert.Equal(t, want, one.Authorization, one.Path)
		assert.NotContains(t, one.URL, trellotest.Key)
		assert.NotContains(t, one.URL, trellotest.Token)
		assert.NotContains(t, one.URL, "key=")
		assert.NotContains(t, one.URL, "token=")
	}
}

func TestClient_Answers401And429WithAnErrorThatSaysWhy(t *testing.T) {
	t.Parallel()

	fake := board(t)
	got := open(t, fake)

	fake.Fail(http.StatusUnauthorized)

	for name, err := range everyCall(t, got) {
		require.ErrorContains(t, err, "Renew the token", name)
		assert.NotContains(t, err.Error(), trellotest.Token, name)
		assert.NotContains(t, err.Error(), trellotest.Key, name)
	}

	fake.Fail(http.StatusTooManyRequests)

	for name, err := range everyCall(t, got) {
		require.ErrorContains(t, err, "rate limit of Trello", name)
		require.ErrorContains(t, err, "300 requests per 10 seconds", name)
	}
}

func TestClient_AFailedAnswerIsAnErrorEverywhere(t *testing.T) {
	t.Parallel()

	fake := board(t)
	got := open(t, fake)

	for _, status := range []int{http.StatusInternalServerError, http.StatusFound, http.StatusBadRequest} {
		fake.Fail(status)

		for name, err := range everyCall(t, got) {
			require.ErrorContains(t, err, fmt.Sprintf("HTTP %d", status), name)
		}
	}
}

func TestClient_AnAnswerOfTheWrongShapeIsAnError(t *testing.T) {
	t.Parallel()

	for _, body := range []string{"{", "null", `{"shortLink":1}`, ""} {
		got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: answers{"/cards/abc12345": body}, BaseURL: "https://stub.invalid/1"})
		require.NoError(t, err)

		_, err = got.Item(t.Context(), first)
		require.Error(t, err, "the body %q", body)
		assert.NotContains(t, err.Error(), "<nil>")
	}
}

func TestClient_AFailureToSendOrToReadIsAnErrorWithNoTextOfTheRequest(t *testing.T) {
	t.Parallel()

	refused := doerFunc(func(req *http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: errors.New("connection refused")}
	})
	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: refused, BaseURL: "https://stub.invalid/1"})
	require.NoError(t, err)

	err = got.SetStatus(t.Context(), first, store.StatusClosed)
	require.ErrorContains(t, err, "connection refused")

	_, err = got.Item(t.Context(), first)
	require.ErrorContains(t, err, "connection refused")
	assert.NotContains(t, err.Error(), "stub.invalid", "the URL of a request holds the text of a comment, so no error names it")

	plain := doerFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to host") })
	got, err = trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: plain, BaseURL: "https://stub.invalid/1"})
	require.NoError(t, err)

	_, err = got.Item(t.Context(), first)
	require.ErrorContains(t, err, "no route to host")

	torn := doerFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: brokenBody{}, Header: http.Header{}}, nil
	})
	got, err = trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: torn, BaseURL: "https://stub.invalid/1"})
	require.NoError(t, err)

	_, err = got.Item(t.Context(), first)
	require.ErrorContains(t, err, "cannot read the answer of Trello")
}

func TestClient_ABaseThatIsNotAURLIsAnError(t *testing.T) {
	t.Parallel()

	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: answers{}, BaseURL: "https://stub.invalid/\x7f"})
	require.NoError(t, err)

	_, err = got.Item(t.Context(), first)

	require.ErrorContains(t, err, "cannot build the request GET /cards/abc12345")
}

func TestClient_TheTextOfAnErrorHoldsNoQueryAndNoSecret(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.FailRoute(http.MethodPost, "/cards", http.StatusInternalServerError)

	err := open(t, fake).Comment(t.Context(), first, "k", "privatewords")

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "privatewords", "a text with no space is the same in a URL")
	assert.NotContains(t, err.Error(), trellotest.Token)
}

func TestNew_UsesTheApiOfTrelloWhenNoTransportIsGiven(t *testing.T) {
	t.Parallel()

	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{})

	require.NoError(t, err)
	assert.NotNil(t, got)
}

func TestClient_NeverSendsTheKeyAndTokenToARedirectTarget(t *testing.T) {
	t.Parallel()

	var followed atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			followed.Add(1)

			return
		}

		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	t.Cleanup(server.Close)

	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{BaseURL: server.URL})
	require.NoError(t, err)

	_, err = got.Item(t.Context(), first)

	require.ErrorContains(t, err, "HTTP 302")
	assert.Zero(t, followed.Load(), "the default client does not follow a redirect")
}

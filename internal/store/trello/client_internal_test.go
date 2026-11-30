package trello

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClient_NeverSendsTheKeyAndTokenFromHTTPSToPlainHTTP(t *testing.T) {
	t.Parallel()

	var plainRequests atomic.Int32

	var plainAuthorization atomic.Value

	plain := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		plainRequests.Add(1)
		plainAuthorization.Store(r.Header.Get("Authorization"))
	}))
	t.Cleanup(plain.Close)

	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/steal", http.StatusFound)
	}))
	t.Cleanup(secure.Close)

	api := newClient(nil, secure.URL, "the-key", "the-token")

	// The default client is always an *http.Client. Only its transport changes, so that it trusts the certificate of the test server; the redirect policy under test stays.
	stock, ok := api.doer.(*http.Client)
	require.True(t, ok)

	stock.Transport = secure.Client().Transport

	_, err := api.send(t.Context(), http.MethodGet, "/cards/abc", nil)

	assert.Zero(t, plainRequests.Load(), "no request reaches the plain http endpoint: %v", plainAuthorization.Load())
	assert.ErrorContains(t, err, "HTTP 302")
}

package forgejo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// redirectTo returns a handler that answers with the status and a redirect to the login read of the server at target.
func redirectTo(target string, status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target+"/api/v1/user", status) }
}

// redirectRefusal returns the text of the redirect policy that stopped the request of err.
func redirectRefusal(t *testing.T, err error) string {
	t.Helper()

	var stopped *url.Error
	require.ErrorAs(t, err, &stopped)

	return stopped.Err.Error()
}

// counted is a test server that counts its requests.
type counted struct {
	hits atomic.Int32
}

func (c *counted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.hits.Add(1)
	ok(`{"login": "elsewhere"}`)(w, r)
}

func TestRedirect_ToPlainHTTPSendsNoTokenAndFails(t *testing.T) {
	t.Parallel()

	plain := &counted{}
	server := httptest.NewServer(plain)
	t.Cleanup(server.Close)

	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/user": redirectTo(server.URL, http.StatusFound)})

	_, err := f.Login(t.Context())
	assert.Contains(t, redirectRefusal(t, err), "not https on")
	assert.Zero(t, plain.hits.Load(), "the plain http server gets no request, so it gets no token")
}

func TestRedirect_ToAnotherHTTPSPortSendsNoTokenAndFails(t *testing.T) {
	t.Parallel()

	other := &counted{}
	server := httptest.NewTLSServer(other)
	t.Cleanup(server.Close)

	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/user": redirectTo(server.URL, http.StatusTemporaryRedirect)})

	_, err := f.Login(t.Context())
	assert.Contains(t, redirectRefusal(t, err), "not https on")
	assert.Zero(t, other.hits.Load(), "an https server on another port gets no request")
}

func TestRedirect_OnTheSameOriginIsFollowedWithTheToken(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET /api/v1/user": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/api/v1/users/me", http.StatusSeeOther)
		},
		"GET /api/v1/users/me": ok(`{"login": "writer"}`),
	})

	login, err := f.Login(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "writer", login)
	assert.Equal(t, "/api/v1/users/me", inst.last(t).path)
	assert.Equal(t, "token "+testToken, inst.last(t).auth, "the token goes to the same instance after a redirect")
}

func TestRedirect_ALoopStopsAtTheLimit(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET /api/v1/user": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/api/v1/user", http.StatusFound)
		},
	})

	_, err := f.Login(t.Context())
	assert.Contains(t, redirectRefusal(t, err), "more than 10 redirects")
	assert.Len(t, inst.requests(), maxRedirects)
}

func TestNew_EveryClientRefusesARedirectOffTheInstanceAndTheClientOfTheCallerIsKept(t *testing.T) {
	t.Parallel()

	given := &http.Client{}

	for name, client := range map[string]*http.Client{"made": nil, "given": given} {
		f, err := New("https://Git.Example", testRepo, testToken, client)
		require.NoError(t, err, name)
		require.NotNil(t, f.client.CheckRedirect, name)

		for target, allowed := range map[string]bool{
			"https://git.example/a":      true,
			"https://git.example:443/a":  true,
			"http://git.example/a":       false,
			"https://git.example:8443/a": false,
			"https://other.example/a":    false,
		} {
			next, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
			require.NoError(t, err)

			refused := f.client.CheckRedirect(next, []*http.Request{next})
			assert.Equal(t, allowed, refused == nil, "%s %s", name, target)
		}
	}

	assert.Nil(t, given.CheckRedirect, "the client of the caller is not changed")
}

func TestCall_TheDetailOfAFailedAnswerIsCutAt200Runes(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("é", maxDetail+100)
	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/x": answer(http.StatusInternalServerError, long)})

	_, err := f.call(t.Context(), http.MethodGet, "x", url.Values{}, nil)

	var bad *statusError
	require.ErrorAs(t, err, &bad)
	assert.Equal(t, maxDetail, utf8.RuneCountInString(bad.detail))
	assert.True(t, strings.HasPrefix(long, bad.detail))
}

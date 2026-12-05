package forgejo

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	testRepo  = "owner/name"
	testToken = "secret-token"
	testTip   = "0123456789abcdef0123456789abcdef01234567"
	testOther = "89abcdef0123456789abcdef0123456789abcdef"
	apiRoot   = "/api/v1/repos/owner/name/"
)

// seen is one request that the test server received.
type seen struct {
	method string
	path   string
	query  string
	body   string
	auth   string
}

// instance is a test server that records each request it gets. Its routes are Go 1.22 patterns such as "GET /api/v1/user".
type instance struct {
	mu   sync.Mutex
	log  []seen
	mux  *http.ServeMux
	http *httptest.Server
}

// requests returns the requests received so far.
func (i *instance) requests() []seen {
	i.mu.Lock()
	defer i.mu.Unlock()

	return append([]seen(nil), i.log...)
}

// last returns the last request received.
func (i *instance) last(t *testing.T) seen {
	t.Helper()

	all := i.requests()
	require.NotEmpty(t, all)

	return all[len(all)-1]
}

// serve starts a test instance over https with the routes, and returns it with a forge of testRepo on it.
func serve(t *testing.T, routes map[string]http.HandlerFunc) (*instance, *Forge) {
	t.Helper()

	inst := &instance{mux: http.NewServeMux()}
	for pattern, handler := range routes {
		inst.mux.HandleFunc(pattern, handler)
	}

	inst.http = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		inst.mu.Lock()
		inst.log = append(inst.log, seen{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(data), auth: r.Header.Get("Authorization")})
		inst.mu.Unlock()

		// A route may read the body that the log recorded.
		r.Body = io.NopCloser(bytes.NewReader(data))

		inst.mux.ServeHTTP(w, r)
	}))

	t.Cleanup(inst.http.Close)

	f, err := New(inst.http.URL, testRepo, testToken, inst.http.Client())
	require.NoError(t, err)

	return inst, f
}

// answer returns a handler that sends the status and the body.
func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			return
		}
	}
}

// ok returns a handler that sends 200 and the body.
func ok(body string) http.HandlerFunc { return answer(http.StatusOK, body) }

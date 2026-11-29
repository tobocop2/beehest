package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

const (
	// maxAnswer is the most bytes of one answer that the adapter reads.
	maxAnswer = 16 << 20
	// detailLimit is the most bytes of an error answer that a refusal quotes.
	detailLimit = 300
)

// httpClient is the HTTP client of the adapter. This file is the only one of the package that reaches the network.
type httpClient = http.Client

// newClient returns the client of the adapter. It follows no redirect, so the token never goes to another address.
func newClient() *httpClient {
	return &http.Client{
		Timeout:       callTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// request is one call to the API: the method, the path after the API root, the query and the body, which is nil for none.
type request struct {
	method string
	path   string
	query  url.Values
	body   any
}

func get(path string, query url.Values) request {
	return request{method: http.MethodGet, path: path, query: query}
}

func post(path string, body any) request {
	return request{method: http.MethodPost, path: path, body: body}
}

func put(path string, body any) request {
	return request{method: http.MethodPut, path: path, body: body}
}

// label names the call in a refusal and in a decode error. It holds no query, so it holds no text of a filter.
func (r request) label() string { return r.method + " " + apiRoot + r.path }

// reader returns the body of the call as JSON. A call with no body has the empty body.
func (r request) reader() (io.Reader, error) {
	if r.body == nil {
		return http.NoBody, nil
	}

	raw, err := json.Marshal(r.body)

	return bytes.NewReader(raw), err
}

// address returns the address of the call on the site.
func (r request) address(site string) string {
	target := site + apiRoot + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}

	return target
}

// build makes the HTTP request of a call, with the Basic authorization of the account.
func (s *Store) build(ctx context.Context, call request) (*http.Request, error) {
	body, err := call.reader()
	if err != nil {
		return nil, err
	}

	built, err := http.NewRequestWithContext(ctx, call.method, call.address(s.set.Site), body)
	if err != nil {
		return nil, err
	}

	built.SetBasicAuth(s.set.Email, s.token)
	built.Header.Set("Accept", "application/json")

	if call.body != nil {
		built.Header.Set("Content-Type", "application/json")
	}

	return built, nil
}

// answer is the status, the Retry-After header and the text of one answer.
type answer struct {
	status int
	retry  string
	text   string
}

// send runs one call and reads the answer. A failure of the call does not hold the token.
func (s *Store) send(ctx context.Context, call request) (answer, error) {
	built, err := s.build(ctx, call)
	if err != nil {
		return answer{}, store.Refuse("jira: %s cannot be built: %s", call.label(), s.scrub(err.Error()))
	}

	sent, err := s.client.Do(built)
	if err != nil {
		return answer{}, store.Refuse("jira: %s failed: %s", call.label(), s.scrub(err.Error()))
	}

	defer sent.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(sent.Body, maxAnswer))
	if err != nil {
		return answer{}, store.Refuse("jira: %s answer cannot be read: %s", call.label(), s.scrub(err.Error()))
	}

	return answer{status: sent.StatusCode, retry: sent.Header.Get("Retry-After"), text: string(raw)}, nil
}

// do runs one call and returns the text of a 2xx answer. Any other answer is a refusal that does not hold the token.
func (s *Store) do(ctx context.Context, call request) (string, error) {
	got, err := s.send(ctx, call)
	if err != nil {
		return "", err
	}

	switch {
	case got.status >= http.StatusOK && got.status < http.StatusMultipleChoices:
		return got.text, nil
	case got.status == http.StatusTooManyRequests:
		return "", store.Refuse("jira: %s answered 429, too many requests. Retry after %q seconds", call.label(), got.retry)
	}

	return "", store.Refuse("jira: %s answered %d%s", call.label(), got.status, s.detail(got.text))
}

// detail returns the start of an error answer for a refusal, or an empty text for an empty answer.
func (s *Store) detail(text string) string {
	text = strings.TrimSpace(s.scrub(text))
	if text == "" {
		return ""
	}

	if len(text) > detailLimit {
		text = text[:detailLimit]
	}

	return ": " + text
}

// scrub removes the token from text, and the base64 of `email:token` that the Authorization header holds. The longer text goes first.
func (s *Store) scrub(text string) string {
	basic := base64.StdEncoding.EncodeToString([]byte(s.set.Email + ":" + s.token))

	return strings.ReplaceAll(strings.ReplaceAll(text, basic, "[REDACTED]"), s.token, "[REDACTED]")
}

// fetch runs one call and decodes its answer into a T. An answer of another shape is a refusal that names the call.
func fetch[T any](ctx context.Context, s *Store, call request) (*T, error) {
	text, err := s.do(ctx, call)
	if err != nil {
		return nil, err
	}

	out, err := model.Decode[T](call.label(), text)
	if err != nil {
		return nil, store.Unreadable(err)
	}

	return &out, nil
}

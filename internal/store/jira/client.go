package jira

import (
	"bytes"
	"context"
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

// request is one call to the API: the method, the path after the API root, the query and the body, which is nil for none.
type request struct {
	method string
	path   string
	query  url.Values
	body   any
}

// label names the call in a refusal and in a decode error. It holds no query, so it holds no text of a filter.
func (r request) label() string { return r.method + " " + apiRoot + r.path }

// build makes the HTTP request of a call, with the Basic authorization of the account.
func (s *Store) build(ctx context.Context, call request) (*http.Request, error) {
	var body io.Reader

	if call.body != nil {
		raw, err := json.Marshal(call.body)
		if err != nil {
			return nil, err
		}

		body = bytes.NewReader(raw)
	}

	target := s.set.Site + apiRoot + call.path
	if len(call.query) > 0 {
		target += "?" + call.query.Encode()
	}

	built, err := http.NewRequestWithContext(ctx, call.method, target, body)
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

// do runs one call and returns the text of a 2xx answer. Any other answer is a refusal that does not hold the token.
func (s *Store) do(ctx context.Context, call request) (string, error) {
	built, err := s.build(ctx, call)
	if err != nil {
		return "", store.Refuse("jira: %s cannot be built: %s", call.label(), s.scrub(err.Error()))
	}

	answer, err := s.client.Do(built)
	if err != nil {
		return "", store.Refuse("jira: %s failed: %s", call.label(), s.scrub(err.Error()))
	}

	defer answer.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(answer.Body, maxAnswer))
	if err != nil {
		return "", store.Refuse("jira: %s answer cannot be read: %s", call.label(), s.scrub(err.Error()))
	}

	text := string(raw)

	switch {
	case answer.StatusCode/100 == 2:
		return text, nil
	case answer.StatusCode == http.StatusTooManyRequests:
		return "", store.Refuse("jira: %s answered 429, too many requests. Retry after %q seconds", call.label(), answer.Header.Get("Retry-After"))
	}

	return "", store.Refuse("jira: %s answered %d%s", call.label(), answer.StatusCode, s.detail(text))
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

// scrub removes the token from text.
func (s *Store) scrub(text string) string { return strings.ReplaceAll(text, s.token, "[REDACTED]") }

// fetch runs one call and decodes its answer into T. An answer of another shape is a refusal that names the call.
func fetch[T any](ctx context.Context, s *Store, call request) (T, error) {
	var zero T

	text, err := s.do(ctx, call)
	if err != nil {
		return zero, err
	}

	out, err := model.Decode[T](call.label(), text)

	return out, store.Unreadable(err)
}

package trello

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// This is the only file of the package that imports net/http. A switch of the transport changes this file and the fake in trellotest, and no other.

const (
	defaultBase = "https://api.trello.com/1"
	callTimeout = 30 * time.Second
	// maxAnswer is the most bytes of one answer that the client reads.
	maxAnswer = 16 << 20
)

// Doer sends one request. *http.Client is a Doer.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// client calls the Trello REST API with the key and the token in the Authorization header. The secret is never in a URL and never in an error text.
type client struct {
	doer  Doer
	base  string
	key   string
	token string
}

func newClient(doer Doer, base, key, token string) *client {
	if doer == nil {
		doer = &http.Client{
			Timeout:       callTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}

	if base == "" {
		base = defaultBase
	}

	return &client{doer: doer, base: base, key: key, token: token}
}

// send makes one request and returns the body of a 2xx answer. Any other answer, and any failure to send, is an error that names the call and never the secret.
func (c *client) send(ctx context.Context, method, path string, query url.Values) ([]byte, error) {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, store.Refuse("store: cannot build the request %s %s; refusing", method, path)
	}

	req.Header.Set("Authorization", fmt.Sprintf(`OAuth oauth_consumer_key=%q, oauth_token=%q`, c.key, c.token))
	req.Header.Set("Accept", "application/json")

	return c.answer(req, method, path)
}

// answer sends the request and reads the answer.
func (c *client) answer(req *http.Request, method, path string) ([]byte, error) {
	resp, err := c.doer.Do(req)
	if err != nil {
		return nil, store.Refuse("store: Trello did not answer %s %s: %v", method, path, withoutURL(err))
	}

	defer func() { _ = resp.Body.Close() }() // a close error after the read carries nothing the caller can use

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return nil, store.Refuse("store: cannot read the answer of Trello to %s %s: %v", method, path, err)
	}

	return body, statusError(resp.StatusCode, method, path)
}

// withoutURL drops the URL that net/http puts in the error of a failed send, because the URL holds the text of a comment.
func withoutURL(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		return failed.Err
	}

	return err
}

// statusError is nil for a 2xx answer. A 401 says to renew the token and a 429 names the limit of Trello.
func statusError(code int, method, path string) error {
	switch {
	case code >= http.StatusOK && code < http.StatusMultipleChoices:
		return nil
	case code == http.StatusUnauthorized:
		return store.Refuse("store: Trello refused the key or the token (HTTP 401) for %s %s. Renew the token and write it in the token file", method, path)
	case code == http.StatusTooManyRequests:
		return store.Refuse("store: Trello refused %s %s because a rate limit of Trello is reached (HTTP 429, 300 requests per 10 seconds for a key, 100 for a token). Run the step again later", method, path)
	}

	return store.Refuse("store: Trello answered HTTP %d for %s %s", code, method, path)
}

// read reads the answer to a GET as the type T into out.
func read[T any](ctx context.Context, c *client, path string, query url.Values, out *T) error {
	text, err := c.send(ctx, http.MethodGet, path, query)
	if err != nil {
		return err
	}

	got, err := model.Decode[T]("Trello GET "+path, string(text))
	if err != nil {
		return store.Unreadable(err)
	}

	*out = got

	return nil
}

// put sends an update and drops the answer.
func (c *client) put(ctx context.Context, path string, query url.Values) error {
	_, err := c.send(ctx, http.MethodPut, path, query)

	return err
}

// post sends a new object and drops the answer.
func (c *client) post(ctx context.Context, path string, query url.Values) error {
	_, err := c.send(ctx, http.MethodPost, path, query)

	return err
}

package trello_test

import (
	"io"
	"net/http"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
)

// answers is a Doer that answers each path below the base with a fixed body and the status 200, and any other path with 404. Its base URL ends in /1.
type answers map[string]string

func (a answers) Do(req *http.Request) (*http.Response, error) {
	body, found := a[strings.TrimPrefix(req.URL.Path, "/1")]
	status := http.StatusOK

	if !found {
		status = http.StatusNotFound
	}

	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: req}, nil
}

// doerFunc is a Doer made of a function.
type doerFunc func(req *http.Request) (*http.Response, error)

func (f doerFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

// brokenBody is a body that fails to read.
type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (brokenBody) Close() error             { return nil }

func keysOf(args []config.Arg) []string {
	keys := make([]string, len(args))
	for index, arg := range args {
		keys[index] = arg.Key
	}

	return keys
}

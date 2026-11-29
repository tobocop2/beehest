// Package forgejo implements forge.Forge over the REST API of Forgejo and Gitea.
package forgejo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// Name is the name that a project chooses this forge by, and GiteaName is the second name of the same adapter.
const (
	Name      model.ForgeName = "forgejo"
	GiteaName model.ForgeName = "gitea"
)

const (
	// pageSize is the rows that one page of a list asks for. Forgejo cuts a larger page to its own limit.
	pageSize = 50
	// maxPages is the most pages that one list read follows.
	maxPages = 100
	// maxDetail is the most characters of an error answer that a refusal shows.
	maxDetail = 200
	// requestTimeout is the time that one request takes at most when the caller gives no client.
	requestTimeout = 30 * time.Second
)

// The methods of the calls. Only this file imports net/http, so a change of transport touches this file alone.
const (
	methodGet   = "GET"
	methodPost  = "POST"
	methodPatch = "PATCH"
)

// Forge is the REST API of one repository on one Forgejo or Gitea instance.
type Forge struct {
	repo   string
	owner  string
	name   string
	root   string
	token  string
	client *http.Client
}

// New returns the forge of repo, written owner/name, on the instance at address. The address is an https address with no path.
// The token is the one credential of every call. A nil client gets a client with a timeout.
func New(address, repo, token string, client *http.Client) (*Forge, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.User != nil {
		return nil, forge.Refuse("The url of the forgejo block must be an https address with no path, such as https://git.example.")
	}

	owner, name, ok := model.SplitRepo(repo)
	if !ok {
		return nil, forge.Refuse("The repository must be written owner/name.")
	}

	if token == "" {
		return nil, forge.Refuse("The forgejo forge needs a token.")
	}

	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}

	return &Forge{repo: repo, owner: owner, name: name, root: "https://" + parsed.Host, token: token, client: client}, nil
}

// CloneURL is the HTTPS address of the repository.
func (f *Forge) CloneURL() string { return f.root + "/" + f.repo + ".git" }

// reply is one answer of the instance: its headers and its body.
type reply struct {
	header http.Header
	body   []byte
}

// statusError is an answer with a status outside 200 to 299. Detail is the start of the body.
type statusError struct {
	method string
	path   string
	status int
	detail string
}

func (e *statusError) Error() string {
	text := e.method + " " + e.path + " answered " + strconv.Itoa(e.status)
	if e.detail != "" {
		text += ": " + e.detail
	}

	return text
}

// answered reports whether err is an answer of the instance with the status.
func answered(err error, status int) bool {
	var bad *statusError

	return errors.As(err, &bad) && bad.status == status
}

// call sends one request with the token of the forge. A body is sent as JSON. A status outside 200 to 299 is a *statusError.
func (f *Forge) call(ctx context.Context, method, path string, query url.Values, in any) (reply, error) {
	body, err := encodeBody(method, path, in)
	if err != nil {
		return reply{}, err
	}

	request, err := f.request(ctx, method, path, query, body)
	if err != nil {
		return reply{}, err
	}

	if in != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	return f.send(request, method, path)
}

// request builds a request that carries the token of the forge.
func (f *Forge) request(ctx context.Context, method, path string, query url.Values, body io.Reader) (*http.Request, error) {
	address := f.root + "/api/v1/" + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}

	request, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, fmt.Errorf("cannot build the request %s %s: %w", method, path, err)
	}

	request.Header.Set("Authorization", "token "+f.token)
	request.Header.Set("Accept", "application/json")

	return request, nil
}

// encodeBody returns the JSON body of a request, or an empty body when there is none.
func encodeBody(method, path string, in any) (io.Reader, error) {
	if in == nil {
		return http.NoBody, nil
	}

	data, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the body of %s %s: %w", method, path, err)
	}

	return bytes.NewReader(data), nil
}

// send runs the request and reads the whole answer.
func (f *Forge) send(request *http.Request, method, path string) (reply, error) {
	response, err := f.client.Do(request)
	if err != nil {
		return reply{}, fmt.Errorf("cannot send %s %s: %w", method, path, err)
	}

	data, err := io.ReadAll(response.Body)
	err = errors.Join(err, response.Body.Close())
	if err != nil {
		return reply{}, fmt.Errorf("cannot read the answer of %s %s: %w", method, path, err)
	}

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return reply{}, &statusError{method: method, path: path, status: response.StatusCode, detail: model.FirstRunes(strings.TrimSpace(string(data)), maxDetail)}
	}

	return reply{header: response.Header, body: data}, nil
}

// repoPath is the path of a resource of the repository.
func (f *Forge) repoPath(rest string) string {
	return "repos/" + f.owner + "/" + f.name + "/" + rest
}

// escapePath escapes each part of a branch or file name and keeps the slashes between them.
func escapePath(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}

	return strings.Join(parts, "/")
}

// getJSON reads one resource into out, a named type. what names the read in a refusal.
func getJSON[T any](ctx context.Context, f *Forge, path string, query url.Values, what string, out *T) error {
	answer, err := f.call(ctx, methodGet, path, query, nil)
	if err != nil {
		return forge.Refusal("cannot read "+what, err)
	}

	return decodeAnswer(answer, what, out)
}

// decodeAnswer decodes the body of an answer once, into a named type.
func decodeAnswer[T any](answer reply, what string, out *T) error {
	value, err := model.Decode[T](what, string(answer.body))
	if err != nil {
		return forge.Refusal("cannot read "+what, err)
	}

	*out = value

	return nil
}

// pageQuery is the query with the page and the page size added.
func pageQuery(query url.Values, page int) url.Values {
	asked := url.Values{}
	for key, values := range query {
		asked[key] = values
	}

	asked.Set("page", strconv.Itoa(page))
	asked.Set("limit", strconv.Itoa(pageSize))

	return asked
}

// getPages reads every page of a list. A list of more than maxPages pages is refused, never cut.
func getPages[T any](ctx context.Context, f *Forge, path string, query url.Values, what string) ([]T, error) {
	var all []T

	for page := 1; page <= maxPages; page++ {
		var rows []T
		if err := getJSON(ctx, f, path, pageQuery(query, page), what, &rows); err != nil {
			return nil, err
		}

		all = append(all, rows...)

		if len(rows) < pageSize {
			return all, nil
		}
	}

	return nil, forge.Refusal("cannot read "+what, model.ErrMorePages)
}

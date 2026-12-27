//go:build forgejolive

package forgejo

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

// The accounts of the live instance. The acceptance script makes them with the command line of the instance and one token for each.
const (
	liveOwner    = "fo-owner"
	liveWriter   = "fo-writer"
	liveReviewer = "fo-reviewer"
	liveOutsider = "fo-outsider"
)

// liveHost is a real Forgejo that the acceptance script started. The seed reaches it through the raw REST API and git, never through the adapter,
// so a bug of the adapter cannot hide in the seed.
type liveHost struct {
	address string
	host    string
	ca      string
	client  *http.Client
	tokens  map[string]string
}

// liveInstance reads the instance from the environment: its address, the certificate that it serves and the folder that holds one token file for each account.
func liveInstance(t *testing.T) *liveHost {
	t.Helper()

	address, ca, folder := os.Getenv("BEEHEST_FORGEJO_URL"), os.Getenv("BEEHEST_FORGEJO_CA"), os.Getenv("BEEHEST_FORGEJO_TOKENS")
	if address == "" || ca == "" || folder == "" {
		t.Fatal("set BEEHEST_FORGEJO_URL, BEEHEST_FORGEJO_CA and BEEHEST_FORGEJO_TOKENS to run the live layer")
	}

	parsed, err := url.Parse(address)
	require.NoError(t, err)

	pem, err := os.ReadFile(ca)
	require.NoError(t, err)

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(pem), "the certificate holds no pem block")

	in := &liveHost{
		address: strings.TrimRight(address, "/"), host: strings.ToLower(parsed.Host), ca: ca, tokens: map[string]string{},
		client: &http.Client{Timeout: time.Minute, Transport: loudTransport{&http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}},
	}

	for _, who := range []string{liveOwner, liveWriter, liveReviewer, liveOutsider} {
		raw, err := os.ReadFile(filepath.Join(folder, who))
		require.NoError(t, err)

		in.tokens[who] = strings.TrimSpace(string(raw))
	}

	return in
}

// loudTransport prints each answer of 400 or more to the error output with the start of its body. The adapter keeps the answer out of its messages,
// so this is where the log of a live run shows why the instance refused a call.
type loudTransport struct{ next http.RoundTripper }

func (l loudTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := l.next.RoundTrip(request)
	if err != nil || response.StatusCode < http.StatusBadRequest {
		return response, err
	}

	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	response.Body = io.NopCloser(bytes.NewReader(data))

	fmt.Fprintf(os.Stderr, "LIVE-REFUSED %s %s -> %d %.300s\n", request.Method, request.URL.RequestURI(), response.StatusCode, data)

	return response, err
}

// call sends one request as an account and returns the status and the body.
func (in *liveHost) call(t *testing.T, who, method, path string, body any) (int, []byte) {
	t.Helper()

	var reader io.Reader

	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)

		reader = bytes.NewReader(raw)
	}

	request, err := http.NewRequestWithContext(context.Background(), method, in.address+"/api/v1"+path, reader)
	require.NoError(t, err)

	request.Header.Set("Authorization", "token "+in.tokens[who])
	request.Header.Set("Content-Type", "application/json")

	response, err := in.client.Do(request)
	require.NoError(t, err)

	defer func() { require.NoError(t, response.Body.Close()) }()

	raw, err := io.ReadAll(response.Body)
	require.NoError(t, err)

	return response.StatusCode, raw
}

// must sends a request that has to succeed and returns the body.
func (in *liveHost) must(t *testing.T, who, method, path string, body any) []byte {
	t.Helper()

	status, raw := in.call(t, who, method, path, body)
	require.Less(t, status, 300, "%s %s as %s answered %d: %s", method, path, who, status, raw)

	return raw
}

// numberOf reads the number or the id of an answer.
func numberOf(t *testing.T, raw []byte, key string) int {
	t.Helper()

	var found map[string]any

	require.NoError(t, json.Unmarshal(raw, &found))

	value, ok := found[key].(float64)
	require.True(t, ok, "no %s in %s", key, raw)

	return int(value)
}

// forgeOf is the adapter of a repository for the token of an account.
func (in *liveHost) forgeOf(t *testing.T, repo, who string) *Forge {
	t.Helper()

	made, err := New(in.address, repo, in.tokens[who], in.client)
	require.NoError(t, err)

	return made
}

// world is one seeded repository: its name, the local clone that the writer pushes from, and the Fixture that describes it.
type world struct {
	in    *liveHost
	repo  string
	clone *clone
	fx    forgetest.Fixture

	// other and plain are the numbers of the second pull request, on the base dev, and of the pull request that closes nothing.
	other, plain int
}

// rawUser, rawRef and rawLabel are the parts of a pull request that the seed reads from the raw answer.
type (
	rawUser struct {
		Login string `json:"login"`
	}
	rawRef struct {
		Ref string `json:"ref"`
	}
	rawLabel struct {
		Name string `json:"name"`
	}
)

// rawPull is one pull request as the instance prints it in a list.
type rawPull struct {
	Number int        `json:"number"`
	Title  string     `json:"title"`
	Draft  bool       `json:"draft"`
	User   rawUser    `json:"user"`
	Head   rawRef     `json:"head"`
	Base   rawRef     `json:"base"`
	Labels []rawLabel `json:"labels"`
}

var seeds atomic.Int64

// seed makes a new repository that holds the pull requests that the shared suite expects, and returns what it made. Every call makes its own repository,
// because the suite writes: it merges and retargets the pull request.
func seed(t *testing.T) *world {
	t.Helper()

	in := liveInstance(t)
	name := fmt.Sprintf("w%s%d", strconv.FormatInt(time.Now().UnixNano(), 36), seeds.Add(1))
	w := &world{in: in, repo: liveOwner + "/" + name}

	in.must(t, liveOwner, http.MethodPost, "/user/repos", map[string]any{"name": name, "auto_init": true, "default_branch": "main", "readme": "Default"})

	for _, who := range []string{liveWriter, liveReviewer} {
		in.must(t, liveOwner, http.MethodPut, "/repos/"+w.repo+"/collaborators/"+who, map[string]any{"permission": "write"})
	}

	issue := numberOf(t, in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/issues", map[string]any{"title": "open issue"}), "number")
	closed := numberOf(t, in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/issues", map[string]any{"title": "closed issue"}), "number")
	in.must(t, liveOwner, http.MethodPatch, fmt.Sprintf("/repos/%s/issues/%d", w.repo, closed), map[string]any{"state": "closed"})

	w.clone = cloneOf(t, in, w.repo, liveWriter)
	tip := w.clone.pushBranch(t, "feature", "main", map[string]string{"a.txt": "a\n", "b.txt": "b\n"}, map[string]string{"c.txt": "c\n"})
	w.clone.pushBranch(t, "plain", "main", map[string]string{"d.txt": "d\n"})
	w.clone.pushBranch(t, "other", "main", map[string]string{"e.txt": "e\n"})
	in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/branches", map[string]any{"new_branch_name": "dev", "old_ref_name": "main"})

	label := numberOf(t, in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/labels", map[string]any{"name": "hold", "color": "#00aabb"}), "id")
	body := fmt.Sprintf("Closes #%d", issue)
	title := "Add the adapters"
	pull := numberOf(t, in.must(t, liveWriter, http.MethodPost, "/repos/"+w.repo+"/pulls", map[string]any{
		"head": "feature", "base": "main", "title": "WIP: " + title, "body": body, "labels": []int{label}, "assignees": []string{liveOwner},
	}), "number")

	w.other = numberOf(t, in.must(t, liveWriter, http.MethodPost, "/repos/"+w.repo+"/pulls", map[string]any{"head": "other", "base": "dev", "title": "WIP: Other work"}), "number")
	w.plain = numberOf(t, in.must(t, liveWriter, http.MethodPost, "/repos/"+w.repo+"/pulls", map[string]any{"head": "plain", "base": "main", "title": "Plain"}), "number")

	path := fmt.Sprintf("/repos/%s/pulls/%d", w.repo, pull)
	in.must(t, liveWriter, http.MethodPost, path+"/requested_reviewers", map[string]any{"reviewers": []string{liveOwner}})
	in.must(t, liveOwner, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", w.repo, pull), map[string]any{"body": forgetest.SevenComment})
	in.must(t, liveReviewer, http.MethodPost, path+"/reviews", map[string]any{
		"event": "APPROVED", "body": "", "comments": []map[string]any{{"path": "a.txt", "body": forgetest.SevenInline, "new_position": 1}},
	})
	in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/statuses/"+tip, map[string]any{"state": "success", "context": "build"})

	w.fx = forgetest.Fixture{
		Pull: pull, Title: "WIP: " + title, Body: body, Author: liveWriter, Assignee: liveOwner, Asked: liveOwner, Label: "hold",
		State: "OPEN", Base: "main", Branch: "feature", Tip: tip, Draft: true, Hold: "hold", Issue: issue, ClosedIssue: closed,
		Commits: 2, Files: 3, Comment: forgetest.SevenComment, Inline: forgetest.SevenInline, Check: "build", Run: in.address + "/" + w.repo + "/actions/runs/1",
		DefaultBranch: "main", GoneBranch: "gone", NewBranch: "next", SearchUser: liveWriter, SearchSince: "2020-01-01",
		NoClosing: w.plain, Open: w.openPulls(t), EmptyBase: "empty", CIWrite: model.CIWriteNo,
		Reviewed: []string{liveReviewer}, Approver: liveReviewer,
	}
	w.fx.Closing = model.ClosingRefs{BaseBranch: "main", DefaultBranch: "main", Issues: []int{issue}, Elsewhere: []model.IssueRef{}}

	return w
}

// openPulls is the list of the open pull requests as the instance prints it, in its order, as the typed list read must give it.
func (w *world) openPulls(t *testing.T) []model.OpenPull {
	t.Helper()

	var rows []rawPull

	require.NoError(t, json.Unmarshal(w.in.must(t, liveOwner, http.MethodGet, "/repos/"+w.repo+"/pulls?state=open&limit=50", nil), &rows))

	var open []model.OpenPull

	for _, row := range rows {
		one := model.OpenPull{Number: row.Number, Branch: row.Head.Ref, Base: row.Base.Ref, Author: row.User.Login, Draft: row.Draft, Title: row.Title, CrossRepository: new(bool)}

		for _, label := range row.Labels {
			one.Labels = append(one.Labels, label.Name)
		}

		if row.User.Login == liveOwner {
			one.Association = model.AssociationOwner
		}

		open = append(open, one)
	}

	require.Len(t, open, 3)

	return open
}

// factory is the FixtureFactory of the live layer. A broken forge holds a token that the instance does not know, so every call is refused.
// The Actions of the instance are off, so no run exists: the wrapper answers the one read that needs a run, and the unit layer covers that read.
func factory(t *testing.T, broken bool) (forge.Forge, forgetest.Fixture) {
	t.Helper()

	if broken {
		in := liveInstance(t)

		made, err := New(in.address, liveOwner+"/none", "not-a-token", in.client)
		require.NoError(t, err)

		return made, forgetest.Fixture{}
	}

	w := seed(t)

	return forgeWithoutRuns{w.in.forgeOf(t, w.repo, liveWriter)}, w.fx
}

// forgeWithoutRuns is the adapter on an instance that has no Actions runner, so no run can be seeded for the read of the start of a check.
type forgeWithoutRuns struct{ *Forge }

// CheckNotStarted answers false: a check that no run backs has started, or never will.
func (forgeWithoutRuns) CheckNotStarted(context.Context, string) (bool, error) { return false, nil }

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgejo"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// forgejoAPI is the root of the repository on the fake instance.
const forgejoAPI = "/api/v1/repos/o/r/"

// fakeInstance is a fake Forgejo instance with one pull request, number 5 on the branch "item". It keeps the title and the merge that the calls make.
type fakeInstance struct {
	mu     sync.Mutex
	title  string
	merged bool
	// author is the account of the commit. An empty login is an address with no account.
	author string
	// editStatus is the status of the call that changes the title.
	editStatus int
	writes     []string
}

func (l *fakeInstance) pull() map[string]any {
	state := "open"
	if l.merged {
		state = "closed"
	}

	return map[string]any{
		"number": number, "title": l.title, "body": "text", "state": state, "merged": l.merged, "mergeable": true,
		"draft": strings.HasPrefix(l.title, "WIP: "), "changed_files": 1, "user": map[string]any{"login": "dev"},
		"assignees": []any{}, "labels": []any{}, "requested_reviewers": []any{},
		"head": map[string]any{"ref": "item", "sha": gated, "repo_id": 1}, "base": map[string]any{"ref": "integration", "sha": moved, "repo_id": 1},
	}
}

// commits are the commits of the pull request, as the instance prints them.
func (l *fakeInstance) commits() []any {
	var account any
	if l.author != "" {
		account = map[string]any{"login": l.author}
	}

	signature := map[string]any{"email": "dev@x", "date": "2026-01-01T00:00:00Z"}

	return []any{map[string]any{
		"sha": gated, "author": account, "committer": account,
		"commit": map[string]any{"message": "fix: one", "author": signature, "committer": signature},
	}}
}

// read is the answer of a read, by its path under the repository. A path that is not here is a 404.
func (l *fakeInstance) read(path string) (any, bool) {
	reads := map[string]any{
		"pulls": []any{l.pull()}, "pulls/5": l.pull(), "pulls/5/commits": l.commits(), "pulls/5/reviews": []any{},
		"pulls/5/files":                       []any{map[string]any{"filename": "a.go"}},
		"commits/" + gated + "/status":        map[string]any{"statuses": []any{map[string]any{"context": "ci", "status": "success"}}},
		"branches/integration":                map[string]any{"commit": map[string]any{"id": moved}},
		"compare/" + gated + "...integration": map[string]any{"total_commits": 1},
		"compare/integration..." + gated:      map[string]any{"total_commits": 0},
	}

	found, known := reads[path]

	return found, known
}

func (l *fakeInstance) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Total-Count", "1")

	path := strings.TrimPrefix(r.URL.Path, forgejoAPI)
	answer, known := l.read(path)

	switch {
	case r.URL.Path == "/api/v1/repos/o/r":
		answer = map[string]any{"default_branch": "main", "has_actions": false}
	case r.URL.Path == "/api/v1/user":
		answer = map[string]any{"login": "writer"}
	case r.Method == http.MethodPatch:
		l.edit(w, r)

		return
	case r.Method == http.MethodPost && path == "pulls/5/merge":
		l.merged = true
		l.writes = append(l.writes, "merge")
		answer = map[string]any{}
	case !known:
		http.NotFound(w, r)

		return
	}

	if err := json.NewEncoder(w).Encode(answer); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// edit changes the title when the instance allows it.
func (l *fakeInstance) edit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	if l.editStatus != http.StatusOK {
		http.Error(w, `{"message": "no"}`, l.editStatus)

		return
	}

	l.title = body.Title
	l.writes = append(l.writes, "title "+body.Title)

	if _, err := w.Write([]byte(`{}`)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// landingPulls returns the pulls of a project whose forge is the real adapter of Forgejo over the fake instance.
func landingPulls(t *testing.T, instance *fakeInstance) pulls {
	t.Helper()

	server := httptest.NewTLSServer(instance)
	t.Cleanup(server.Close)

	built, err := forgejo.New(server.URL, "o/r", "tok", server.Client())
	require.NoError(t, err)

	p, _, _ := shipping(t, nil)
	p.forge = func(model.Project) (forge.Forge, error) { return built, nil }

	return p
}

func TestForgejo_AHandOverRunsTheGuardsAndMarksThePullRequestReady(t *testing.T) {
	t.Parallel()

	instance := &fakeInstance{title: "WIP: One", author: "dev", editStatus: http.StatusOK}
	_, _, settings := shipping(t, nil)

	result, err := landingPulls(t, instance).HandOver(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"title One"}, instance.writes)
}

func TestForgejo_AMergeRunsTheGuardsAndMergesThePullRequest(t *testing.T) {
	t.Parallel()

	instance := &fakeInstance{title: "One", author: "dev", editStatus: http.StatusOK}
	_, _, settings := shipping(t, nil)

	result, err := landingPulls(t, instance).Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Equal(t, []string{"merge"}, instance.writes)
}

func TestForgejo_ACommitWithNoAccountRefusesTheHandOverAndTheMerge(t *testing.T) {
	t.Parallel()

	instance := &fakeInstance{title: "WIP: One", editStatus: http.StatusOK}
	p := landingPulls(t, instance)
	_, _, settings := shipping(t, nil)

	handed, err := p.HandOver(t.Context(), "p", "item", gated, settings)
	require.NoError(t, err)

	merged, err := p.Merge(t.Context(), "p", "item", gated, settings)
	require.NoError(t, err)

	for _, result := range []merge.Result{handed, merged} {
		assert.Equal(t, merge.Refused, result.Stop)
		assert.Equal(t, merge.Plain, result.Reason)
		assert.Contains(t, strings.Join(result.Refusal, "\n"), "no linked account")
	}

	assert.Empty(t, instance.writes)
}

func TestForgejo_AReadyMarkWithNoPermissionIsPlainAndAServerErrorIsTransient(t *testing.T) {
	t.Parallel()

	for status, want := range map[int]merge.Reason{http.StatusForbidden: merge.Plain, http.StatusBadGateway: merge.Transient} {
		instance := &fakeInstance{title: "WIP: One", author: "dev", editStatus: status}
		_, _, settings := shipping(t, nil)

		result, err := landingPulls(t, instance).HandOver(t.Context(), "p", "item", gated, settings)

		require.NoError(t, err)
		assert.Equal(t, merge.Refused, result.Stop)
		assert.Equal(t, want, result.Reason, "status %d", status)
		assert.Contains(t, strings.Join(result.Refusal, "\n"), "cannot mark #5 ready")
	}
}

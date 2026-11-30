package forgejo

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func fileList(t *testing.T, text string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "files.txt")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))

	return path
}

func fileRows(names ...string) []obj {
	rows := []obj{}
	for _, name := range names {
		rows = append(rows, obj{"filename": name})
	}

	return rows
}

// overlapRoutes: pull 5 changes a.go and b.go. Pull 6 shares b.go. Pull 7 shares nothing. Pull 8 is too big. Main touched a.go.
func overlapRoutes() map[string]http.HandlerFunc {
	big := make([]string, bigPullRequest)
	for i := range big {
		big[i] = "f" + strconv.Itoa(i)
	}

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls"] = jsonOf([]obj{pullObj(5, "Mine", "", "ann", "m", "main"), pullObj(6, "Sharer", "", "bob", "s", "main"), pullObj(7, "Apart", "", "cat", "a", "main"), pullObj(8, "Huge", "", "dan", "h", "main")})
	routes["GET "+apiRoot+"pulls/5/files"] = jsonOf(fileRows("b.go", "a.go"))
	routes["GET "+apiRoot+"pulls/6/files"] = jsonOf(fileRows("b.go", "z.go"))
	routes["GET "+apiRoot+"pulls/7/files"] = jsonOf(fileRows("y.go"))
	routes["GET "+apiRoot+"pulls/8/files"] = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "1":
			jsonOf(fileRows(big[:pageSize]...))(w, r)
		case "2":
			jsonOf(fileRows(big[pageSize:]...))(w, r)
		default:
			jsonOf(fileRows())(w, r)
		}
	}
	routes["GET "+apiRoot+"pulls/9/files"] = jsonOf(fileRows())
	routes["GET "+apiRoot+"pulls/5/commits"] = jsonOf([]obj{{"parents": []obj{{"sha": testOther}}, "commit": obj{"message": "m", "committer": obj{"date": "2026-01-01T00:00:00Z"}}}})
	routes["GET "+apiRoot+"git/commits/"+testOther] = jsonOf(obj{"commit": obj{"committer": obj{"date": "2025-12-30T00:00:00Z"}}})
	routes["GET "+apiRoot+"commits"] = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("path") == "a.go" {
			jsonOf([]obj{{"sha": testTip, "commit": obj{"message": "Touch a\n\nlong"}}})(w, r)

			return
		}

		jsonOf([]obj{})(w, r)
	}

	return routes
}

func TestOverlap_OfAPullRequestFindsOpenPullsAndBaseCommits(t *testing.T) {
	t.Parallel()

	_, f := serve(t, overlapRoutes())

	got, err := f.Overlap(t.Context(), model.OverlapRequest{PR: "5", Base: "main"})
	require.NoError(t, err)
	assert.Equal(t, 3, got.Found)
	assert.Equal(t, []string{
		"OPEN PR #6 by bob shares: b.go (Sharer)",
		"UNCHECKED PR #8 by dan has 100 or more files; compare it by hand (Huge)",
		"ON main since 2025-12-30T00:00:00Z, a.go: " + testTip[:9] + " Touch a",
		"overlap: 3 finding(s) over 2 file(s)",
	}, got.Lines)
}

func TestOverlap_OfAFileListStartsAWeekBack(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, overlapRoutes())

	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

	got, err := f.Overlap(t.Context(), model.OverlapRequest{Files: fileList(t, "z.go\n\nb.go\nb.go\n"), Base: "main", Now: now})
	require.NoError(t, err)
	assert.Equal(t, 3, got.Found, "pulls 5 and 6 share b.go, pull 8 is too big")
	assert.Contains(t, inst.last(t).query, "since=2026-01-08T12%3A00%3A00Z")

	got, err = f.Overlap(t.Context(), model.OverlapRequest{Files: fileList(t, "a.go\n"), Base: "main", Since: "2026-01-01T00:00:00Z"})
	require.NoError(t, err)
	assert.Contains(t, got.Lines[len(got.Lines)-2], "since 2026-01-01T00:00:00Z")
}

func TestOverlap_RefusesARequestThatProvesNothing(t *testing.T) {
	t.Parallel()

	_, f := serve(t, overlapRoutes())

	for _, one := range []struct {
		what string
		req  model.OverlapRequest
	}{
		{"two branches", model.OverlapRequest{PR: "5", Base: "main", Integration: "dev"}},
		{"nothing to compare", model.OverlapRequest{}},
		{"not digits", model.OverlapRequest{PR: "5x"}},
		{"no file list", model.OverlapRequest{Files: filepath.Join(t.TempDir(), "none")}},
		{"an empty list", model.OverlapRequest{Files: fileList(t, "\n")}},
		{"a pull request with no files", model.OverlapRequest{PR: "9"}},
	} {
		_, err := f.Overlap(t.Context(), one.req)
		require.Error(t, err, one.what)
	}
}

func TestOverlap_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	for _, drop := range []string{"pulls/5/files", "pulls/5/commits", "git/commits/" + testOther, "pulls", "pulls/6/files", "commits"} {
		routes := overlapRoutes()
		delete(routes, "GET "+apiRoot+drop)
		_, f := serve(t, routes)

		_, err := f.Overlap(t.Context(), model.OverlapRequest{PR: "5", Base: "main"})
		require.Error(t, err, drop)
	}

	routes := overlapRoutes()
	routes["GET "+apiRoot+"pulls/5/commits"] = jsonOf([]obj{{"parents": []obj{}}})
	_, f := serve(t, routes)

	_, err := f.Overlap(t.Context(), model.OverlapRequest{PR: "5", Base: "main"})
	require.ErrorContains(t, err, "no commit with a parent")

	routes = overlapRoutes()
	routes["GET "+apiRoot+"pulls/5/commits"] = jsonOf([]obj{})
	_, f = serve(t, routes)

	_, err = f.Overlap(t.Context(), model.OverlapRequest{PR: "5", Base: "main"})
	require.ErrorContains(t, err, "no commit with a parent")
}

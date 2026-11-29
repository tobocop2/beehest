package forgejo

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func closingRoutes(body string) map[string]http.HandlerFunc {
	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5"] = jsonOf(pullObj(5, "T", body, "ann", "h", "main"))
	routes["GET "+apiRoot+"pulls/5/commits"] = jsonOf([]obj{{"commit": obj{"message": "Fixes #8\n\nCloses Other/Repo#2"}}})
	routes["GET /api/v1/repos/owner/name"] = ok(`{"default_branch": "trunk"}`)

	return routes
}

func TestClosingRefs_ComeFromTheKeywordsOfTheBodyAndTheCommits(t *testing.T) {
	t.Parallel()

	_, f := serve(t, closingRoutes("Resolves #3 and fixes owner/name#1, closes #3. Mentions #99."))

	got, err := f.ClosingRefs(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 3, 8}, got.Issues)
	assert.Equal(t, []model.IssueRef{model.ElsewhereIssue("Other/Repo", 2)}, got.Elsewhere)
	assert.Equal(t, "main", got.BaseBranch)
	assert.Equal(t, "trunk", got.DefaultBranch)
}

func TestClosingRefs_NoKeywordGivesEmptyListsNotNil(t *testing.T) {
	t.Parallel()

	routes := closingRoutes("see #4")
	routes["GET "+apiRoot+"pulls/5/commits"] = jsonOf([]obj{})
	_, f := serve(t, routes)

	got, err := f.ClosingRefs(t.Context(), 5)
	require.NoError(t, err)
	assert.NotNil(t, got.Issues)
	assert.Empty(t, got.Issues)
	assert.NotNil(t, got.Elsewhere)
	assert.Empty(t, got.Elsewhere)
}

func TestClosingRefs_AnIssueNumberThatOverflowsIsLeftOut(t *testing.T) {
	t.Parallel()

	_, f := serve(t, closingRoutes("Fixes #99999999999999999999"))

	got, err := f.ClosingRefs(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, []int{8}, got.Issues)
}

func TestClosingRefs_RefuseWhatTheInstanceDoesNotSay(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.ClosingRefs(t.Context(), 5)
	require.Error(t, err, "no pull request")

	routes := closingRoutes("")
	routes["GET "+apiRoot+"pulls/5"] = ok(`{"number": 5}`)
	_, f = serve(t, routes)

	_, err = f.ClosingRefs(t.Context(), 5)
	require.ErrorContains(t, err, "holds no base branch")

	routes = closingRoutes("")
	delete(routes, "GET "+apiRoot+"pulls/5/commits")
	_, f = serve(t, routes)

	_, err = f.ClosingRefs(t.Context(), 5)
	require.Error(t, err, "no commits")

	routes = closingRoutes("")
	delete(routes, "GET /api/v1/repos/owner/name")
	_, f = serve(t, routes)

	_, err = f.ClosingRefs(t.Context(), 5)
	require.Error(t, err, "no default branch")
}

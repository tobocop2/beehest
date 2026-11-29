package forgejo

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// compareRoutes serves the two comparisons of testTip with main: ahead is the count of commits that main holds and the tip lacks, and behind the reverse.
func compareRoutes(ahead, behind string) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET " + apiRoot + "compare/" + testTip + "...main": ok(`{"total_commits": ` + ahead + `}`),
		"GET " + apiRoot + "compare/main..." + testTip:      ok(`{"total_commits": ` + behind + `}`),
	}
}

func TestCompare_CountsBothWays(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		ahead, behind string
		want          model.Comparison
	}{
		{"3", "0", model.Comparison{Status: "ahead", AheadBy: 3}},
		{"0", "2", model.Comparison{Status: "behind", BehindBy: 2}},
		{"0", "0", model.Comparison{Status: "identical"}},
		{"1", "4", model.Comparison{Status: "diverged", AheadBy: 1, BehindBy: 4}},
	} {
		inst, f := serve(t, compareRoutes(one.ahead, one.behind))

		got, err := f.Compare(t.Context(), testTip, "main")
		require.NoError(t, err)
		assert.Equal(t, one.want, got)
		assert.Len(t, inst.requests(), 2, "two calls")
		assert.Equal(t, "files=false&verification=false", inst.last(t).query)
	}
}

func TestCompare_RefusesAShortCommit(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)

	_, err := f.Compare(t.Context(), "abc", "main")
	require.ErrorContains(t, err, "not a full commit id")
	assert.Empty(t, inst.requests())
}

func TestCompare_AFailedOrCountlessAnswerIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.Compare(t.Context(), testTip, "main")
	require.Error(t, err)

	for _, body := range []string{`{}`, `{"total_commits": -1}`} {
		_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "compare/" + testTip + "...main": ok(body)})

		_, err = f.Compare(t.Context(), testTip, "main")
		require.ErrorContains(t, err, "holds no count of commits", body)
	}

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "compare/" + testTip + "...main": ok(`{"total_commits": 1}`)})

	_, err = f.Compare(t.Context(), testTip, "main")
	require.Error(t, err, "the second call fails")
}

func TestCommitTree_ReadsTheTreeOfACommit(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/commits/" + testTip: ok(`{"commit": {"tree": {"sha": "` + testOther + `"}}}`)})

	tree, err := f.CommitTree(t.Context(), testTip)
	require.NoError(t, err)
	assert.Equal(t, testOther, tree)
}

func TestCommitTree_RefusesAShortCommitAnEmptyTreeAndAFailedRead(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/commits/" + testTip: ok(`{"commit": {}}`)})

	_, err := f.CommitTree(t.Context(), "abc")
	require.ErrorContains(t, err, "not a full commit id")
	assert.Empty(t, inst.requests())

	_, err = f.CommitTree(t.Context(), testTip)
	require.ErrorContains(t, err, "holds no tree")

	_, err = f.CommitTree(t.Context(), testOther)
	require.ErrorContains(t, err, "cannot read the tree of commit")
}

func treeRoutes(pages ...string) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"GET " + apiRoot + "git/trees/" + testTip: func(w http.ResponseWriter, r *http.Request) {
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil || page < 1 || page > len(pages) {
			answer(http.StatusNotFound, "")(w, r)

			return
		}

		ok(pages[page-1])(w, r)
	}}
}

func TestTreeBlobs_JoinsThePagesAndSkipsFolders(t *testing.T) {
	t.Parallel()

	_, f := serve(t, treeRoutes(
		`{"truncated": true, "tree": [{"path": "a", "mode": "100644", "type": "blob", "sha": "1"}, {"path": "dir", "mode": "040000", "type": "tree", "sha": "2"}]}`,
		`{"truncated": false, "tree": [{"path": "dir/b", "mode": "100755", "type": "blob", "sha": "3"}]}`,
	))

	files, err := f.TreeBlobs(t.Context(), testTip)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "100644 1", "dir/b": "100755 3"}, files)
}

func TestTreeBlobs_ATruncatedTreeThatNeverEndsIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, treeRoutes(`{"truncated": true, "tree": []}`))

	_, err := f.TreeBlobs(t.Context(), testTip)
	require.ErrorContains(t, err, "more follow")

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/trees/" + testTip: ok(`{"truncated": true, "tree": [{"path": "a", "mode": "100644", "type": "blob", "sha": "1"}]}`)})

	_, err = f.TreeBlobs(t.Context(), testTip)
	require.ErrorIs(t, err, model.ErrMorePages)
}

func TestTreeBlobs_RefusesAShortTreeAndAFailedRead(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)

	_, err := f.TreeBlobs(t.Context(), "abc")
	require.ErrorContains(t, err, "not a full tree id")
	assert.Empty(t, inst.requests())

	_, err = f.TreeBlobs(t.Context(), testTip)
	require.ErrorContains(t, err, "cannot read the tree "+testTip)
}

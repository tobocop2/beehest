package forgejo

import (
	"net/http"
	"path/filepath"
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

// topEntries are the entries of the top folder of a tree that git made, in an order that is not the order of git. The id of that tree is gitTreeID.
// The names a-b.txt and a.txt, and the folder a, test the order of git: a folder sorts as if its name ended in a slash, so it follows a.txt.
const (
	gitTreeID  = "0c542f04b6035fd09aef61d56da49030ac2746be"
	topEntries = `{"truncated": false, "tree": [` +
		`{"path": "a", "mode": "040000", "type": "tree", "sha": "f8f7aefc2900a3d737cea9eee45729fd55761e1a"},` +
		`{"path": "run.sh", "mode": "100755", "type": "blob", "sha": "1a2485251c33a70432394c93fb89330ef214bfc9"},` +
		`{"path": "a.txt", "mode": "100644", "type": "blob", "sha": "78981922613b2afb6025042ff6bd878ac1994e85"},` +
		`{"path": "link", "mode": "120000", "type": "blob", "sha": "8d14cbf983b3fad683171c9418998d9f68340823"},` +
		`{"path": "a-b.txt", "mode": "100644", "type": "blob", "sha": "587be6b4c3f93f93c489c0111bba5596147a26cb"}]}`
)

func TestCommitTree_AndTreeBlobs(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "git/trees/" + testTip:   ok(topEntries),
		"GET " + apiRoot + "git/trees/" + gitTreeID: ok(topEntries),
	})

	tree, err := f.CommitTree(t.Context(), testTip)
	require.NoError(t, err)
	assert.Equal(t, gitTreeID, tree, "the tree id is the hash that git makes of the top entries, not an id that the instance names")
	assert.Contains(t, inst.last(t).query, "recursive=false")

	files, err := f.TreeBlobs(t.Context(), tree)
	require.NoError(t, err)
	assert.Equal(t, "100644 78981922613b2afb6025042ff6bd878ac1994e85", files["a.txt"], "the files of the tree that CommitTree returned")
	assert.NotContains(t, files, "a", "a folder is not a file")
	assert.Contains(t, inst.last(t).query, "recursive=true")
}

func TestCommitTree_ATreeWithNoEntryHasTheEmptyTreeId(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/trees/" + testTip: ok(`{"truncated": false, "tree": []}`)})

	tree, err := f.CommitTree(t.Context(), testTip)
	require.NoError(t, err)
	assert.Equal(t, "4b825dc642cb6eb9a060e54bf8d69288fbee4904", tree)
}

func TestCommitTree_RefusesAShortCommitABadEntryAFailedReadAndAFailedGit(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/trees/" + testTip: ok(`{"tree": [{"path": "a", "mode": "100644", "type": "blob", "sha": "not-an-id"}]}`)})

	_, err := f.CommitTree(t.Context(), "abc")
	require.ErrorContains(t, err, "not a full commit id")
	assert.Empty(t, inst.requests())

	_, err = f.CommitTree(t.Context(), testTip)
	require.ErrorContains(t, err, "cannot make the tree id of commit "+testTip, "git refuses an entry whose id is no object id")

	_, err = f.CommitTree(t.Context(), testOther)
	require.ErrorContains(t, err, "cannot read the tree "+testOther)

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/trees/" + testTip: ok(`{"tree": [{"path": "a", "mode": "9z", "type": "blob", "sha": "` + testOther + `"}]}`)})

	_, err = f.CommitTree(t.Context(), testTip)
	require.ErrorContains(t, err, "cannot make the tree id of commit "+testTip, "git refuses a tree whose mode is no octal number")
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

func TestCommitTree_NoTemporaryFolderOrNoGitIsAnError(t *testing.T) {
	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "git/trees/" + testTip: ok(topEntries)})

	t.Setenv("PATH", t.TempDir())

	_, err := f.CommitTree(t.Context(), testTip)
	require.ErrorContains(t, err, "git init gave exit code", "no git on the PATH")

	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone"))

	_, err = f.CommitTree(t.Context(), testTip)
	require.ErrorContains(t, err, "cannot make the tree id of commit "+testTip, "no temporary folder")
}

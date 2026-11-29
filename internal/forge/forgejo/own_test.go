package forgejo

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func ownRoutes() map[string]http.HandlerFunc {
	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls"] = jsonOf([]obj{
		pullObj(9, "Nine", "", "Ann", "n", "main"),
		pullObj(2, "Two", "", "ann", "t", "dev"),
		pullObj(4, "Four", "", "bob", "f", "main"),
	})

	for _, number := range []string{"2", "9"} {
		routes["GET "+apiRoot+"pulls/"+number+"/commits"] = jsonOf([]obj{
			{"commit": obj{"committer": obj{"date": "2026-01-01T00:00:00Z"}}},
			{"commit": obj{"committer": obj{"date": "2026-01-02T00:00:00Z"}}},
		})
		routes["GET "+apiRoot+"pulls/"+number+"/reviews"] = jsonOf([]obj{
			review(1, "carol", "REQUEST_CHANGES", "2026-01-03T00:00:00Z"),
			{"id": 2, "user": obj{"login": "dan"}, "state": "PENDING", "submitted_at": nil},
		})
		routes["GET "+apiRoot+"pulls/"+number+"/reviews/1/comments"] = jsonOf([]obj{{"user": obj{"login": "carol"}, "path": "a.go", "position": 1, "body": "x", "resolver": nil}})
		routes["GET "+apiRoot+"pulls/"+number+"/reviews/2/comments"] = jsonOf([]obj{})
	}

	return routes
}

func TestOwnPulls_ReadsTheStateOfEachOpenPullOfTheAuthor(t *testing.T) {
	t.Parallel()

	_, f := serve(t, ownRoutes())

	got, err := f.OwnPulls(t.Context(), "ANN")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []int{2, 9}, []int{got[0].Number, got[1].Number})
	assert.Equal(t, "dev", got[0].Base)
	assert.Equal(t, "2026-01-02T00:00:00Z", got[0].Push)
	assert.Equal(t, []model.ReviewStamp{{Login: "carol", SubmittedAt: "2026-01-03T00:00:00Z"}}, got[0].Reviews, "an unsent review has no stamp")
	assert.Equal(t, []model.ChangeRequest{{Login: "carol", Commit: testTip}}, got[0].ChangeRequests)
	assert.True(t, got[0].ChangesKnown)
	assert.True(t, got[0].ThreadsKnown)
	assert.Equal(t, 1, got[0].OpenThreads)
}

func TestOwnPulls_APullWithNoCommitHasNoPush(t *testing.T) {
	t.Parallel()

	routes := ownRoutes()
	routes["GET "+apiRoot+"pulls/2/commits"] = jsonOf([]obj{})
	_, f := serve(t, routes)

	got, err := f.OwnPulls(t.Context(), "ann")
	require.NoError(t, err)
	assert.Empty(t, got[0].Push)
}

func TestOwnPulls_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.OwnPulls(t.Context(), "ann")
	require.Error(t, err, "the list")

	for _, drop := range []string{"pulls/2/commits", "pulls/2/reviews", "pulls/2/reviews/1/comments"} {
		routes := ownRoutes()
		delete(routes, "GET "+apiRoot+drop)
		_, f = serve(t, routes)

		_, err = f.OwnPulls(t.Context(), "ann")
		require.Error(t, err, drop)
	}
}

func TestSearch_ADateAloneIsSentAsATimeInUTC(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues": ok(`[]`)})

	_, err := f.Search(t.Context(), model.SearchRequest{Kind: model.SearchPulls, Involves: "ann", Since: "2026-01-01", Limit: 10})
	require.NoError(t, err)
	assert.Contains(t, inst.last(t).query, "since=2026-01-01T00%3A00%3A00Z", "the instance reads a time, not a date")
}

func TestSearch_UnitesWhatTheAccountCreatedHoldsAndIsMentionedIn(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues": func(w http.ResponseWriter, r *http.Request) {
		rows := map[string][]obj{"created_by": {{"number": 3}, {"number": 1}}, "assigned_by": {{"number": 3}}, "mentioned_by": {{"number": 2}}}

		for filter, found := range rows {
			if r.URL.Query().Get(filter) == "ann" {
				jsonOf(found)(w, r)

				return
			}
		}
	}})

	got, err := f.Search(t.Context(), model.SearchRequest{Kind: model.SearchPulls, Involves: "ann", Since: "2026-01-01T00:00:00Z", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 3}, got)
	assert.Contains(t, inst.last(t).query, "since=")
	assert.Contains(t, inst.last(t).query, "type=pulls")

	_, err = f.Search(t.Context(), model.SearchRequest{Kind: model.SearchIssues, Involves: "ann", Limit: 10})
	require.NoError(t, err)
	assert.Contains(t, inst.last(t).query, "type=issues")
	assert.NotContains(t, inst.last(t).query, "since=")
}

func TestSearch_AListAtTheLimitIsRefusedAndAFailureIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues": jsonOf([]obj{{"number": 1}, {"number": 2}})})

	_, err := f.Search(t.Context(), model.SearchRequest{Involves: "ann", Limit: 2})
	require.ErrorContains(t, err, "Raise the limit")

	_, f = serve(t, nil)

	_, err = f.Search(t.Context(), model.SearchRequest{Involves: "ann", Limit: 2})
	require.Error(t, err)
}

func TestPullFiles_AreSortedWithoutRepeats(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5/files": jsonOf([]obj{{"filename": "b.go"}, {"filename": "a.go"}, {"filename": "b.go"}})})

	got, err := f.pullFiles(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.go", "b.go"}, got)

	_, err = f.pullFiles(t.Context(), 6)
	require.Error(t, err)
}

package forgejo

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func review(id int, login, state, at string) obj {
	return obj{"id": id, "user": obj{"login": login}, "body": "b" + strconv.Itoa(id), "state": state, "submitted_at": at, "commit_id": testTip}
}

func reviewServer(t *testing.T, reviews []obj, comments map[string][]obj) *Forge {
	t.Helper()

	routes := map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5/reviews": jsonOf(reviews)}
	for id, rows := range comments {
		routes["GET "+apiRoot+"pulls/5/reviews/"+id+"/comments"] = jsonOf(rows)
	}

	_, f := serve(t, routes)

	return f
}

func TestReviews_MapsRequestChangesState(t *testing.T) {
	t.Parallel()

	dismissed := review(4, "dan", "REQUEST_CHANGES", "2026-01-04T00:00:00Z")
	dismissed["dismissed"] = true
	f := reviewServer(t, []obj{
		review(1, "ann", "APPROVED", "2026-01-01T00:00:00Z"),
		review(2, "bob", "REQUEST_CHANGES", "2026-01-02T00:00:00Z"),
		review(3, "cat", "COMMENT", "2026-01-03T00:00:00Z"),
		dismissed,
	}, nil)

	got, err := f.Reviews(t.Context(), 5)
	require.NoError(t, err)

	states := []model.ReviewState{}
	for _, one := range got {
		states = append(states, one.State)
	}

	assert.Equal(t, []model.ReviewState{model.ReviewApproved, model.ReviewChangesRequested, model.ReviewCommented, model.ReviewDismissed}, states)
	assert.Equal(t, "b1", model.Deref(got[0].Body))

	_, f = serve(t, nil)

	_, err = f.Reviews(t.Context(), 5)
	require.Error(t, err)
}

func TestReviews_AnApprovingReviewCarriesTheAssociationOfItsReviewerAndNoOtherReviewDoes(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "pulls/5/reviews": jsonOf([]obj{
			review(1, "Owner", "APPROVED", "2026-01-01T00:00:00Z"),
			review(2, "mem", "APPROVED", "2026-01-02T00:00:00Z"),
			review(3, "col", "APPROVED", "2026-01-03T00:00:00Z"),
			review(4, "nobody", "APPROVED", "2026-01-04T00:00:00Z"),
			review(5, "mem", "APPROVED", "2026-01-05T00:00:00Z"),
			review(6, "col", "COMMENT", "2026-01-06T00:00:00Z"),
		}),
		"GET /api/v1/orgs/owner/members/mem":   answer(http.StatusNoContent, ``),
		"GET " + apiRoot + "collaborators/col": answer(http.StatusNoContent, ``),
	})

	got, err := f.Reviews(t.Context(), 5)
	require.NoError(t, err)

	standing := []model.Association{}
	for _, one := range got {
		standing = append(standing, one.AuthorAssociation)
	}

	assert.Equal(t, []model.Association{
		model.AssociationOwner, model.AssociationMember, model.AssociationCollaborator, model.AssociationNone, model.AssociationMember, "",
	}, standing, "a comment of a collaborator carries no association")

	asked := 0

	for _, one := range inst.requests() {
		if one.path == "/api/v1/orgs/owner/members/mem" {
			asked++
		}
	}

	assert.Equal(t, 1, asked, "a reviewer that approved twice is asked once")
}

func TestReviews_AFailedReadOfTheAssociationIsAnErrorAndNeverNone(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "pulls/5/reviews":  jsonOf([]obj{review(1, "boom", "APPROVED", "2026-01-01T00:00:00Z")}),
		"GET /api/v1/orgs/owner/members/boom": answer(http.StatusInternalServerError, `{}`),
	})

	_, err := f.Reviews(t.Context(), 5)

	require.Error(t, err)
}

func TestOpenChangeRequests_LatestReviewOfEachUser(t *testing.T) {
	t.Parallel()

	dismissed := review(5, "eve", "REQUEST_CHANGES", "2026-01-05T00:00:00Z")
	dismissed["dismissed"] = true
	f := reviewServer(t, []obj{
		review(1, "bob", "REQUEST_CHANGES", "2026-01-01T00:00:00Z"),
		review(2, "ann", "REQUEST_CHANGES", "2026-01-02T00:00:00Z"),
		review(3, "ann", "APPROVED", "2026-01-03T00:00:00Z"),
		review(4, "bob", "COMMENT", "2026-01-04T00:00:00Z"),
		dismissed,
		review(6, "zed", "REQUEST_CHANGES", "2026-01-06T00:00:00Z"),
	}, nil)

	got, err := f.OpenChangeRequests(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, []model.ChangeRequest{{Login: "bob", Commit: testTip}, {Login: "zed", Commit: testTip}}, got, "a later approval clears a request, a comment does not, a dismissed request is dropped")

	_, f = serve(t, nil)

	_, err = f.OpenChangeRequests(t.Context(), 5)
	require.Error(t, err)
}

func TestReviewComments_ComeFromEachReview(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "2026-01-01T00:00:00Z"), review(2, "bob", "COMMENT", "2026-01-02T00:00:00Z")}, map[string][]obj{
		"1": {{"user": obj{"login": "ann"}, "path": "a.go", "position": 3, "body": "x", "created_at": "t1", "resolver": nil}},
		"2": {},
	})

	got, err := f.ReviewComments(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "a.go", got[0].Path)

	_, f = serve(t, nil)

	_, err = f.ReviewComments(t.Context(), 5)
	require.Error(t, err)

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5/reviews": jsonOf([]obj{review(1, "ann", "COMMENT", "t")})})

	_, err = f.ReviewComments(t.Context(), 5)
	require.Error(t, err, "a failed read of the comments of a review is an error")
}

func TestUnresolvedThreads_AFieldMissingIsAnError(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		{"user": obj{"login": "ann"}, "path": "a.go", "position": 1, "body": "open", "html_url": "u1", "resolver": nil},
		{"user": obj{"login": "ann"}, "path": "b.go", "position": 2, "body": "done", "html_url": "u2", "resolver": obj{"login": "bob"}},
	}})

	got, err := f.UnresolvedThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "u1", got[0].First.URL)

	f = reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {{"user": obj{"login": "ann"}, "path": "a.go", "body": "x"}}})

	_, err = f.UnresolvedThreads(t.Context(), 5)
	require.ErrorContains(t, err, "does not say which comments are resolved")

	f = reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {{"user": obj{"login": "ann"}, "path": "a.go", "body": "x", "resolver": "bob"}}})

	_, err = f.UnresolvedThreads(t.Context(), 5)
	require.Error(t, err, "a resolver that is not an account")

	_, f = serve(t, nil)

	_, err = f.UnresolvedThreads(t.Context(), 5)
	require.Error(t, err)
}

func TestComments_ReadTheConversationOfAPullRequestOrAnIssue(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues/5/comments": jsonOf([]obj{{"id": 31, "user": obj{"login": "ann"}, "body": "hello", "created_at": "t"}})})

	got, err := f.Comments(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "hello", got[0].Body)
	assert.Equal(t, int64(31), got[0].ID, "the id of the comment is read from the answer")

	_, err = f.Comments(t.Context(), 6)
	require.Error(t, err)
}

func TestPRBody_ReadsTheBody(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5": jsonOf(pullObj(5, "T", "the body", "ann", "h", "main"))})

	body, err := f.PRBody(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, "the body", body)

	_, err = f.PRBody(t.Context(), 6)
	require.Error(t, err)
}

func TestExistingReview_SaysWhatWasSaid(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5/reviews"] = jsonOf([]obj{review(1, "ann", "REQUEST_CHANGES", "2026-01-01T00:00:00Z")})
	routes["GET "+apiRoot+"pulls/5/reviews/1/comments"] = jsonOf([]obj{{"user": obj{"login": "ann"}, "path": "a.go", "position": 2, "body": "inline words", "resolver": nil}})
	routes["GET "+apiRoot+"issues/5/comments"] = jsonOf([]obj{{"user": obj{"login": "bob"}, "body": "talk words", "created_at": "t"}})
	_, f := serve(t, routes)

	lines, err := f.ExistingReview(t.Context(), 5)
	require.NoError(t, err)

	joined := strings.Join(lines, "\n")

	assert.Contains(t, joined, "# existing review on #5: 1 reviews, 1 inline, 1 conversation")
	assert.Contains(t, joined, "[CHANGES_REQUESTED] ann")
	assert.Contains(t, joined, "inline words")
	assert.Contains(t, joined, "talk words")
	assert.Contains(t, joined, "# standing change requests: "+model.ChangeRequest{Login: "ann", Commit: testTip}.String())
	assert.NotContains(t, joined, "nothing has been said")
}

func TestExistingReview_NothingSaidIsSaidSo(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5/reviews"] = jsonOf([]obj{})
	routes["GET "+apiRoot+"issues/5/comments"] = jsonOf([]obj{})
	_, f := serve(t, routes)

	lines, err := f.ExistingReview(t.Context(), 5)
	require.NoError(t, err)
	assert.Contains(t, lines[1], "nothing has been said yet")
	assert.Contains(t, lines[len(lines)-1], "standing change requests: none")
}

func TestExistingReview_EachFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.ExistingReview(t.Context(), 5)
	require.Error(t, err, "no reviews")

	routes := map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5/reviews": jsonOf([]obj{review(1, "ann", "COMMENT", "t")})}
	_, f = serve(t, routes)

	_, err = f.ExistingReview(t.Context(), 5)
	require.Error(t, err, "no inline comments")

	routes = map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5/reviews": jsonOf([]obj{})}
	_, f = serve(t, routes)

	_, err = f.ExistingReview(t.Context(), 5)
	require.Error(t, err, "no conversation")
}

func statusServer(t *testing.T, statuses []obj) *Forge {
	t.Helper()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5"] = jsonOf(pullObj(5, "T", "", "ann", "h", "main"))
	routes["GET "+apiRoot+"commits/"+testTip+"/status"] = jsonOf(obj{"statuses": statuses})
	_, f := serve(t, routes)

	return f
}

func TestPRChecks_MapsStatesAndFailsWarningClosed(t *testing.T) {
	t.Parallel()

	f := statusServer(t, []obj{
		{"context": "a", "status": "success", "target_url": "u/a"},
		{"context": "b", "status": "pending", "target_url": "u/b"},
		{"context": "c", "status": "skipped"},
		{"context": "d", "status": "failure"},
		{"context": "e", "status": "warning"},
		{"context": "f", "status": "error"},
		{"context": "g", "status": "surprise"},
		{"context": "h", "status": "success", "description": "Has been skipped"},
		{"context": "i", "status": "failure", "description": "Has been skipped"},
	})

	got, err := f.PRChecks(t.Context(), 5)
	require.NoError(t, err)

	buckets := []model.CheckBucket{}
	for _, one := range got {
		buckets = append(buckets, one.Bucket)
	}

	assert.Equal(t, []model.CheckBucket{model.CheckPass, model.CheckPending, model.CheckSkipping, model.CheckFail, model.CheckFail, model.CheckFail, model.CheckFail, model.CheckSkipping, model.CheckFail}, buckets)
	assert.Equal(t, "u/a", got[0].Link)
}

func TestPRChecks_KeepsTheRawStateOfEachStatus(t *testing.T) {
	t.Parallel()

	f := statusServer(t, []obj{
		{"context": "a", "status": "success"},
		{"context": "b", "status": "failure"},
		{"context": "c", "status": "warning"},
		{"context": "d", "status": "pending"},
	})

	got, err := f.PRChecks(t.Context(), 5)
	require.NoError(t, err)

	states := []string{}
	for _, one := range got {
		states = append(states, one.State)
	}

	assert.Equal(t, []string{"success", "failure", "warning", "pending"}, states)
}

func TestPRChecks_NoStatusIsAnEmptyList(t *testing.T) {
	t.Parallel()

	got, err := statusServer(t, []obj{}).PRChecks(t.Context(), 5)
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
}

func TestPRChecks_ReadsEveryPageAndRefusesTooMany(t *testing.T) {
	t.Parallel()

	full := make([]obj, pageSize)
	for i := range full {
		full[i] = obj{"context": "c" + strconv.Itoa(i), "status": "success"}
	}

	routes := map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5": jsonOf(pullObj(5, "T", "", "ann", "h", "main"))}
	routes["GET "+apiRoot+"commits/"+testTip+"/status"] = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			jsonOf(obj{"statuses": []obj{{"context": "last", "status": "success"}}})(w, r)

			return
		}

		jsonOf(obj{"statuses": full})(w, r)
	}
	_, f := serve(t, routes)

	got, err := f.PRChecks(t.Context(), 5)
	require.NoError(t, err)
	assert.Len(t, got, pageSize+1)

	routes["GET "+apiRoot+"commits/"+testTip+"/status"] = jsonOf(obj{"statuses": full})
	_, f = serve(t, routes)

	_, err = f.PRChecks(t.Context(), 5)
	require.ErrorIs(t, err, model.ErrMorePages)
}

func TestPRChecks_RefuseAMissingHeadAndFailedReads(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5": ok(`{"number": 5}`)})

	_, err := f.PRChecks(t.Context(), 5)
	require.ErrorContains(t, err, "holds no head")

	_, f = serve(t, nil)

	_, err = f.PRChecks(t.Context(), 5)
	require.Error(t, err)

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5": jsonOf(pullObj(5, "T", "", "ann", "h", "main"))})

	_, err = f.PRChecks(t.Context(), 5)
	require.Error(t, err, "the status read fails")
}

func TestCheckNotStarted_ReadsTheRunOfTheLink(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"actions/runs/1"] = ok(`{"status": "waiting"}`)
	routes["GET "+apiRoot+"actions/runs/2"] = ok(`{"status": "queued"}`)
	routes["GET "+apiRoot+"actions/runs/3"] = ok(`{"status": "running"}`)
	_, f := serve(t, routes)

	for link, want := range map[string]bool{
		"https://x/owner/name/actions/runs/1":      true,
		"https://x/owner/name/actions/runs/2/jobs": true,
		"https://x/owner/name/actions/runs/3":      false,
	} {
		got, err := f.CheckNotStarted(t.Context(), link)
		require.NoError(t, err, link)
		assert.Equal(t, want, got, link)
	}

	_, err := f.CheckNotStarted(t.Context(), "https://x/owner/name/pulls/1")
	require.ErrorContains(t, err, "does not name a run")

	_, err = f.CheckNotStarted(t.Context(), "https://x/owner/name/actions/runs/9")
	require.Error(t, err)
}

func TestReadyMarks_ReadsTheTitleChangeEvents(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues/5/timeline": jsonOf([]obj{
		{"type": "comment", "user": obj{"login": "x"}},
		{"type": "change_title", "old_title": "WIP: a", "new_title": "a", "user": obj{"login": "ann"}},
		{"type": "change_title", "old_title": "a", "new_title": "WIP: a", "user": obj{"login": "bob"}},
		{"type": "change_title", "old_title": "[WIP] a", "new_title": "WIP: a", "user": obj{"login": "cat"}},
		{"type": "change_title", "old_title": "a", "new_title": "b", "user": obj{"login": "dan"}},
		{"type": "change_title", "old_title": "[wip] a", "new_title": "a", "user": obj{"login": "eve"}},
	})})

	got, err := f.ReadyMarks(t.Context(), 5)
	require.NoError(t, err)
	assert.Equal(t, []string{"ann", "eve"}, got)

	_, err = f.ReadyMarks(t.Context(), 6)
	require.Error(t, err)
}

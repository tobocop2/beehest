package forgejo

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// mergedObj is a merged pull request of the owner of the repository, with every field that a view can ask for.
func mergedObj() obj {
	return obj{
		"number": 3, "title": "T", "body": "B", "state": "closed", "merged": true, "merged_at": "2026-01-04T00:00:00Z", "closed_at": "2026-01-04T00:00:01Z",
		"mergeable": false, "draft": false, "updated_at": "2026-01-05T00:00:00Z", "user": obj{"login": "owner"}, "assignees": []obj{{"login": "bob"}},
		"labels": []obj{{"name": "x"}}, "requested_reviewers": []obj{{"login": "carol"}}, "head": obj{"ref": "h", "sha": testTip}, "base": obj{"ref": "main"},
	}
}

func TestPRView_FieldsAreNamedAsGhNamesThem(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/3"] = jsonOf(mergedObj())
	routes["GET "+apiRoot+"issues/3/comments"] = jsonOf([]obj{{"user": obj{"login": "bob"}, "body": "hi", "created_at": "2026-01-01T00:00:00Z"}})
	routes["GET "+apiRoot+"pulls/3/reviews"] = jsonOf([]obj{{"id": 1, "user": obj{"login": "dan"}, "body": "ok", "state": "APPROVED", "submitted_at": "2026-01-02T00:00:00Z"}})

	_, f := serve(t, routes)

	got, err := f.PRView(t.Context(), 3, "number", "title", "body", "state", "mergeable", "isDraft", "baseRefName", "headRefName", "headRefOid", "mergedAt", "closedAt",
		"updatedAt", "author", "authorAssociation", "assignees", "labels", "reviewRequests", "comments", "reviews")
	require.NoError(t, err)

	assert.Equal(t, 3, got.Number)
	assert.Equal(t, "T", got.Title)
	assert.Equal(t, "B", got.Body)
	assert.Equal(t, "MERGED", model.Deref(got.State))
	assert.Equal(t, "CONFLICTING", model.Deref(got.Mergeable))
	assert.False(t, *got.IsDraft)
	assert.Equal(t, "main", model.Deref(got.BaseRefName))
	assert.Equal(t, "h", model.Deref(got.HeadRefName))
	assert.Equal(t, testTip, model.Deref(got.HeadRefOid))
	assert.Equal(t, "2026-01-04T00:00:00Z", model.Deref(got.MergedAt))
	assert.Equal(t, "2026-01-04T00:00:01Z", model.Deref(got.ClosedAt))
	assert.Equal(t, "2026-01-05T00:00:00Z", got.UpdatedAt)
	assert.Equal(t, "owner", got.Author.Login)
	assert.Equal(t, model.AssociationOwner, got.AuthorAssociation)
	assert.Equal(t, []model.Account{{Login: "bob"}}, got.Assignees)
	assert.Equal(t, "x", got.Labels[0].Name)
	assert.Equal(t, "carol", got.ReviewRequests[0].Login)
	assert.Equal(t, "hi", got.Comments[0].Body)
	assert.Equal(t, model.ReviewApproved, got.Reviews[0].State)
}

func TestPRView_TheHeadIsInAnotherRepositoryWhenTheTwoRepositoryNumbersDiffer(t *testing.T) {
	t.Parallel()

	yes, no := true, false

	for name, tc := range map[string]struct {
		head, base obj
		want       *bool
	}{
		"one repository":   {head: obj{"ref": "h", "repo_id": 7}, base: obj{"ref": "main", "repo_id": 7}, want: &no},
		"a fork":           {head: obj{"ref": "h", "repo_id": 8}, base: obj{"ref": "main", "repo_id": 7}, want: &yes},
		"no head in reply": {head: obj{"ref": "h"}, base: obj{"ref": "main", "repo_id": 7}},
		"no base in reply": {head: obj{"ref": "h", "repo_id": 7}, base: obj{"ref": "main"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			pull := mergedObj()
			pull["head"], pull["base"] = tc.head, tc.base

			_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/3": jsonOf(pull)})

			got, err := f.PRView(t.Context(), 3, "isCrossRepository")

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.CrossRepository)
		})
	}
}

func TestPRView_AReviewAnswersItsRequestAndARequestIsNoReview(t *testing.T) {
	t.Parallel()

	pull := mergedObj()
	pull["requested_reviewers"] = []obj{{"login": "carol"}, {"login": "dan"}}

	routes := map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/3": jsonOf(pull)}
	routes["GET "+apiRoot+"pulls/3/reviews"] = jsonOf([]obj{
		{"id": 1, "user": obj{"login": "carol"}, "body": "", "state": "REQUEST_REVIEW", "submitted_at": nil},
		{"id": 2, "user": obj{"login": "dan"}, "body": "ok", "state": "APPROVED", "submitted_at": "2026-01-02T00:00:00Z"},
	})

	_, f := serve(t, routes)

	got, err := f.PRView(t.Context(), 3, "reviewRequests", "reviews")
	require.NoError(t, err)
	require.Len(t, got.Reviews, 1, "a request for a review is not a review")
	assert.Equal(t, "dan", got.Reviews[0].Author.Login)
	require.Len(t, got.ReviewRequests, 1, "dan answered the request, carol did not")
	assert.Equal(t, "carol", got.ReviewRequests[0].Login)

	got, err = f.PRView(t.Context(), 3, "reviews")
	require.NoError(t, err)
	assert.Empty(t, got.ReviewRequests, "the requests are not read when the view does not ask for them")
}

func TestPRView_AFieldNotAskedForIsZero(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/3": jsonOf(mergedObj())})

	got, err := f.PRView(t.Context(), 3, "number")
	require.NoError(t, err)
	assert.Equal(t, model.PullRequest{Number: 3}, got)
}

func TestPRView_MapsTheMergeableAnswer(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]string{`{"mergeable": true}`: "MERGEABLE", `{"mergeable": false}`: "CONFLICTING", `{"mergeable": null}`: "UNKNOWN", `{}`: "UNKNOWN"} {
		_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/1": ok(body)})

		got, err := f.PRView(t.Context(), 1, "mergeable")
		require.NoError(t, err, body)
		assert.Equal(t, want, model.Deref(got.Mergeable), body)
	}
}

func TestPRView_TheOwnerIsToldApartByLoginNotByCase(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/1": ok(`{"number": 1, "user": {"login": "Owner"}}`)})

	got, err := f.PRView(t.Context(), 1, "authorAssociation", "state")
	require.NoError(t, err)
	assert.Equal(t, model.AssociationOwner, got.AuthorAssociation, "the owner is told apart by the login, not by its case")
	assert.Nil(t, got.State, "an empty state is no state")
}

func TestPRView_GivesTheChangedFilesAndTheCommitsWithTheAddressAndTheLoginOfEachAuthor(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/3"] = jsonOf(mergedObj())
	routes["GET "+apiRoot+"pulls/3/files"] = jsonOf([]obj{{"filename": "b.go"}, {"filename": ".forgejo/workflows/ci.yml"}})
	routes["GET "+apiRoot+"pulls/3/commits"] = jsonOf([]obj{
		{
			"sha": testTip, "author": obj{"login": "ann"}, "committer": obj{"login": "bot"},
			"commit": obj{"message": "fix: one\n\nThe body.\n", "author": obj{"email": "ann@x"}, "committer": obj{"email": "bot@x", "date": "2026-01-01T00:00:00Z"}},
		},
		{"sha": testOther, "author": nil, "commit": obj{"message": "two", "author": obj{"email": "gone@x"}, "committer": obj{"email": "gone@x"}}},
	})

	_, f := serve(t, routes)

	got, err := f.PRView(t.Context(), 3, "files", "commits")
	require.NoError(t, err)

	require.Len(t, got.Files, 2)
	assert.Equal(t, []string{".forgejo/workflows/ci.yml", "b.go"}, []string{got.Files[0].Path, got.Files[1].Path})

	require.Len(t, got.Commits, 2)
	first, second := got.Commits[0], got.Commits[1]
	assert.Equal(t, []string{testTip, "fix: one", "The body.", "2026-01-01T00:00:00Z"}, []string{first.Oid, first.MessageHeadline, first.MessageBody, first.CommittedDate})
	require.Len(t, first.Authors, 1)
	assert.Equal(t, []string{"ann@x", "ann"}, []string{first.Authors[0].Email, first.Authors[0].Login})
	assert.Equal(t, []string{testOther, "two", ""}, []string{second.Oid, second.MessageHeadline, second.MessageBody})
	require.Len(t, second.Authors, 1)
	assert.Equal(t, []string{"gone@x", ""}, []string{second.Authors[0].Email, second.Authors[0].Login}, "an address with no account has no login")
}

func TestPRView_RefusesAnUnknownFieldAndFailedReads(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/3": jsonOf(mergedObj())})

	_, err := f.PRView(t.Context(), 3, "number", "statusCheckRollup")
	require.ErrorContains(t, err, `cannot give the pull request field "statusCheckRollup"`)
	require.ErrorIs(t, err, forge.ErrNoCapability, "the same read fails every time")
	assert.Empty(t, inst.requests(), "no call goes out for a field that cannot be given")

	_, err = f.PRView(t.Context(), 3, "files")
	require.ErrorContains(t, err, "files of pull request 3")

	_, err = f.PRView(t.Context(), 3, "commits")
	require.ErrorContains(t, err, "commits of pull request 3")
	require.NotErrorIs(t, err, forge.ErrNoCapability, "a failed call can pass later")

	_, err = f.PRList(t.Context(), 10, "--json", "number,files")
	require.ErrorIs(t, err, forge.ErrNoCapability, "a list read gives no field that needs a call of its own")

	_, err = f.PRView(t.Context(), 3, "comments")
	require.ErrorContains(t, err, "comments of #3")

	_, err = f.PRView(t.Context(), 3, "reviews")
	require.ErrorContains(t, err, "reviews of pull request 3")

	_, err = f.PRView(t.Context(), 4, "number")
	require.ErrorContains(t, err, "pull request 4")
}

// listRoutes serve four pull requests: 1 is open, 2 is closed, 3 is merged and 4 is open, by another author, with a label.
func listRoutes() map[string]http.HandlerFunc {
	one := pullObj(1, "Add parser", "about parsing", "alice", "feature/one", "main")
	two := pullObj(2, "Drop parser", "", "alice", "feature/two", "main")
	two["state"] = "closed"
	three := mergedObj()
	four := pullObj(4, "Fix bug", "the Parser has a bug", "Bob", "fix", "dev")
	four["labels"] = []obj{{"name": "urgent"}}

	return map[string]http.HandlerFunc{"GET " + apiRoot + "pulls": jsonOf([]obj{one, two, three, four})}
}

func numbersOf(pulls []model.PullRequest) []int {
	numbers := []int{}
	for _, one := range pulls {
		numbers = append(numbers, one.Number)
	}

	return numbers
}

func TestPRList_TranslatesTheGhFlags(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		name string
		args []string
		want []int
	}{
		{"open is the default", []string{"--json", "number"}, []int{1, 4}},
		{"open", []string{"--state", "open", "--json", "number"}, []int{1, 4}},
		{"closed leaves out a merged one", []string{"--state", "closed", "--json", "number"}, []int{2}},
		{"merged", []string{"--state", "merged", "--json", "number"}, []int{3}},
		{"all", []string{"--state", "all", "--json", "number"}, []int{1, 2, 3, 4}},
		{"head", []string{"--state", "all", "--head", "feature/two", "--json", "number"}, []int{2}},
		{"base", []string{"--base", "dev", "--json", "number"}, []int{4}},
		{"author in any case", []string{"--author", "bob", "--json", "number"}, []int{4}},
		{"label", []string{"--label", "urgent", "--json", "number"}, []int{4}},
		{"search words in the title or the body", []string{"--state", "all", "--search", "parser in:title,body", "--json", "number"}, []int{1, 2, 4}},
		{"search words that no pull request holds", []string{"--search", "missing", "--json", "number"}, []int{}},
	} {
		_, f := serve(t, listRoutes())

		got, err := f.PRList(t.Context(), 50, one.args...)
		require.NoError(t, err, one.name)
		assert.Equal(t, one.want, numbersOf(got), one.name)
	}
}

func TestPRList_AsksTheInstanceForTheClosedStateOfAMergedList(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, listRoutes())

	_, err := f.PRList(t.Context(), 50, "--state", "merged", "--json", "number")
	require.NoError(t, err)
	assert.Contains(t, inst.last(t).query, "state=closed")
}

func TestPRList_GivesTheFieldsOfTheRequest(t *testing.T) {
	t.Parallel()

	_, f := serve(t, listRoutes())

	got, err := f.PRList(t.Context(), 50, "--author", "bob", "--json", "number,title,headRefName,labels")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "Fix bug", got[0].Title)
	assert.Equal(t, "fix", model.Deref(got[0].HeadRefName))
	assert.Nil(t, got[0].BaseRefName, "a field not asked for is not set")
}

func TestPRList_RefusesWhatItCannotTranslate(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, listRoutes())

	for _, one := range []struct {
		what string
		args []string
	}{
		{"an unknown flag", []string{"--web", "x", "--json", "number"}},
		{"a flag with no value", []string{"--json", "number", "--head"}},
		{"a state that gh lacks", []string{"--state", "draft", "--json", "number"}},
		{"no fields", []string{"--state", "open"}},
		{"a field that is not given", []string{"--json", "number,statusCheckRollup"}},
		{"a field that needs a call", []string{"--json", "number,comments"}},
	} {
		_, err := f.PRList(t.Context(), 50, one.args...)
		require.Error(t, err, one.what)
	}

	assert.Empty(t, inst.requests(), "no call goes out for a request that is refused")
}

func TestPRList_AListAtTheLimitMayBeCutOffAndIsRefused(t *testing.T) {
	t.Parallel()

	_, f := serve(t, listRoutes())

	_, err := f.PRList(t.Context(), 2, "--json", "number")
	require.ErrorContains(t, err, "returned 2 of a limit of 2")

	got, err := f.PRList(t.Context(), 3, "--json", "number")
	require.NoError(t, err)
	assert.Len(t, got, 2)

	got, err = f.PRList(t.Context(), 0, "--json", "number")
	require.NoError(t, err, "a limit below one asks for no limit")
	assert.Len(t, got, 2)

	_, f = serve(t, nil)

	_, err = f.PRList(t.Context(), 5, "--json", "number")
	require.Error(t, err)
}

func TestPRList_ReadsEveryPageOfTheList(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls": func(w http.ResponseWriter, r *http.Request) {
		rows := []obj{}

		if r.URL.Query().Get("page") == "1" {
			for number := 1; number <= pageSize; number++ {
				rows = append(rows, pullObj(number, "t", "", "alice", "b", "main"))
			}
		} else {
			rows = append(rows, pullObj(pageSize+1, "t", "", "alice", "b", "main"))
		}

		jsonOf(rows)(w, r)
	}})

	got, err := f.PRList(t.Context(), 1000, "--json", "number")
	require.NoError(t, err)
	assert.Len(t, got, pageSize+1)
	assert.Equal(t, "limit="+strconv.Itoa(pageSize)+"&page=2&state=open", inst.last(t).query)
}

func TestBranchPullsAndSearchPulls_ListEveryStateWithTheHistoryFields(t *testing.T) {
	t.Parallel()

	_, f := serve(t, listRoutes())

	got, err := f.BranchPulls(t.Context(), "feature/two")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, 2, got[0].Number)
	assert.Equal(t, "closed", strings.ToLower(model.Deref(got[0].State)))
	assert.Equal(t, "main", model.Deref(got[0].BaseRefName))

	got, err = f.SearchPulls(t.Context(), "parser")
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 4}, numbersOf(got))

	_, f = serve(t, nil)

	_, err = f.BranchPulls(t.Context(), "x")
	require.Error(t, err)
}

func TestBranchPulls_APullRequestThatOpensDuringTheReadGivesARowTwice(t *testing.T) {
	t.Parallel()

	const newest, last = 60, 60 - pageSize + 1

	page := func(from int) []obj {
		rows := []obj{}
		for number := from; number > 0 && len(rows) < pageSize; number-- {
			rows = append(rows, pullObj(number, "t", "", "ann", map[bool]string{true: "b", false: "x"}[number == last], "main"))
		}

		return rows
	}

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls": func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			jsonOf(page(newest))(w, r)

			return
		}

		// A pull request opened, so each row moved down by one.
		jsonOf(page(last))(w, r)
	}})

	pulls, err := f.BranchPulls(t.Context(), "b")
	require.NoError(t, err)
	require.Len(t, pulls, 2, "a caller that counts pull requests counts each number once")
	assert.Equal(t, pulls[0].Number, pulls[1].Number)
}

func TestOpenPulls_ARowSaysWhetherItsHeadIsInAnotherRepositoryAndOneThatDoesNotIsAnError(t *testing.T) {
	t.Parallel()

	fork, unsaid := pullObj(1, "t", "", "ann", "b", "main"), pullObj(2, "t", "", "ann", "b", "main")
	fork["head"] = obj{"ref": "b", "repo_id": 8}
	unsaid["head"] = obj{"ref": "b"}

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls": jsonOf([]obj{fork})})

	pulls, err := f.OpenPulls(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, pulls, 1)
	assert.True(t, *pulls[0].CrossRepository)

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls": jsonOf([]obj{fork, unsaid})})

	_, err = f.OpenPulls(t.Context(), "")
	require.ErrorIs(t, err, model.ErrHeadUnknown)
}

func TestOpenPulls_AListAtTheLimitIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.OpenPulls(t.Context(), "")
	require.Error(t, err)

	page := make([]obj, pageSize)
	for i := range page {
		page[i] = pullObj(i+1, "t", "", "ann", "b", "main")
	}

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls": jsonOf(page)})

	_, err = f.OpenPulls(t.Context(), "")
	require.ErrorIs(t, err, model.ErrMorePages, "a list that never ends is refused, never cut")
}

func TestPullCounts_ReadsTheTotalHeader(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, fakeRoutes())

	commits, files, err := f.PullCounts(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []int{2, 3}, []int{commits, files})
	assert.Equal(t, "limit=1", inst.last(t).query, "one row is enough: the total is in a header")
}

func TestPullCounts_ARefusalNamesWhatIsMissing(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/1"] = ok(`{"changed_files": 2}`)
	routes["GET "+apiRoot+"pulls/1/commits"] = ok(`[]`)
	routes["GET "+apiRoot+"pulls/2"] = ok(`{}`)
	routes["GET "+apiRoot+"pulls/2/commits"] = jsonWith([]obj{}, map[string]string{totalHeader: "4"})
	routes["GET "+apiRoot+"pulls/3"] = ok(`{"changed_files": 1}`)

	_, f := serve(t, routes)

	for _, number := range []int{1, 2, 3, 4} {
		_, _, err := f.PullCounts(t.Context(), number)
		require.Error(t, err, number)
	}
}

func TestCommitters_GiveTheLoginAndTheEmailOfEachCommit(t *testing.T) {
	t.Parallel()

	_, f := serve(t, fakeRoutes())

	got, err := f.Committers(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []model.Committer{{Login: "b", Email: "a@x"}, {Email: "c@x"}}, got)

	_, err = f.Committers(t.Context(), 8)
	require.Error(t, err)
}

package forgejo

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// accounts are the authors of the rows of these tests: the listed account, its login in the hands of another person, its login with no number, and a stranger.
func accounts() []obj {
	return []obj{{"login": "Ana", "id": 7}, {"login": "ana", "id": 8}, {"login": "ana"}, {"login": "eve", "id": 9}}
}

// foreignAccounts says for each account of accounts whether what it wrote is foreign to a project that lists ana with the number 7.
func foreignAccounts() []bool { return []bool{false, true, true, true} }

const repoRoute = "GET /api/v1/repos/" + testRepo

// writtenByEach serves the pull requests, reviews, code comments and conversation comments of each account, in a repository that repo describes.
func writtenByEach(t *testing.T, repo obj) (*instance, *Forge) {
	t.Helper()

	var pulls, reviews, notes, talk []obj

	for i, user := range accounts() {
		pull := pullObj(i+1, "t", "", "x", "b", "main")
		pull["user"] = user
		pulls = append(pulls, pull)

		reviews = append(reviews, obj{"id": i + 1, "user": user, "body": "b", "state": "COMMENT", "submitted_at": "t", "commit_id": testTip})

		note := codeNote(i+1, "a.go", i+1, nil, "2026-01-01T00:00:00Z", "n", nil)
		note["user"] = user
		notes = append(notes, note)

		talk = append(talk, obj{"id": i + 1, "user": user, "body": "c", "created_at": "t"})
	}

	routes := map[string]http.HandlerFunc{
		"GET " + apiRoot + "pulls":                         jsonOf(pulls),
		"GET " + apiRoot + "pulls/5/reviews":               jsonOf(reviews),
		"GET " + apiRoot + "pulls/5/reviews/1/comments":    jsonOf(notes),
		"GET " + apiRoot + "pulls/5/reviews/{id}/comments": jsonOf([]obj{}),
		"GET " + apiRoot + "issues/5/comments":             jsonOf(talk),
	}
	if repo != nil {
		routes[repoRoute] = jsonOf(repo)
	}

	return serve(t, routes)
}

// rowsOf reads every list of the forge and returns, by the name of the read, whether each row is foreign.
func rowsOf(t *testing.T, f *Forge) map[string][]bool {
	t.Helper()

	got := map[string][]bool{}

	open, err := f.OpenPulls(t.Context(), "")
	require.NoError(t, err)

	for _, row := range open {
		got["open pull requests"] = append(got["open pull requests"], row.Foreign())
	}

	branch, err := f.BranchPulls(t.Context(), "b")
	require.NoError(t, err)

	for _, row := range branch {
		got["pull requests of a branch"] = append(got["pull requests of a branch"], row.Foreign())
	}

	reviews, err := f.Reviews(t.Context(), 5)
	require.NoError(t, err)

	for _, row := range reviews {
		got["reviews"] = append(got["reviews"], row.Foreign())
	}

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)

	for _, row := range threads {
		got["code comments"] = append(got["code comments"], row.Comments[0].Foreign())
	}

	comments, err := f.Comments(t.Context(), 5)
	require.NoError(t, err)

	for _, row := range comments {
		got["conversation comments"] = append(got["conversation comments"], row.Foreign())
	}

	return got
}

func TestTrusting_OnlyAListedAccountWithItsNumberIsNotForeign(t *testing.T) {
	t.Parallel()

	_, f := writtenByEach(t, obj{"original_url": ""})

	got := rowsOf(t, f.Trusting(model.TrustedAuthors{"ana": 7}))

	require.Len(t, got, 5)

	for read, foreign := range got {
		assert.Equal(t, foreignAccounts(), foreign, read)
	}
}

func TestTrusting_AProjectWithNoListReadsNoRepositoryAndEveryRowIsForeign(t *testing.T) {
	t.Parallel()

	inst, f := writtenByEach(t, nil)

	for read, foreign := range rowsOf(t, f) {
		assert.Equal(t, []bool{true, true, true, true}, foreign, read)
	}

	for _, call := range inst.requests() {
		assert.NotEqual(t, "/api/v1/repos/"+testRepo, call.path, "no list means no extra call")
	}
}

func TestTrusting_ARowOfAnImportedRepositoryThatCannotNameItsWriterIsForeign(t *testing.T) {
	t.Parallel()

	_, f := writtenByEach(t, obj{"original_url": "https://elsewhere.example/o/n"})

	got := rowsOf(t, f.Trusting(model.TrustedAuthors{"ana": 7}))

	for _, read := range []string{"open pull requests", "pull requests of a branch", "reviews", "code comments"} {
		assert.Equal(t, []bool{true, true, true, true}, got[read], read)
	}

	assert.Equal(t, foreignAccounts(), got["conversation comments"], "a conversation comment says itself whether it was imported")
}

func TestTrusting_ARepositoryThatCannotBeReadFailsTheReadsThatNeedIt(t *testing.T) {
	t.Parallel()

	_, f := writtenByEach(t, nil)
	f = f.Trusting(model.TrustedAuthors{"ana": 7})

	_, open := f.OpenPulls(t.Context(), "")
	_, branch := f.BranchPulls(t.Context(), "b")
	_, search := f.SearchPulls(t.Context(), "t")
	_, reviews := f.Reviews(t.Context(), 5)
	_, threads := f.ReviewThreads(t.Context(), 5)

	for name, err := range map[string]error{"open": open, "branch": branch, "search": search, "reviews": reviews, "threads": threads} {
		require.Error(t, err, name)
	}
}

func TestTrusting_AnImportedCommentIsForeign(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues/5/comments": jsonOf([]obj{
		{"id": 1, "user": obj{"login": "ana", "id": 7}, "body": "mine"},
		{"id": 2, "user": obj{"login": "ana", "id": 7}, "body": "a stranger's", "original_author": "eve", "original_author_id": 5},
	})})

	got, err := f.Trusting(model.TrustedAuthors{"ana": 7}).Comments(t.Context(), 5)

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.False(t, got[0].Foreign())
	assert.True(t, got[1].Foreign())
}

func TestAssociation_OnlyAListedAccountThatWroteItItselfIsNotForeign(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		issue obj
		want  model.Authored
	}{
		"the listed account": {
			issue: obj{"user": obj{"login": "Ana", "id": 7}},
			want:  model.Authored{Number: 1, Association: model.AssociationNone, Account: model.Account{Login: "Ana", ID: 7}, Listed: true},
		},
		"the login of another now": {
			issue: obj{"user": obj{"login": "ana", "id": 8}},
			want:  model.Authored{Number: 1, Association: model.AssociationNone, Account: model.Account{Login: "ana", ID: 8}},
		},
		"an imported issue": {
			issue: obj{"user": obj{"login": "ana", "id": 7}, "original_author": "eve"},
			want:  model.Authored{Number: 1, Association: model.AssociationNone},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "issues/1": jsonOf(test.issue)})

			got, err := f.Trusting(model.TrustedAuthors{"ana": 7}).Association(t.Context(), 1)

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
			assert.Equal(t, !test.want.Listed, got.Foreign())
		})
	}
}

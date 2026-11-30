package forgejo

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestItem_GivesTheDeclaredFields(t *testing.T) {
	t.Parallel()

	_, f := serve(t, fakeRoutes())

	got, err := f.Item(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"branch": "feature", "head_sha": testTip, "pr": "7", "author": "alice"}, got)
	assert.ElementsMatch(t, f.ItemFields(), []string{"branch", "head_sha", "pr", "author"})

	_, f = serve(t, nil)

	_, err = f.Item(t.Context(), 7)
	require.Error(t, err)
}

func TestLogin_ReadsTheAccountOfTheToken(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/user": ok(`{"login": "writer"}`)})

	login, err := f.Login(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "writer", login)
	assert.Equal(t, "token "+testToken, inst.last(t).auth)
}

func TestLogin_AnAnswerWithNoLoginOrAFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/user": ok(`{}`)})

	_, err := f.Login(t.Context())
	require.ErrorContains(t, err, "holds no login")

	_, f = serve(t, map[string]http.HandlerFunc{"GET /api/v1/user": answer(http.StatusUnauthorized, `{"message": "no"}`)})

	_, err = f.Login(t.Context())
	require.ErrorContains(t, err, "cannot read the account of the token")
}

func TestDefaultBranch_ReadsTheRepository(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/repos/owner/name": ok(`{"default_branch": "trunk"}`)})

	name, err := f.DefaultBranch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "trunk", name)
	assert.Equal(t, "/api/v1/repos/owner/name", inst.last(t).path)

	_, f = serve(t, map[string]http.HandlerFunc{"GET /api/v1/repos/owner/name": ok(`{}`)})

	_, err = f.DefaultBranch(t.Context())
	require.ErrorContains(t, err, "the answer holds none")

	_, f = serve(t, nil)

	_, err = f.DefaultBranch(t.Context())
	require.Error(t, err)
}

func TestBranchRef_ATipAMissingBranchAndAFailure(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "branches/feature/one": ok(`{"commit": {"id": "` + testTip + `"}}`),
		"GET " + apiRoot + "branches/empty":       ok(`{"commit": {}}`),
		"GET " + apiRoot + "branches/broken":      answer(http.StatusInternalServerError, `boom`),
	})

	tip, found, err := f.BranchRef(t.Context(), "feature/one")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, testTip, tip)

	tip, found, err = f.BranchRef(t.Context(), "gone")
	require.NoError(t, err, "a missing branch is not an error")
	assert.False(t, found)
	assert.Empty(t, tip)

	_, _, err = f.BranchRef(t.Context(), "empty")
	require.ErrorContains(t, err, "holds no commit")

	_, found, err = f.BranchRef(t.Context(), "broken")
	require.ErrorContains(t, err, "cannot read the branch broken")
	assert.False(t, found, "a failed read is not a missing branch")
}

func TestTitleAndIssueState_ReadTheIssue(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "issues/1": ok(`{"title": "Fix it", "state": "open"}`),
		"GET " + apiRoot + "issues/2": ok(`{"title": "Done", "state": "closed"}`),
		"GET " + apiRoot + "issues/3": ok(`{"title": "Odd", "state": "weird"}`),
	})

	title, err := f.Title(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, "Fix it", title)

	for number, want := range map[int]string{1: "OPEN", 2: "CLOSED"} {
		state, readErr := f.IssueState(t.Context(), number)
		require.NoError(t, readErr)
		assert.Equal(t, want, state)
	}

	_, err = f.IssueState(t.Context(), 3)
	require.ErrorContains(t, err, `answered "weird"`)

	_, err = f.IssueState(t.Context(), 4)
	require.Error(t, err)
}

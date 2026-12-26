package forgejo

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestMergePR_SendsTheHeadCommit(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusOK, ``)})

	require.NoError(t, f.MergePR(t.Context(), 5, testTip))
	assert.JSONEq(t, `{"Do": "merge", "head_commit_id": "`+testTip+`"}`, inst.last(t).body)
}

func TestMergeAndDeleteBranch_AsksTheInstanceToDeleteTheBranchAfterTheMerge(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusOK, ``)})

	require.NoError(t, f.MergeAndDeleteBranch(t.Context(), 5, testTip))
	assert.JSONEq(t, `{"Do": "merge", "head_commit_id": "`+testTip+`", "delete_branch_after_merge": true}`, inst.last(t).body)
}

func TestMergeAndDeleteBranch_RefusesAShortPinAndSendsNothing(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusOK, ``)})

	require.ErrorContains(t, f.MergeAndDeleteBranch(t.Context(), 5, "abc123"), "full commit id")
	assert.Empty(t, inst.requests())
}

func TestMergeAndDeleteBranch_AMovedHeadAndAFailureAreErrors(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusConflict, `{"message": "moved"}`)})
	require.ErrorContains(t, f.MergeAndDeleteBranch(t.Context(), 5, testTip), "its head is no longer "+testTip)

	_, f = serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusForbidden, `{"message": "no"}`)})
	require.ErrorContains(t, f.MergeAndDeleteBranch(t.Context(), 5, testTip), "cannot merge pull request 5")
}

func TestMergePR_RefusesAShortPin(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusOK, ``)})

	err := f.MergePR(t.Context(), 5, "abc123")
	require.ErrorContains(t, err, "full commit id")
	assert.Empty(t, inst.requests(), "a short id sends nothing")
}

func TestMergePR_AConflictAnswerIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusConflict, `{"message": "moved"}`)})

	err := f.MergePR(t.Context(), 5, testTip)
	require.ErrorContains(t, err, "its head is no longer "+testTip)

	_, f = serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/5/merge": answer(http.StatusForbidden, `{"message": "no"}`)})

	err = f.MergePR(t.Context(), 5, testTip)
	require.ErrorContains(t, err, "cannot merge pull request 5")
	assert.NotContains(t, err.Error(), "no longer")
}

func TestPostComment_SendsTheBodyAndFailsOnAnError(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "issues/5/comments": answer(http.StatusCreated, `{}`)})

	require.NoError(t, f.PostComment(t.Context(), 5, "hello"))
	assert.JSONEq(t, `{"body": "hello"}`, inst.last(t).body)

	require.ErrorContains(t, f.PostComment(t.Context(), 6, "x"), "cannot comment on pull request 6")
}

func titleServer(t *testing.T, title string) (*instance, *Forge) {
	t.Helper()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5"] = jsonOf(pullObj(5, title, "", "ann", "h", "main"))
	routes["PATCH "+apiRoot+"pulls/5"] = ok(`{}`)

	return serve(t, routes)
}

func TestSetDraft_PrefixesAndStripsTheTitle(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		from  string
		draft bool
		want  string
	}{
		{"Add parser", true, "WIP: Add parser"},
		{"WIP: Add parser", false, "Add parser"},
		{"[wip] Add parser", false, "Add parser"},
		{"wip:Add parser", true, "WIP: Add parser"},
	} {
		inst, f := titleServer(t, one.from)

		require.NoError(t, f.SetDraft(t.Context(), 5, one.draft), one.from)
		assert.JSONEq(t, `{"title": "`+one.want+`"}`, inst.last(t).body, one.from)
	}
}

func TestSetDraft_AnUnchangedTitleSendsNothing(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		from  string
		draft bool
	}{{"WIP: a", true}, {"a", false}} {
		inst, f := titleServer(t, one.from)

		require.NoError(t, f.SetDraft(t.Context(), 5, one.draft))
		assert.Len(t, inst.requests(), 1, "only the read goes out")
	}
}

func TestSetDraft_AFailedReadOrEditIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	require.Error(t, f.SetDraft(t.Context(), 5, true))

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5": jsonOf(pullObj(5, "a", "", "ann", "h", "main"))})

	require.ErrorContains(t, f.SetDraft(t.Context(), 5, true), "cannot change the draft state of pull request 5")
}

func TestSetDraft_OnlyAForbiddenAnswerIsAMissingPermission(t *testing.T) {
	t.Parallel()

	for status, denied := range map[int]bool{http.StatusForbidden: true, http.StatusInternalServerError: false, http.StatusTooManyRequests: false} {
		routes := map[string]http.HandlerFunc{}
		routes["GET "+apiRoot+"pulls/5"] = jsonOf(pullObj(5, "WIP: a", "", "ann", "h", "main"))
		routes["PATCH "+apiRoot+"pulls/5"] = answer(status, `{"message": "no"}`)

		_, f := serve(t, routes)
		err := f.SetDraft(t.Context(), 5, false)

		require.ErrorContains(t, err, "cannot change the draft state of pull request 5")
		assert.Equal(t, denied, errors.Is(err, forge.ErrNoPermission), "status %d", status)
		assert.True(t, answered(err, status), "the answer stays in the error")
	}
}

func TestSetBase_RetargetsAndFails(t *testing.T) {
	t.Parallel()

	inst, f := titleServer(t, "a")

	require.NoError(t, f.SetBase(t.Context(), 5, "dev"))
	assert.JSONEq(t, `{"base": "dev"}`, inst.last(t).body)
	assert.Equal(t, http.MethodPatch, inst.last(t).method)

	require.ErrorContains(t, f.SetBase(t.Context(), 6, "dev"), "cannot retarget pull request 6")
}

func TestSetBody_OnlyTheOwnerOfThePullMayReplaceTheBody(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5"] = jsonOf(pullObj(5, "a", "", "Writer", "h", "main"))
	routes["GET "+apiRoot+"pulls/6"] = jsonOf(pullObj(6, "a", "", "other", "h", "main"))
	routes["PATCH "+apiRoot+"pulls/5"] = ok(`{}`)
	routes["GET /api/v1/user"] = ok(`{"login": "writer"}`)
	inst, f := serve(t, routes)

	require.NoError(t, f.SetBody(t.Context(), 5, "new"))
	assert.JSONEq(t, `{"body": "new"}`, inst.last(t).body)

	var notAuthor *model.NotAuthorError

	err := f.SetBody(t.Context(), 6, "new")
	require.ErrorAs(t, err, &notAuthor)
	assert.Contains(t, notAuthor.Reason, `"other"`)

	err = f.SetBody(t.Context(), 7, "new")
	require.ErrorAs(t, err, &notAuthor)
	assert.Contains(t, notAuthor.Reason, "cannot read its author")

	delete(routes, "GET /api/v1/user")
	_, f = serve(t, routes)

	err = f.SetBody(t.Context(), 5, "new")
	require.ErrorAs(t, err, &notAuthor)
	assert.Contains(t, notAuthor.Reason, "cannot read the login")

	for _, one := range inst.requests() {
		assert.NotEqual(t, "PATCH "+apiRoot+"pulls/6", one.method+" "+one.path, "no write goes out for another author")
	}

	routes["GET /api/v1/user"] = ok(`{"login": "writer"}`)
	delete(routes, "PATCH "+apiRoot+"pulls/5")
	_, f = serve(t, routes)

	require.ErrorContains(t, f.SetBody(t.Context(), 5, "new"), "cannot set the body of pull request 5")
}

func TestSetTitle_OnlyTheOwnerOfThePullMayReplaceTheTitle(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5"] = jsonOf(pullObj(5, "a", "", "Writer", "h", "main"))
	routes["GET "+apiRoot+"pulls/6"] = jsonOf(pullObj(6, "a", "", "other", "h", "main"))
	routes["PATCH "+apiRoot+"pulls/5"] = ok(`{}`)
	routes["GET /api/v1/user"] = ok(`{"login": "writer"}`)
	inst, f := serve(t, routes)

	require.NoError(t, f.SetTitle(t.Context(), 5, "new"))
	assert.JSONEq(t, `{"title": "new"}`, inst.last(t).body)

	var notAuthor *model.NotAuthorError

	require.ErrorAs(t, f.SetTitle(t.Context(), 6, "new"), &notAuthor)

	for _, one := range inst.requests() {
		assert.NotEqual(t, "PATCH "+apiRoot+"pulls/6", one.method+" "+one.path, "no write goes out for another author")
	}

	delete(routes, "PATCH "+apiRoot+"pulls/5")
	_, f = serve(t, routes)

	require.ErrorContains(t, f.SetTitle(t.Context(), 5, "new"), "cannot set the title of pull request 5")
}

func TestCreateBranch_SendsTheNameAndTheSource(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "branches": answer(http.StatusCreated, `{}`)})

	require.NoError(t, f.CreateBranch(t.Context(), "feature", testTip))
	assert.JSONEq(t, `{"new_branch_name": "feature", "old_ref_name": "`+testTip+`"}`, inst.last(t).body)

	_, f = serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "branches": answer(http.StatusConflict, `{}`)})

	require.ErrorContains(t, f.CreateBranch(t.Context(), "feature", testTip), "cannot create the branch feature")
}

func createRoutes(labels string) map[string]http.HandlerFunc {
	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"labels"] = ok(labels)
	routes["POST "+apiRoot+"labels"] = answer(http.StatusCreated, `{"id": 77, "name": "Hold"}`)
	routes["POST "+apiRoot+"pulls"] = answer(http.StatusCreated, `{"number": 12}`)

	return routes
}

func TestCreatePR_OpensADraftWithTheLabel(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, createRoutes(`[{"id": 3, "name": "Hold"}]`))

	number, err := f.CreatePR(t.Context(), model.NewPull{Head: "h", Base: "main", Title: "[WIP] Add", Body: "b", Label: "Hold"})
	require.NoError(t, err)
	assert.Equal(t, 12, number)
	assert.JSONEq(t, `{"head": "h", "base": "main", "title": "WIP: Add", "body": "b", "labels": [3]}`, inst.last(t).body)

	inst, f = serve(t, createRoutes(`[]`))

	_, err = f.CreatePR(t.Context(), model.NewPull{Head: "h", Base: "main", Title: "Add", Label: "Hold"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"head": "h", "base": "main", "title": "WIP: Add", "body": "", "labels": [77]}`, inst.last(t).body)

	inst, f = serve(t, createRoutes(`[]`))

	_, err = f.CreatePR(t.Context(), model.NewPull{Head: "h", Base: "main", Title: "Add"})
	require.NoError(t, err)
	assert.NotContains(t, inst.last(t).body, "labels")
}

func TestCreatePR_AFailureAtAnyStepIsAnError(t *testing.T) {
	t.Parallel()

	req := model.NewPull{Head: "h", Base: "main", Title: "Add", Label: "Hold"}

	_, f := serve(t, nil)

	_, err := f.CreatePR(t.Context(), req)
	require.Error(t, err, "the label list")

	routes := createRoutes(`[]`)
	delete(routes, "POST "+apiRoot+"labels")
	_, f = serve(t, routes)

	_, err = f.CreatePR(t.Context(), req)
	require.ErrorContains(t, err, "cannot create the label Hold")

	routes = createRoutes(`[]`)
	routes["POST "+apiRoot+"labels"] = answer(http.StatusCreated, `not json`)
	_, f = serve(t, routes)

	_, err = f.CreatePR(t.Context(), req)
	require.Error(t, err, "a label answer that is not JSON")

	routes = createRoutes(`[{"id": 3, "name": "Hold"}]`)
	delete(routes, "POST "+apiRoot+"pulls")
	_, f = serve(t, routes)

	_, err = f.CreatePR(t.Context(), req)
	require.ErrorContains(t, err, "cannot open a pull request from h")

	routes = createRoutes(`[{"id": 3, "name": "Hold"}]`)
	routes["POST "+apiRoot+"pulls"] = answer(http.StatusCreated, `not json`)
	_, f = serve(t, routes)

	_, err = f.CreatePR(t.Context(), req)
	require.Error(t, err, "a pull answer that is not JSON")

	routes = createRoutes(`[{"id": 3, "name": "Hold"}]`)
	routes["POST "+apiRoot+"pulls"] = answer(http.StatusCreated, `{"number": 0}`)
	_, f = serve(t, routes)

	_, err = f.CreatePR(t.Context(), req)
	require.ErrorContains(t, err, "holds no number")
}

func TestCanWriteCI_ActionsOnIsYesAndActionsOffIsNo(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]model.CIWrite{`{"has_actions": true}`: model.CIWriteYes, `{"has_actions": false}`: model.CIWriteNo} {
		inst, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/repos/owner/name": ok(body)})

		got, err := f.CanWriteCI(t.Context())
		require.NoError(t, err, body)
		assert.Equal(t, want, got, body)
		assert.Equal(t, "token "+testToken, inst.last(t).auth, "the writer token reads the switch")
	}
}

func TestCanWriteCI_AnAnswerWithNoSwitchOrABadTokenIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET /api/v1/repos/owner/name": ok(`{"default_branch": "main"}`)})

	got, err := f.CanWriteCI(t.Context())
	require.ErrorContains(t, err, "no has_actions field")
	assert.Equal(t, model.CIWriteUnknown, got)

	_, f = serve(t, map[string]http.HandlerFunc{"GET /api/v1/repos/owner/name": answer(http.StatusUnauthorized, `{"message": "bad"}`)})

	_, err = f.CanWriteCI(t.Context())
	assert.True(t, answered(err, http.StatusUnauthorized), "the refusal holds the answer 401")
}

func TestIssueAssignees_OfThisRepositoryOrAnother(t *testing.T) {
	t.Parallel()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"issues/5"] = jsonOf(obj{"assignees": []obj{{"login": "bob"}}})
	routes["GET /api/v1/repos/other/repo/issues/6"] = jsonOf(obj{"assignees": []obj{}})
	_, f := serve(t, routes)

	got, err := f.IssueAssignees(t.Context(), "", 5)
	require.NoError(t, err)
	assert.Equal(t, []string{"bob"}, got)

	got, err = f.IssueAssignees(t.Context(), "other/repo", 6)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)

	_, err = f.IssueAssignees(t.Context(), "norepo", 6)
	require.ErrorContains(t, err, "must be written owner/name")

	_, err = f.IssueAssignees(t.Context(), "", 9)
	require.Error(t, err)
}

func TestStackID_IsEmptyForAPullThatExists(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "pulls/5": jsonOf(pullObj(5, "a", "", "ann", "h", "main"))})

	id, err := f.StackID(t.Context(), 5)
	require.NoError(t, err)
	assert.Empty(t, id)

	_, err = f.StackID(t.Context(), 6)
	require.Error(t, err)
}

func TestAssociation_OwnerMemberCollaboratorNone(t *testing.T) {
	t.Parallel()

	issue := func(login string) http.HandlerFunc { return jsonOf(obj{"user": obj{"login": login}}) }

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"issues/1"] = issue("Owner")
	routes["GET "+apiRoot+"issues/2"] = issue("mem")
	routes["GET "+apiRoot+"issues/3"] = issue("col")
	routes["GET "+apiRoot+"issues/4"] = issue("nobody")
	routes["GET "+apiRoot+"issues/5"] = ok(`{}`)
	routes["GET "+apiRoot+"issues/6"] = issue("boom")
	routes["GET "+apiRoot+"issues/7"] = issue("orgfail")
	routes["GET /api/v1/orgs/owner/members/mem"] = answer(http.StatusNoContent, ``)
	routes["GET /api/v1/orgs/owner/members/boom"] = answer(http.StatusInternalServerError, `{}`)
	routes["GET /api/v1/orgs/owner/members/orgfail"] = answer(http.StatusNotFound, `{}`)
	routes["GET "+apiRoot+"collaborators/col"] = answer(http.StatusNoContent, ``)
	routes["GET "+apiRoot+"collaborators/orgfail"] = answer(http.StatusInternalServerError, `{}`)
	_, f := serve(t, routes)

	for number, want := range map[int]model.Association{1: model.AssociationOwner, 2: model.AssociationMember, 3: model.AssociationCollaborator, 4: model.AssociationNone} {
		got, err := f.Association(t.Context(), number)
		require.NoError(t, err)
		assert.Equal(t, want, got.Association)
		assert.Equal(t, number, got.Number)
	}

	for _, number := range []int{5, 6, 7, 8} {
		_, err := f.Association(t.Context(), number)
		require.Error(t, err, number)
	}
}

package forgejo

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestPostStatus_SendsTheContextAndState(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "statuses/{sha}": answer(http.StatusCreated, `{}`)})

	require.NoError(t, f.PostStatus(t.Context(), model.CommitStatus{SHA: testTip, Context: model.ContextGate, State: model.StatusSuccess, Description: "the gate passed"}))

	got := inst.last(t)
	assert.Equal(t, apiRoot+"statuses/"+testTip, got.path)
	assert.JSONEq(t, `{"state":"success","context":"beehest/gate","description":"the gate passed"}`, got.body)

	require.NoError(t, f.PostStatus(t.Context(), model.CommitStatus{SHA: testTip, Context: model.ContextReview, State: model.StatusPending}))
	assert.JSONEq(t, `{"state":"pending","context":"beehest/review"}`, inst.last(t).body)
}

func TestPostStatus_RefusesABadStatusBeforeAnyCall(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)

	for what, status := range map[string]model.CommitStatus{
		"a short commit id":    {SHA: "abc", Context: "c", State: model.StatusSuccess},
		"an empty context":     {SHA: testTip, Context: "", State: model.StatusSuccess},
		"a state of no status": {SHA: testTip, Context: "c", State: "warning"},
		"a long description":   {SHA: testTip, Context: "c", State: model.StatusSuccess, Description: strings.Repeat("x", maxStatusDescription+1)},
	} {
		require.Error(t, f.PostStatus(t.Context(), status), what)
	}

	assert.Empty(t, inst.requests(), "no request is sent for a status that is refused")
}

func TestPostStatus_AFailedCallIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	err := f.PostStatus(t.Context(), model.CommitStatus{SHA: testTip, Context: "c", State: model.StatusSuccess})
	require.ErrorContains(t, err, "cannot post the status c on commit "+testTip)
}

// protectionRoutes serves the branch integration/round, protected by the rule round-rule, whose answer is rule.
func protectionRoutes(rule string) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET " + apiRoot + "branches/integration/round": ok(`{"protected": true, "effective_branch_protection_name": "round-rule"}`),
		"GET " + apiRoot + "branch_protections":         ok(`[{"rule_name": "other-rule", "enable_push": true}, ` + `{"rule_name": "round-rule", ` + strings.TrimPrefix(rule, "{") + `]`),
	}
}

func TestProtection_ReadsTheEffectiveRule(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, protectionRoutes(`{"enable_push": false, "enable_status_check": true, "status_check_contexts": ["beehest/gate", "beehest/*"]}`))

	got, err := f.Protection(t.Context(), "integration/round")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{"beehest/gate", "beehest/*"}}, got)
	assert.Equal(t, apiRoot+"branch_protections", inst.last(t).path, "the rule is found in the list by the name that the branch answer gives")
}

func TestProtection_AStatusRuleThatIsOffRequiresNoContext(t *testing.T) {
	t.Parallel()

	_, f := serve(t, protectionRoutes(`{"enable_push": false, "enable_status_check": false, "status_check_contexts": ["beehest/gate"]}`))

	got, err := f.Protection(t.Context(), "integration/round")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{}}, got)
}

func TestProtection_AnUnprotectedBranchIsEmpty(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "branches/main": ok(`{"protected": false}`)})

	got, err := f.Protection(t.Context(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{RequiredStatuses: []string{}}, got)
}

func TestProtection_APushableBranchDoesNotRequireAPullRequest(t *testing.T) {
	t.Parallel()

	_, f := serve(t, protectionRoutes(`{"enable_push": true, "enable_status_check": true, "status_check_contexts": ["beehest/gate"]}`))

	got, err := f.Protection(t.Context(), "integration/round")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: false, RequiredStatuses: []string{"beehest/gate"}}, got)
}

func TestProtection_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "branches/integration/round": answer(http.StatusInternalServerError, "boom")})

	_, err := f.Protection(t.Context(), "integration/round")
	require.ErrorContains(t, err, "cannot read the branch integration/round")

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "branches/integration/round": ok(`{"protected": true, "effective_branch_protection_name": "round-rule"}`)})

	_, err = f.Protection(t.Context(), "integration/round")
	require.ErrorContains(t, err, "cannot read the rule of the branch integration/round")

	_, f = serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "branches/integration/round": ok(`{"protected": true, "effective_branch_protection_name": "round-rule"}`),
		"GET " + apiRoot + "branch_protections":         ok(`[{"rule_name": "other-rule"}]`),
	})

	_, err = f.Protection(t.Context(), "integration/round")
	require.ErrorContains(t, err, `lists no rule named "round-rule"`)

	_, f = serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "branches/integration/round": ok(`{"protected": true}`)})

	_, err = f.Protection(t.Context(), "integration/round")
	require.ErrorContains(t, err, "names no rule")
}

func TestReadStatuses_ReturnsTheStatusesOfTheContextWithTheirCreators(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "commits/{sha}/statuses": ok(`[
		{"status": "failure", "context": "beehest/gate", "description": "later", "creator": {"login": "writer"}},
		{"status": "success", "context": "ci/other", "description": "x", "creator": {"login": "someone"}},
		{"status": "success", "context": "beehest/gate", "description": "first", "creator": {"login": "intruder"}}]`)})

	got, err := f.ReadStatuses(t.Context(), testTip, "beehest/gate")

	require.NoError(t, err)
	assert.Equal(t, []model.PostedStatus{
		{CommitStatus: model.CommitStatus{SHA: testTip, Context: "beehest/gate", State: model.StatusFailure, Description: "later"}, Creator: "writer"},
		{CommitStatus: model.CommitStatus{SHA: testTip, Context: "beehest/gate", State: model.StatusSuccess, Description: "first"}, Creator: "intruder"},
	}, got)
	assert.Equal(t, apiRoot+"commits/"+testTip+"/statuses", inst.last(t).path)
	assert.Contains(t, inst.last(t).query, "sort=recentupdate", "the newest status comes first")
}

func TestReadStatuses_ACommitWithNoStatusGivesAnEmptyList(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "commits/{sha}/statuses": ok(`[]`)})

	got, err := f.ReadStatuses(t.Context(), testTip, "beehest/gate")

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestReadStatuses_RefusesAShortCommitIdBeforeAnyCall(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)

	_, err := f.ReadStatuses(t.Context(), "abc", "beehest/gate")

	require.Error(t, err)
	assert.Empty(t, inst.requests())
}

func TestReadStatuses_AFailedCallIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	_, err := f.ReadStatuses(t.Context(), testTip, "beehest/gate")

	require.ErrorContains(t, err, "beehest/gate")
}

// statusPages serves the statuses of a commit in pages of the page size: the rows of page one, then the rows of page two. A page that holds fewer rows than the page size is the last.
func statusPages(first, second string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := second
		if r.URL.Query().Get("page") == "1" {
			body = first
		}

		ok(body)(w, r)
	}
}

// fullPage is a page of the page size that holds the row as its first row and rows of another context after it.
func fullPage(row string) string {
	filler := `{"status": "success", "context": "ci/other", "description": "x", "creator": {"login": "someone"}}`
	rows := []string{row}

	for len(rows) < pageSize {
		rows = append(rows, filler)
	}

	return "[" + strings.Join(rows, ",") + "]"
}

func TestReadStatuses_AStatusOnTheSecondPageIsRead(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "commits/{sha}/statuses": statusPages(
		fullPage(`{"status": "success", "context": "ci/other", "description": "x", "creator": {"login": "someone"}}`),
		`[{"status": "success", "context": "beehest/gate", "description": "deciding", "creator": {"login": "writer"}}]`,
	)})

	got, err := f.ReadStatuses(t.Context(), testTip, "beehest/gate")

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "deciding", got[0].Description)
	assert.Equal(t, "writer", got[0].Creator)
}

func TestReadStatuses_ANewerStatusOnPageOneComesBeforeAnOlderOneOnPageTwo(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "commits/{sha}/statuses": statusPages(
		fullPage(`{"status": "failure", "context": "beehest/gate", "description": "newer", "creator": {"login": "writer"}}`),
		`[{"status": "success", "context": "beehest/gate", "description": "older", "creator": {"login": "writer"}}]`,
	)})

	got, err := f.ReadStatuses(t.Context(), testTip, "beehest/gate")

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"newer", "older"}, []string{got[0].Description, got[1].Description})
}

func TestProtection_ReadsTheApprovalCountAndTheStaleRuleAndReportsNoThreadRule(t *testing.T) {
	t.Parallel()

	_, f := serve(t, protectionRoutes(`{"enable_push": false, "required_approvals": 2, "dismiss_stale_approvals": true}`))

	got, err := f.Protection(t.Context(), "integration/round")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{}, Approvals: 2, DismissStale: true}, got)
	assert.False(t, got.ThreadResolution, "the instance has no rule for resolved threads, so it is never reported as satisfied")
}

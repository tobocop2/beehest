package github_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestStatuses_ConformsToTheStatusesRules(t *testing.T) {
	t.Parallel()

	rules := toJSON(t, []any{[]fields{
		{"type": "deletion"},
		{"type": "pull_request", "parameters": fields{"required_approving_review_count": 1, "required_review_thread_resolution": false, "dismiss_stale_reviews_on_push": false}},
		{"type": "pull_request", "parameters": fields{"required_approving_review_count": forgetest.StatusApprovals, "required_review_thread_resolution": true, "dismiss_stale_reviews_on_push": true}},
		{"type": "required_status_checks", "parameters": fields{"required_status_checks": []fields{{"context": forgetest.StatusGate}, {"context": forgetest.StatusReview}}}},
		{"type": "required_status_checks", "parameters": fields{"required_status_checks": []fields{{"context": forgetest.StatusGate}}}},
	}})

	run := &proctest.Scripted{}
	run.Plan("", "api", "-X", "POST", "repos/owner/name/statuses/"+forgetest.StatusCommit)
	run.Plan(toJSON(t, []any{[]fields{
		{"state": "success", "context": forgetest.StatusReview, "description": "other", "creator": fields{"login": "bot"}},
		{"state": "success", "context": forgetest.StatusGate, "description": "the gate passed", "creator": fields{"login": "bot"}},
	}}), "api", "--paginate", "--slurp", "repos/owner/name/commits/"+forgetest.StatusCommit+"/statuses")
	run.Plan(rules, "api", "--paginate", "--slurp", "repos/owner/name/rules/branches/"+forgetest.StatusBranch)
	forgetest.CheckStatuses(t, newForge(t, repo, run))

	down, _ := failing(t, "boom")
	forgetest.CheckStatusesFails(t, down)
}

func TestPostStatus_PostsTheContextTheStateAndTheDescriptionToTheCommit(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	err := f.PostStatus(context.Background(), model.CommitStatus{SHA: tip, Context: "beehest/gate", State: model.StatusSuccess, Description: "passed"})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"api", "-X", "POST", "repos/" + repo + "/statuses/" + tip, "-f", "state=success", "-f", "context=beehest/gate", "-f", "description=passed"}}, run.Calls)
}

func TestPostStatus_AnEmptyDescriptionSendsNoDescriptionField(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	require.NoError(t, f.PostStatus(context.Background(), model.CommitStatus{SHA: tip, Context: "beehest/review", State: model.StatusPending}))
	assert.Equal(t, [][]string{{"api", "-X", "POST", "repos/" + repo + "/statuses/" + tip, "-f", "state=pending", "-f", "context=beehest/review"}}, run.Calls)
}

func TestPostStatus_RefusesAStatusThatStandsForNoCommitBeforeGhRuns(t *testing.T) {
	t.Parallel()

	good := model.CommitStatus{SHA: tip, Context: "beehest/gate", State: model.StatusSuccess}
	short, noContext, badState, long := good, good, good, good
	short.SHA = tip[:7]
	noContext.Context = ""
	badState.State = "done"
	long.Description = strings.Repeat("x", 141)

	cases := map[string]model.CommitStatus{"a short commit id": short, "no context": noContext, "an unknown state": badState, "a long description": long}

	for name, status := range cases {
		f, run := fixed(t, "")

		require.Error(t, f.PostStatus(context.Background(), status), name)
		assert.Empty(t, run.Calls, name)
	}
}

func TestPostStatus_AFailedPostIsARefusalThatKeepsTheMessageOfTheForge(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "gh: Resource not accessible (HTTP 403)")

	err := f.PostStatus(context.Background(), model.CommitStatus{SHA: tip, Context: "beehest/gate", State: model.StatusSuccess})
	require.ErrorAs(t, err, new(*forge.Error))
	require.ErrorContains(t, err, "cannot post the status beehest/gate on commit "+tip)
	assert.ErrorContains(t, err, "Resource not accessible (HTTP 403)")
}

func TestProtection_ABranchWithNoRuleHasAnEmptyProtectionAndNoError(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "[[]]")

	got, err := f.Protection(context.Background(), "integration/r2")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: false, RequiredStatuses: []string{}}, got)
	assert.Equal(t, [][]string{{"api", "--paginate", "--slurp", "repos/" + repo + "/rules/branches/integration/r2"}}, run.Calls)
}

func TestProtection_ARuleOtherThanTheTwoIsNotAPullRequestRule(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `[[{"type":"deletion"},{"type":"non_fast_forward"}]]`)

	got, err := f.Protection(context.Background(), "main")
	require.NoError(t, err)
	assert.False(t, got.PullRequest)
	assert.Empty(t, got.RequiredStatuses)
}

func TestProtection_AnAnswerThatIsNotAListOfRulesIsARefusalNeverAnEmptyProtection(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `{"message":"nope"}`)

	_, err := f.Protection(context.Background(), "main")
	require.ErrorContains(t, err, "cannot read the rules of the branch main")
}

func TestReadStatuses_ReturnsTheStatusesOfTheContextNewestFirstWithTheirCreators(t *testing.T) {
	t.Parallel()

	page := toJSON(t, []any{[]fields{
		{"state": "failure", "context": "beehest/gate", "description": "later", "creator": fields{"login": "writer"}},
		{"state": "success", "context": "ci/other", "description": "x", "creator": fields{"login": "someone"}},
		{"state": "success", "context": "beehest/gate", "description": "first", "creator": fields{"login": "intruder"}},
	}})
	run := &proctest.Scripted{}
	run.Plan(page, "api", "--paginate", "--slurp", "repos/"+repo+"/commits/"+tip+"/statuses")
	f := newForge(t, repo, run)

	got, err := f.ReadStatuses(context.Background(), tip, "beehest/gate")

	require.NoError(t, err)
	assert.Equal(t, []model.PostedStatus{
		{CommitStatus: model.CommitStatus{SHA: tip, Context: "beehest/gate", State: model.StatusFailure, Description: "later"}, Creator: "writer"},
		{CommitStatus: model.CommitStatus{SHA: tip, Context: "beehest/gate", State: model.StatusSuccess, Description: "first"}, Creator: "intruder"},
	}, got)
}

func TestReadStatuses_ACommitWithNoStatusOfTheContextGivesAnEmptyList(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, toJSON(t, []any{[]fields{}}))

	got, err := f.ReadStatuses(context.Background(), tip, "beehest/gate")

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestReadStatuses_RefusesAShortCommitIdBeforeGhRuns(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	_, err := f.ReadStatuses(context.Background(), tip[:7], "beehest/gate")

	require.Error(t, err)
	assert.Empty(t, run.Calls)
}

func TestReadStatuses_AFailedReadIsARefusalThatKeepsTheMessageOfTheForge(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "gh: Not Found (HTTP 404)")

	_, err := f.ReadStatuses(context.Background(), tip, "beehest/gate")

	require.ErrorContains(t, err, "cannot read the status beehest/gate on commit "+tip)
}

func TestReadStatuses_AStatusOnTheSecondPageIsRead(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, []any{
		[]fields{{"state": "success", "context": "ci/other", "description": "x", "creator": fields{"login": "someone"}}},
		[]fields{{"state": "success", "context": "beehest/gate", "description": "deciding", "creator": fields{"login": "writer"}}},
	}), "api", "--paginate", "--slurp", "repos/"+repo+"/commits/"+tip+"/statuses")
	f := newForge(t, repo, run)

	got, err := f.ReadStatuses(context.Background(), tip, "beehest/gate")

	require.NoError(t, err)
	assert.Equal(t, []model.PostedStatus{
		{CommitStatus: model.CommitStatus{SHA: tip, Context: "beehest/gate", State: model.StatusSuccess, Description: "deciding"}, Creator: "writer"},
	}, got)
}

func TestReadStatuses_ANewerStatusOnThePageOneComesBeforeAnOlderOneOnPageTwo(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, []any{
		[]fields{{"state": "failure", "context": "beehest/gate", "description": "newer", "creator": fields{"login": "writer"}}},
		[]fields{{"state": "success", "context": "beehest/gate", "description": "older", "creator": fields{"login": "writer"}}},
	}), "api", "--paginate", "--slurp", "repos/"+repo+"/commits/"+tip+"/statuses")
	f := newForge(t, repo, run)

	got, err := f.ReadStatuses(context.Background(), tip, "beehest/gate")

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"newer", "older"}, []string{got[0].Description, got[1].Description}, "the order of the forge is kept across pages")
}

func TestProtection_ReadsTheApprovalCountTheThreadRuleAndTheStaleRuleOfAPullRequestRule(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `[[{"type":"pull_request","parameters":{"required_approving_review_count":3,"required_review_thread_resolution":true,"dismiss_stale_reviews_on_push":true}}]]`)

	got, err := f.Protection(context.Background(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{}, Approvals: 3, ThreadResolution: true, DismissStale: true}, got)
}

func TestProtection_AFieldOfAPullRequestRuleThatIsOffOrAbsentStaysOff(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `[[{"type":"pull_request","parameters":{"required_approving_review_count":0}}]]`)

	got, err := f.Protection(context.Background(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{}}, got)
}

func TestProtection_TwoPullRequestRulesTakeTheLargerCountAndEitherFlag(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `[[{"type":"pull_request","parameters":{"required_approving_review_count":2,"dismiss_stale_reviews_on_push":true}},`+
		`{"type":"pull_request","parameters":{"required_approving_review_count":1,"required_review_thread_resolution":true}}]]`)

	got, err := f.Protection(context.Background(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{}, Approvals: 2, ThreadResolution: true, DismissStale: true}, got)
}

func TestProtection_AnApprovalCountOnAnotherRuleIsNotRead(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `[[{"type":"deletion","parameters":{"required_approving_review_count":5,"dismiss_stale_reviews_on_push":true}}]]`)

	got, err := f.Protection(context.Background(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{RequiredStatuses: []string{}}, got)
}

func TestProtection_AFlagOfTheFirstPullRequestRuleSurvivesALaterRuleThatLeavesItOff(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, `[[{"type":"pull_request","parameters":{"required_approving_review_count":1,"required_review_thread_resolution":true,"dismiss_stale_reviews_on_push":true}},`+
		`{"type":"pull_request","parameters":{"required_approving_review_count":0}}]]`)

	got, err := f.Protection(context.Background(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{}, Approvals: 1, ThreadResolution: true, DismissStale: true}, got)
}

package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	mrSeven  = projectRead + "/merge_requests/7 --hostname"
	mrPath   = "/merge_requests/7"
	sevenMR  = `{"iid":7,"title":"Add it","description":"Closes #5","state":"opened","sha":"` + commitA + `","source_branch":"feat","target_branch":"main","author":{"username":"alice"},"head_pipeline":{"id":9}}`
	notFound = "glab: 404 Not Found"
)

func sevenRun() *fakeGlab {
	run := &fakeGlab{}
	run.on(sevenMR, mrSeven)

	return run
}

func TestReviews_AreTheApprovalsWithNoCommit(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"approved_by":[{"user":{"username":"carol"},"approved_at":"2026-02-02T00:00:00Z"},{"user":{"username":"dave"}}]}`, mrPath+"/approvals")

	got, err := newForge(t, run).Reviews(t.Context(), 7)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "carol", got[0].User.Login)
	assert.Equal(t, model.ReviewApproved, got[0].State)
	assert.NotNil(t, got[0].SubmittedAt)
	assert.Nil(t, got[1].SubmittedAt)
	assert.Empty(t, got[1].CommitID)
}

func TestReviews_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(notFound, "/approvals")

	_, err := newForge(t, run).Reviews(t.Context(), 7)
	require.ErrorContains(t, err, "could not read the reviews of pull request 7")
}

func TestPRBody_IsTheDescription(t *testing.T) {
	t.Parallel()

	got, err := newForge(t, sevenRun()).PRBody(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, "Closes #5", got)
}

func TestPRBody_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(notFound, mrPath)

	_, err := newForge(t, run).PRBody(t.Context(), 7)
	require.ErrorContains(t, err, "cannot read the body of pull request 7")
}

func TestPRView_FillsEachFieldFromItsOwnRead(t *testing.T) {
	t.Parallel()

	run := sevenRun()
	run.on(`{"approved_by":[{"user":{"username":"carol"}}]}`, mrPath+"/approvals")
	run.on(`[{"notes":[{"id":1,"body":"talk","author":{"username":"bob"},"created_at":"2026-02-01T00:00:00Z"}]},{"notes":[{"id":2,"system":true,"body":"x"}]}]`, mrPath+"/discussions")
	run.on(`[{"id":"c1","title":"one","message":"one\n\nthe body","committed_date":"2026-02-01T00:00:00Z","author_email":"a@x.org"}]`, mrPath+"/commits")
	run.on(`[{"new_path":"a.go"},{"new_path":"b.go"}]`, mrPath+"/diffs")

	got, err := newForge(t, run).PRView(t.Context(), 7, "number", "title", "reviews", "comments", "commits", "files", "reviews")
	require.NoError(t, err)
	assert.Equal(t, 7, got.Number)
	assert.Equal(t, "Add it", got.Title)
	assert.Len(t, got.Reviews, 1)
	assert.Len(t, got.Comments, 1)
	assert.Len(t, got.Commits, 1)
	assert.Len(t, got.Files, 2)
}

func TestPRView_RefusesAFieldThatGitLabCannotGive(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}

	_, err := newForge(t, run).PRView(t.Context(), 7, "number", "statusCheckRollup")
	require.ErrorContains(t, err, `"statusCheckRollup"`)
	assert.Empty(t, run.Calls)
}

func TestPRView_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, field, failing, message string }{
		{"the merge request", "number", mrSeven, "cannot read pull request 7 (number)"},
		{"the reviews", "reviews", "/approvals", "could not read the reviews"},
		{"the comments", "comments", "/discussions", "could not read the comments"},
		{"the commits", "commits", "/commits", "cannot read the commits"},
		{"the files", "files", "/diffs", "cannot read the files"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := sevenRun()
			run.fail(notFound, tc.failing)

			_, err := newForge(t, run).PRView(t.Context(), 7, tc.field)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestPullRead_ReadsTheFactsOfOneMergeRequest(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"iid":7,"description":"Closes #5","state":"opened","draft":false,"sha":"`+commitA+`","source_branch":"feat","target_branch":"main","author":{"username":"alice"},"assignees":[],"labels":[],"reviewers":[]}`, mrSeven)

	got, err := newForge(t, run).PullRead(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, "OPEN", got.State)
	assert.Equal(t, commitA, got.Head)
	assert.Equal(t, "alice", got.Author)
}

func TestPullRead_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(notFound, mrPath)

	_, err := newForge(t, run).PullRead(t.Context(), 7)
	require.Error(t, err)
}

func TestPRList_ListsTheRowsThatTheFlagsSelect(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[{"iid":7,"state":"opened"},{"iid":8,"state":"merged"}]`, "/merge_requests?")

	got, err := newForge(t, run).PRList(t.Context(), 10, "--state", "all", "--json", "number,state")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, 8, got[1].Number)
	assert.Contains(t, run.Calls[0][1], "state=all")
}

func TestPRList_RefusesWhatItCannotTranslateOrProve(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, answer, message string
		args                  []string
	}{
		{"a flag it lacks", `[]`, "cannot read the list flag", []string{"--web", "x", "--json", "number"}},
		{"a list that may be cut off", `[{"iid":7},{"iid":8}]`, "may be cut off", []string{"--json", "number"}},
		{"a read that fails", ``, "cannot list pull requests", []string{"--json", "number"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			if tc.answer == "" {
				run.fail("glab: 500 Server Error", "/merge_requests?")
			} else {
				run.on(tc.answer, "/merge_requests?")
			}

			_, err := newForge(t, run).PRList(t.Context(), 2, tc.args...)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestPRChecks_AreTheJobsOfTheHeadPipeline(t *testing.T) {
	t.Parallel()

	jobs := `[` +
		`{"name":"a","status":"success"},{"name":"b","status":"failed"},{"name":"c","status":"failed","allow_failure":true},` +
		`{"name":"d","status":"canceled"},{"name":"e","status":"skipped"},{"name":"f","status":"manual"},{"name":"g","status":"running","stage":"test","web_url":"https://x/jobs/1"}]`
	run := sevenRun()
	run.on(jobs, "/pipelines/9/jobs")

	got, err := newForge(t, run).PRChecks(t.Context(), 7)
	require.NoError(t, err)

	buckets := make([]model.CheckBucket, len(got))
	for i, one := range got {
		buckets[i] = one.Bucket
	}

	assert.Equal(t, []model.CheckBucket{model.CheckPass, model.CheckFail, model.CheckSkipping, model.CheckCancel, model.CheckSkipping, model.CheckSkipping, model.CheckPending}, buckets)
	assert.Equal(t, "test", got[6].Workflow)
	assert.Equal(t, "https://x/jobs/1", got[6].Link)
}

func TestPRChecks_AMergeRequestWithNoPipelineHasNoChecks(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"iid":7}`, mrSeven)

	got, err := newForge(t, run).PRChecks(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []model.Check{}, got)
}

func TestPRChecks_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	for _, failing := range []string{mrSeven, "/pipelines/9/jobs"} {
		run := sevenRun()
		run.fail(notFound, failing)

		_, err := newForge(t, run).PRChecks(t.Context(), 7)
		require.ErrorContains(t, err, "cannot read the checks of pull request 7")
	}
}

func TestOpenChangeRequests_AreTheStandingRequestForChanges(t *testing.T) {
	t.Parallel()

	asked := &fakeGlab{}
	asked.on(`{"iid":7,"sha":"`+commitA+`","detailed_merge_status":"requested_changes"}`, mrSeven)

	got, err := newForge(t, asked).OpenChangeRequests(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []model.ChangeRequest{{Login: "a reviewer", Commit: commitA}}, got)

	quiet := &fakeGlab{}
	quiet.on(`{"iid":7,"detailed_merge_status":"mergeable"}`, mrSeven)

	got, err = newForge(t, quiet).OpenChangeRequests(t.Context(), 7)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestOpenChangeRequests_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(notFound, mrPath)

	_, err := newForge(t, run).OpenChangeRequests(t.Context(), 7)
	require.ErrorContains(t, err, "could not read the reviews of pull request 7")
}

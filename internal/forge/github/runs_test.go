package github_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// restRun is one run of the REST list: a run of the workflow file ci.yml at the commit abc.
func restRun(id int, status, event, headRepo string) string {
	return fmt.Sprintf(`{"id":%d,"path":".github/workflows/ci.yml","head_sha":"abc","status":%q,"conclusion":null,"event":%q,"head_repository":{"full_name":%q}}`, id, status, event, headRepo)
}

// runList is the answer of `gh api --paginate --slurp` for a run list: a list of pages.
func runList(pages ...string) string {
	out := make([]string, len(pages))
	for i, page := range pages {
		out[i] = `{"total_count":1,"workflow_runs":[` + page + `]}`
	}

	return "[" + strings.Join(out, ",") + "]"
}

// runListCall is the call that lists the runs of the branch topic that match one filter.
func runListCall(filter string) []string {
	return []string{"api", "--paginate", "--slurp", "repos/" + repo + "/actions/runs?branch=topic&per_page=100&" + filter}
}

func TestWorkflowRuns_ReadsEveryPageOfTheRunsThatHaveNotEndedAndOfTheTip(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, runList(restRun(9, "queued", "push", repo), restRun(8, "in_progress", "pull_request", strings.ToUpper(repo))))

	got, err := f.WorkflowRuns(t.Context(), "topic", "abc")

	require.NoError(t, err)
	assert.Equal(t, []model.WorkflowRun{
		{ID: 9, Workflow: ".github/workflows/ci.yml", HeadSHA: "abc", Status: "queued"},
		{ID: 8, Workflow: ".github/workflows/ci.yml", HeadSHA: "abc", Status: "in_progress"},
	}, got, "both pages are read, and a run that two filters list is listed once")
	assert.Equal(t, [][]string{
		runListCall("status=requested"), runListCall("status=waiting"), runListCall("status=pending"), runListCall("status=queued"), runListCall("status=in_progress"),
		runListCall("head_sha=abc"),
	}, run.Calls, "no call lists the runs that ended at another commit")
}

func TestWorkflowRuns_WithNoTipReadsNoRunThatEnded(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, runList(""))

	got, err := f.WorkflowRuns(t.Context(), "topic", "")

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Len(t, run.Calls, 5)
}

func TestWorkflowRuns_LeavesOutARunOfAForkAndOfAnotherEvent(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, runList(strings.Join([]string{
		restRun(1, "queued", "pull_request", "someone/fork"),
		restRun(2, "queued", "schedule", repo),
		restRun(3, "queued", "workflow_dispatch", repo),
		restRun(4, "queued", "pull_request_target", repo),
		restRun(5, "queued", "push", ""),
		restRun(6, "queued", "push", repo),
	}, ",")))

	got, err := f.WorkflowRuns(t.Context(), "topic", "")

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(6), got[0].ID)
}

func TestWorkflowRuns_RefusesAFailedReadAndABadAnswer(t *testing.T) {
	t.Parallel()

	down, _ := failing(t, "HTTP 502")
	_, err := down.WorkflowRuns(t.Context(), "topic", "")
	require.ErrorContains(t, err, "cannot list the workflow runs of branch topic")

	bad, _ := fixed(t, `{"not":"a list"}`)
	_, err = bad.WorkflowRuns(t.Context(), "topic", "")
	require.ErrorContains(t, err, "cannot list the workflow runs of branch topic")
}

func TestBranchTip_ReadsTheCommitOfTheBranch(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "abc\n")

	got, err := f.BranchTip(t.Context(), "integration/r#1")

	require.NoError(t, err)
	assert.Equal(t, "abc", got)
	assert.Equal(t, [][]string{{"api", "repos/" + repo + "/git/ref/heads/integration/r%231", "--jq", ".object.sha"}}, run.Calls)

	down, _ := failing(t, "HTTP 404")
	_, err = down.BranchTip(t.Context(), "topic")
	require.ErrorContains(t, err, "cannot read the tip of branch topic")

	empty, _ := fixed(t, "\n")
	_, err = empty.BranchTip(t.Context(), "topic")
	require.ErrorContains(t, err, "the forge gave no commit")
}

func TestCancelRun_CancelsOneRun(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	require.NoError(t, f.CancelRun(t.Context(), 42))
	assert.Equal(t, [][]string{{"run", "cancel", "42", "--repo", repo}}, run.Calls)

	down, _ := failing(t, "HTTP 409")
	require.ErrorContains(t, down.CancelRun(t.Context(), 42), "cannot cancel workflow run 42")
}

func TestRerunRun_RerunsOneRun(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	require.NoError(t, f.RerunRun(t.Context(), 42))
	assert.Equal(t, [][]string{{"run", "rerun", "42", "--repo", repo}}, run.Calls)

	down, _ := failing(t, "HTTP 403")
	require.ErrorContains(t, down.RerunRun(t.Context(), 42), "cannot rerun workflow run 42")
}

func TestActiveWorkflows_CountsTheWorkflowsThatAreActive(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, `[{"state":"active"},{"state":"disabled_manually"},{"state":"active"}]`)

	got, err := f.ActiveWorkflows(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 2, got)
	assert.Equal(t, [][]string{{"workflow", "list", "--repo", repo, "--limit", "100", "--json", "state"}}, run.Calls)
}

func TestActiveWorkflows_RefusesAFailedReadABadAnswerAndAListThatMayBeCutOff(t *testing.T) {
	t.Parallel()

	down, _ := failing(t, "HTTP 502")
	_, err := down.ActiveWorkflows(t.Context())
	require.ErrorContains(t, err, "cannot list the workflows of "+repo)

	bad, _ := fixed(t, `{"not":"a list"}`)
	_, err = bad.ActiveWorkflows(t.Context())
	require.ErrorContains(t, err, "cannot list the workflows of "+repo)

	full, _ := fixed(t, "["+strings.Repeat(`{"state":"active"},`, 99)+`{"state":"active"}]`)
	_, err = full.ActiveWorkflows(t.Context())
	require.ErrorContains(t, err, "may be cut off")

	none, _ := fixed(t, `[]`)
	got, err := none.ActiveWorkflows(t.Context())
	require.NoError(t, err)
	assert.Zero(t, got)
}

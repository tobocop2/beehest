package github_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const conclusionCanceled = "cancelled" //nolint:misspell // GitHub's spelling of the conclusion

func TestWorkflowRuns_ReadsTheRunsOfABranch(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, `[{"databaseId":9,"headSha":"abc","status":"completed","conclusion":"`+conclusionCanceled+`","workflowName":"ci"},{"databaseId":8,"headSha":"abc","status":"queued","conclusion":"","workflowName":"docs"}]`)

	got, err := f.WorkflowRuns(t.Context(), "topic")

	require.NoError(t, err)
	assert.Equal(t, []model.WorkflowRun{
		{ID: 9, Workflow: "ci", HeadSHA: "abc", Status: "completed", Conclusion: conclusionCanceled},
		{ID: 8, Workflow: "docs", HeadSHA: "abc", Status: "queued"},
	}, got)
	assert.Equal(t, [][]string{{"run", "list", "--repo", repo, "--branch", "topic", "--limit", "200", "--json", "databaseId,headSha,status,conclusion,workflowName"}}, run.Calls)
}

func TestWorkflowRuns_RefusesAFailedReadABadAnswerAndAListThatMayBeCutOff(t *testing.T) {
	t.Parallel()

	down, _ := failing(t, "HTTP 502")
	_, err := down.WorkflowRuns(t.Context(), "topic")
	require.ErrorContains(t, err, "cannot list the workflow runs of branch topic")

	bad, _ := fixed(t, `{"not":"a list"}`)
	_, err = bad.WorkflowRuns(t.Context(), "topic")
	require.ErrorContains(t, err, "cannot list the workflow runs of branch topic")

	full, _ := fixed(t, "["+strings.Repeat(`{"databaseId":1,"headSha":"a","status":"completed","conclusion":"success","workflowName":"ci"},`, 199)+`{"databaseId":1,"headSha":"a","status":"completed","conclusion":"success","workflowName":"ci"}]`)
	_, err = full.WorkflowRuns(t.Context(), "topic")
	require.ErrorContains(t, err, "may be cut off")

	short, _ := fixed(t, "["+strings.Repeat(`{"databaseId":1,"headSha":"a","status":"completed","conclusion":"success","workflowName":"ci"},`, 198)+`{"databaseId":1,"headSha":"a","status":"completed","conclusion":"success","workflowName":"ci"}]`)
	got, err := short.WorkflowRuns(t.Context(), "topic")
	require.NoError(t, err)
	assert.Len(t, got, 199)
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

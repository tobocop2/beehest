package ciruns_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/model"
)

var errDown = errors.New("forge down")

// fakeRuns serves a list of runs and records each write. A field that names an error makes that call fail.
type fakeRuns struct {
	workflows int
	runs      []model.WorkflowRun
	listed    []string
	cancelled []int64
	rerun     []int64
	countErr  error
	listErr   error
	cancelErr error
	rerunErr  error
}

func (f *fakeRuns) ActiveWorkflows(context.Context) (int, error) { return f.workflows, f.countErr }

func (f *fakeRuns) WorkflowRuns(_ context.Context, branch string) ([]model.WorkflowRun, error) {
	f.listed = append(f.listed, branch)

	return f.runs, f.listErr
}

func (f *fakeRuns) CancelRun(_ context.Context, id int64) error {
	f.cancelled = append(f.cancelled, id)

	return f.cancelErr
}

func (f *fakeRuns) RerunRun(_ context.Context, id int64) error {
	f.rerun = append(f.rerun, id)

	return f.rerunErr
}

func queued(id int64, sha string) model.WorkflowRun {
	return model.WorkflowRun{ID: id, Workflow: "ci", HeadSHA: sha, Status: "queued"}
}

func TestSweep_CancelsTheActiveRunsOfALaneAndListsThem(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "a"), {ID: 2, Workflow: "ci", HeadSHA: "a", Status: "completed", Conclusion: "success"}, queued(3, "a")}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "topic", Kind: ciruns.Lane})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Cancelled: []int64{1, 3}, Rerun: []int64{}}, got)
	assert.Equal(t, []int64{1, 3}, f.cancelled)
	assert.Equal(t, []string{"topic"}, f.listed)
}

func TestSweep_StartsTheCancelledTipRunOfTheIntegrationBranchWhenTheGateIsGreen(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{{ID: 4, Workflow: "ci", HeadSHA: "tip", Status: "completed", Conclusion: "cancelled"}}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "integration/r1", Kind: ciruns.Integration, Tip: "tip", GateGreen: true})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Cancelled: []int64{}, Rerun: []int64{4}}, got)
	assert.Equal(t, []int64{4}, f.rerun)
	assert.Empty(t, f.cancelled)
}

func TestSweep_ATrunkRunIsNeverWritten(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "a")}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "main", Kind: ciruns.Trunk})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Cancelled: []int64{}, Rerun: []int64{}}, got)
	assert.Empty(t, f.cancelled)
}

func TestSweep_ARepositoryWithNoActiveWorkflowReadsNoRunAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 0, runs: []model.WorkflowRun{queued(1, "a")}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "topic", Kind: ciruns.Lane})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Cancelled: []int64{}, Rerun: []int64{}}, got)
	assert.Empty(t, f.listed)
	assert.Empty(t, f.cancelled)
}

func TestSweep_AFailedReadOrWriteEndsTheSweepWithTheErrorAndWhatItDid(t *testing.T) {
	t.Parallel()

	req := ciruns.Request{Branch: "integration/r1", Kind: ciruns.Integration, Tip: "tip", GateGreen: true}
	cancelled := []model.WorkflowRun{queued(1, "old"), {ID: 2, Workflow: "docs", HeadSHA: "tip", Status: "completed", Conclusion: "cancelled"}}

	tests := []struct {
		name string
		f    *fakeRuns
		want ciruns.Result
		text string
	}{
		{"the count", &fakeRuns{workflows: 1, countErr: errDown}, ciruns.Result{Cancelled: []int64{}, Rerun: []int64{}}, "forge down"},
		{"the list", &fakeRuns{workflows: 1, listErr: errDown}, ciruns.Result{Cancelled: []int64{}, Rerun: []int64{}}, "forge down"},
		{"the cancel", &fakeRuns{workflows: 1, runs: cancelled, cancelErr: errDown}, ciruns.Result{Cancelled: []int64{}, Rerun: []int64{}}, "cancel workflow run 1 of branch integration/r1"},
		{"the rerun", &fakeRuns{workflows: 1, runs: cancelled, rerunErr: errDown}, ciruns.Result{Cancelled: []int64{1}, Rerun: []int64{}}, "rerun workflow run 2 of branch integration/r1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := ciruns.Sweep(t.Context(), tc.f, req)

			require.ErrorIs(t, err, errDown)
			assert.ErrorContains(t, err, tc.text)
			assert.Equal(t, tc.want, got)
		})
	}
}

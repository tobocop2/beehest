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

var (
	errDown     = errors.New("forge down")
	errListDown = errors.New("list down")
)

// fakeRuns serves a list of runs and records each write. A field that names an error makes that call fail.
type fakeRuns struct {
	workflows int
	runs      []model.WorkflowRun
	listed    []string
	canceled  []int64
	rerun     []int64
	countErr  error
	listErr   error
	cancelErr error
	rerunErr  error
	// refuses is the id of the run whose cancel fails. after and rereadErr are what the list answers once a cancel was asked.
	refuses   int64
	after     []model.WorkflowRun
	rereadErr error
	// tipNow is the commit at the tip of the branch. When empty the branch is at the tip that the list was asked for. tipErr fails the read of the tip.
	tipNow string
	tipErr error
	asked  []string
}

func (f *fakeRuns) BranchTip(context.Context, string) (string, error) {
	if f.tipNow != "" || f.tipErr != nil {
		return f.tipNow, f.tipErr
	}

	return f.asked[len(f.asked)-1], nil
}

func (f *fakeRuns) ActiveWorkflows(context.Context) (int, error) { return f.workflows, f.countErr }

func (f *fakeRuns) WorkflowRuns(_ context.Context, branch, tip string) ([]model.WorkflowRun, error) {
	f.listed = append(f.listed, branch)
	f.asked = append(f.asked, tip)

	if len(f.canceled) > 0 && f.rereadErr != nil {
		return nil, f.rereadErr
	}

	if len(f.canceled) > 0 && f.after != nil {
		return f.after, nil
	}

	return f.runs, f.listErr
}

func (f *fakeRuns) CancelRun(_ context.Context, id int64) error {
	f.canceled = append(f.canceled, id)

	if id == f.refuses {
		return errDown
	}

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
	assert.Equal(t, ciruns.Result{Canceled: []int64{1, 3}, Rerun: []int64{}}, got)
	assert.Equal(t, []int64{1, 3}, f.canceled)
	assert.Equal(t, []string{"topic"}, f.listed)
}

func TestSweep_StartsTheCanceledTipRunOfTheIntegrationBranchWhenTheGateIsGreen(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{{ID: 4, Workflow: "ci", HeadSHA: "tip", Status: "completed", Conclusion: conclusionCanceled}}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "integration/r1", Kind: ciruns.Integration, Tip: "tip", GateGreen: true})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Canceled: []int64{}, Rerun: []int64{4}}, got)
	assert.Equal(t, []int64{4}, f.rerun)
	assert.Empty(t, f.canceled)
}

func TestSweep_ATrunkRunIsNeverWritten(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "a")}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "main", Kind: ciruns.Trunk})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Canceled: []int64{}, Rerun: []int64{}}, got)
	assert.Empty(t, f.canceled)
}

func TestSweep_ARepositoryWithNoActiveWorkflowReadsNoRunAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 0, runs: []model.WorkflowRun{queued(1, "a")}}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "topic", Kind: ciruns.Lane})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Canceled: []int64{}, Rerun: []int64{}}, got)
	assert.Empty(t, f.listed)
	assert.Empty(t, f.canceled)
}

func TestSweep_AFailedReadOrWriteEndsTheSweepWithTheErrorAndWhatItDid(t *testing.T) {
	t.Parallel()

	req := ciruns.Request{Branch: "integration/r1", Kind: ciruns.Integration, Tip: "tip", GateGreen: true}
	canceled := []model.WorkflowRun{queued(1, "old"), {ID: 2, Workflow: "docs", HeadSHA: "tip", Status: "completed", Conclusion: conclusionCanceled}}

	tests := []struct {
		name string
		f    *fakeRuns
		want ciruns.Result
		text string
	}{
		{"the count", &fakeRuns{workflows: 1, countErr: errDown}, ciruns.Result{Canceled: []int64{}, Rerun: []int64{}}, "forge down"},
		{"the list", &fakeRuns{workflows: 1, listErr: errDown}, ciruns.Result{Canceled: []int64{}, Rerun: []int64{}}, "forge down"},
		{"the cancel", &fakeRuns{workflows: 1, runs: canceled, cancelErr: errDown}, ciruns.Result{Canceled: []int64{}, Rerun: []int64{}}, "cancel workflow run 1 of branch integration/r1"},
		{"the rerun", &fakeRuns{workflows: 1, runs: canceled, rerunErr: errDown}, ciruns.Result{Canceled: []int64{1}, Rerun: []int64{}}, "rerun workflow run 2 of branch integration/r1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := ciruns.Sweep(t.Context(), tc.f, req)

			require.ErrorIs(t, err, errDown)
			require.ErrorContains(t, err, tc.text)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A run can end between the list and the cancel, for example when the forge cancels an older run itself. The forge then refuses the cancel.
func TestSweep_ARunThatEndsBeforeItsCancelDoesNotEndTheSweep(t *testing.T) {
	t.Parallel()

	ended := model.WorkflowRun{ID: 1, Workflow: "ci", HeadSHA: "a", Status: "completed", Conclusion: "success"}
	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "a"), queued(3, "a")}, after: []model.WorkflowRun{ended, queued(3, "a")}, refuses: 1}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "topic", Kind: ciruns.Lane})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Canceled: []int64{3}, Rerun: []int64{}}, got)
	assert.Equal(t, []int64{1, 3}, f.canceled)
}

func TestSweep_ARefusedCancelStaysAnErrorWhenTheRunsCannotBeReadAgain(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "a")}, refuses: 1, rereadErr: errListDown}

	_, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "topic", Kind: ciruns.Lane})

	require.ErrorIs(t, err, errDown)
}

// A call can hold the tip of an earlier landing. A run of the commit that the branch is at now is never canceled.
func TestSweep_ARunOfTheTipThatTheBranchHasNowIsNeverCanceled(t *testing.T) {
	t.Parallel()

	runs := []model.WorkflowRun{queued(1, "older"), queued(2, "gated"), queued(3, "newest"), {ID: 4, Workflow: "docs", HeadSHA: "gated", Status: "completed", Conclusion: conclusionCanceled}}

	for _, green := range []bool{true, false} {
		f := &fakeRuns{workflows: 1, runs: runs, tipNow: "newest"}

		got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "integration/r1", Kind: ciruns.Integration, Tip: "gated", GateGreen: green})

		require.NoError(t, err)
		assert.Equal(t, ciruns.Result{Canceled: []int64{1, 2}, Rerun: []int64{}}, got, "gate green %v", green)
	}
}

func TestSweep_ATipThatCannotBeReadWritesNothing(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "older")}, tipErr: errDown}

	_, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "integration/r1", Kind: ciruns.Integration, Tip: "gated"})

	require.ErrorIs(t, err, errDown)
	assert.Empty(t, f.canceled)
	assert.Empty(t, f.rerun)
}

// A list of the runs that have not ended does not hold a run that ended, so a refused cancel of a run that is no longer listed is not an error.
func TestSweep_ARefusedCancelOfARunThatLeftTheListDoesNotEndTheSweep(t *testing.T) {
	t.Parallel()

	f := &fakeRuns{workflows: 1, runs: []model.WorkflowRun{queued(1, "a"), queued(3, "a")}, after: []model.WorkflowRun{queued(3, "a")}, refuses: 1}

	got, err := ciruns.Sweep(t.Context(), f, ciruns.Request{Branch: "topic", Kind: ciruns.Lane, Tip: "a"})

	require.NoError(t, err)
	assert.Equal(t, ciruns.Result{Canceled: []int64{3}, Rerun: []int64{}}, got)
	assert.Equal(t, []string{"", ""}, f.asked, "a lane reads the runs that have not ended, and no run of a commit")
}

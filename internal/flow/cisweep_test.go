package flow

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/model"
)

// sweepTip is the commit at the tip of the integration branch in the ci_sweep tests.
const sweepTip = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// sweepHarness is a harness whose project sets vars.ci_once to once and whose forge has `workflows` active workflows and the runs of each branch.
func sweepHarness(t *testing.T, once any, workflows int, runs map[string][]model.WorkflowRun) (*harness, *fakeForge) {
	t.Helper()

	h, f := prHarness(t)
	h.facts = func(string) model.Project { return model.Project{Vars: map[string]any{model.CIOnceVar: once}} }
	f.workflows = workflows
	f.runsOf = runs

	return h, f
}

func TestCISweep_CancelsTheLaneRunsAfterAPush(t *testing.T) {
	t.Parallel()

	h, f := sweepHarness(t, true, 1, map[string][]model.WorkflowRun{"lane-1": {
		{ID: 1, Workflow: "ci", HeadSHA: "b", Status: "in_progress"},
		{ID: 2, Workflow: "ci", HeadSHA: "a", Status: "completed", Conclusion: "success"},
		{ID: 3, Workflow: "docs", HeadSHA: "b", Status: "queued"},
	}})

	_, err := walkBody(t, h, `swept = ci_sweep(branch = "lane-1", kind = "lane", name = "s")
command(name = "seen", run = ["seen", str(swept.cancelled[0]), str(swept.cancelled[1]), str(len(swept.rerun))])
`)

	require.NoError(t, err)
	assert.Equal(t, []string{"lane-1"}, f.runsRead, "the sweep reads the runs of the branch that it was given")
	assert.Equal(t, []int64{1, 3}, f.runsCancelled, "a lane run that is active is canceled and a run that ended stays")
	assert.Empty(t, f.runsRerun)
	assert.Contains(t, h.commands.ran(), "seen 1 3 0", "the result lists the canceled runs and no rerun")
}

func TestCISweep_AProjectWithCIOnceFalseCallsNoRunWrite(t *testing.T) {
	t.Parallel()

	for name, once := range map[string]any{"false": false, "text": "true", "missing": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, f := sweepHarness(t, once, 1, map[string][]model.WorkflowRun{"lane-1": {{ID: 1, Status: "queued"}}})

			_, err := walkBody(t, h, `swept = ci_sweep(branch = "lane-1", kind = "lane")
command(name = "seen", run = ["seen", str(len(swept.cancelled)), str(len(swept.rerun))])
`)

			require.NoError(t, err)
			assert.Empty(t, f.runsAsked, "a project that does not set ci_once asks the forge for nothing")
			assert.Empty(t, f.runsCancelled)
			assert.Contains(t, h.commands.ran(), "seen 0 0", "the result is two empty lists")
		})
	}
}

func TestCISweep_NoActiveWorkflowDoesNothing(t *testing.T) {
	t.Parallel()

	h, f := sweepHarness(t, true, 0, map[string][]model.WorkflowRun{"lane-1": {{ID: 1, Status: "queued"}}})

	_, err := walkBody(t, h, `ci_sweep(branch = "lane-1", kind = "lane")`)

	require.NoError(t, err)
	assert.Empty(t, f.runsRead, "a repository with no active workflow has no run to read")
	assert.Empty(t, f.runsCancelled)
}

func TestCISweep_AGreenGateRerunsTheCancelledTipRunOnTheIntegrationBranch(t *testing.T) {
	t.Parallel()

	runs := map[string][]model.WorkflowRun{"integration/r1": {
		{ID: 10, Workflow: "ci", HeadSHA: sweepTip, Status: "completed", Conclusion: "cancelled"}, //nolint:misspell // GitHub's spelling of the conclusion
		{ID: 11, Workflow: "ci", HeadSHA: "old", Status: "queued"},
	}}
	h, f := sweepHarness(t, true, 1, runs)

	_, err := walkBody(t, h, `ci_sweep(branch = "integration/r1", kind = "integration", tip = "`+sweepTip+`", gate_green = True)`)

	require.NoError(t, err)
	assert.Equal(t, []int64{11}, f.runsCancelled, "a run at another commit is canceled")
	assert.Equal(t, []int64{10}, f.runsRerun, "the canceled run at the tip runs once more")

	h, f = sweepHarness(t, true, 1, map[string][]model.WorkflowRun{"integration/r1": {{ID: 12, Workflow: "ci", HeadSHA: sweepTip, Status: "in_progress"}}})

	_, err = walkBody(t, h, `ci_sweep(branch = "integration/r1", kind = "integration", tip = "`+sweepTip+`")`)

	require.NoError(t, err)
	assert.Equal(t, []int64{12}, f.runsCancelled, "the tip run waits for the gate when gate_green is left out")
	assert.Empty(t, f.runsRerun)
}

func TestCISweep_RefusesAnIntegrationSweepWithNoTipAndAnEmptyBranch(t *testing.T) {
	t.Parallel()

	tests := map[string]struct{ call, want string }{
		"no_tip":       {`ci_sweep(branch = "integration/r1", kind = "integration")`, "tip must not be empty"},
		"empty_branch": {`ci_sweep(branch = "" + "", kind = "lane")`, "branch must not be empty"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, f := sweepHarness(t, true, 1, nil)

			_, err := walkBody(t, h, tc.call)

			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, f.runsAsked)
		})
	}
}

func TestCISweep_AForgeThatFailsEndsTheStep(t *testing.T) {
	t.Parallel()

	h, f := sweepHarness(t, true, 1, nil)
	f.runsErr = errFake

	_, err := walkBody(t, h, `ci_sweep(branch = "lane-1", kind = "lane")
command(run = ["after"])
`)

	require.ErrorIs(t, err, errFake)
	assert.Empty(t, h.commands.ran(), "no step runs after a failed sweep")
}

func TestDryForge_ARunsAnswerHasNoWorkflowAndWritesNothing(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	runs, err := dryForge{}.Runs(ctx, "p")
	require.NoError(t, err)

	active, err := runs.ActiveWorkflows(ctx)
	require.NoError(t, err)

	listed, err := runs.WorkflowRuns(ctx, "b", "")
	require.NoError(t, err)

	assert.Zero(t, active)
	assert.Empty(t, listed)
	tip, err := runs.BranchTip(ctx, "b")
	require.NoError(t, err)
	assert.Empty(t, tip)
	require.NoError(t, runs.CancelRun(ctx, 1))
	require.NoError(t, runs.RerunRun(ctx, 1))
}

func TestCISweep_RefusesTheTrunkForEveryKindBeforeAnyRead(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"lane", "integration", "trunk"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			h, f := sweepHarness(t, true, 1, map[string][]model.WorkflowRun{"main": {{ID: 1, Workflow: "ci", HeadSHA: "a", Status: "queued"}}})
			h.facts = func(string) model.Project {
				return model.Project{BaseBranch: "main", Vars: map[string]any{model.CIOnceVar: true}}
			}

			_, err := walkBody(t, h, `ci_sweep(branch = "main", kind = "`+kind+`", tip = "`+sweepTip+`")`)

			require.ErrorContains(t, err, "main is the trunk, and ci_sweep never touches the runs of the trunk")
			assert.Empty(t, f.runsAsked)
			assert.Empty(t, f.runsCancelled)
		})
	}
}

func TestCISweep_KeepsTheRunsOfTheTipThatTheBranchHasNow(t *testing.T) {
	t.Parallel()

	h, f := sweepHarness(t, true, 1, map[string][]model.WorkflowRun{"integration/r1": {
		{ID: 20, Workflow: "ci", HeadSHA: sweepTip, Status: "queued"},
		{ID: 21, Workflow: "ci", HeadSHA: "newer", Status: "queued"},
	}})
	f.tipsNow = map[string]string{"integration/r1": "newer"}

	_, err := walkBody(t, h, `ci_sweep(branch = "integration/r1", kind = "integration", tip = "`+sweepTip+`", gate_green = True)`)

	require.NoError(t, err)
	assert.Equal(t, []int64{20}, f.runsCancelled)
	assert.Empty(t, f.runsRerun)
}

func TestCISweep_AReadThatFailsIsToldInTheResultAndTheRunGoesOn(t *testing.T) {
	t.Parallel()

	h, f := sweepHarness(t, true, 1, map[string][]model.WorkflowRun{"lane-1": {{ID: 1, Status: "queued"}}})
	f.runsFail = "lane-1"

	_, err := walkBody(t, h, `swept = ci_sweep(branch = "lane-1", kind = "lane")
command(name = "seen", run = ["seen", swept.error, str(len(swept.cancelled))])
`)

	require.NoError(t, err)
	assert.Contains(t, h.commands.ran(), "seen "+errFake.Error()+" 0")
}

// A canceled run is not a failure of the forge, so it stays the error of the call.
func TestCISweep_ACancelDuringTheSweepStaysAnError(t *testing.T) {
	t.Parallel()

	for name, canceled := range map[string]bool{"the_run_goes_on": false, "the_run_is_canceled": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.forge.workflows = 1
			h.forge.runsFail = "fix-7"
			clk := &leaseClock{now: time.Unix(1_000_000, 0)}
			engine := launchedWith(t, h, func(deps *Deps) { clk.install(&deps.Clock) })
			const run = "sweep-run"

			held := holdClaim(engine, run, claimHold{project: testProject, owner: "owner"})
			require.True(t, engine.holds.renew(held, clk.Now(), clk.Wall(), func() {}))

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if canceled {
				h.forge.onRunsFail = cancel
			}

			done, err := runWrites{e: engine, run: run, item: testItem}.SweepRuns(ctx, testProject, ciruns.Request{Branch: "fix-7", Kind: ciruns.Lane})

			if canceled {
				require.ErrorIs(t, err, errFake)
				assert.Empty(t, done.Failure)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, errFake.Error(), done.Failure, "control: with no cancel the failure is told in the result")
		})
	}
}

func TestCISweep_AFailedRerunStillListsWhatTheSweepDid(t *testing.T) {
	t.Parallel()

	h, f := sweepHarness(t, true, 1, map[string][]model.WorkflowRun{"integration/r1": {
		{ID: 30, Workflow: "ci", HeadSHA: sweepTip, Status: "completed", Conclusion: "cancelled"}, //nolint:misspell // GitHub's spelling of the conclusion
		{ID: 31, Workflow: "ci", HeadSHA: "old", Status: "queued"},
	}})
	f.rerunErr = errFake

	_, err := walkBody(t, h, `swept = ci_sweep(branch = "integration/r1", kind = "integration", tip = "`+sweepTip+`", gate_green = True)
command(name = "seen", run = ["seen", str(swept.cancelled[0]), str(len(swept.rerun)), str(swept.error != "")])
`)

	require.NoError(t, err)
	assert.Contains(t, h.commands.ran(), "seen 31 0 True")
}

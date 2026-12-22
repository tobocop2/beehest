package flow

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// The rows of vars.ci_once in the remediation example. Each top-level test sets the vars and the answers of the forge, runs the example unchanged, and reads the steps.

// cioStepsWith lists the recorded steps whose name starts with the prefix.
func cioStepsWith(names []string, prefix string) []string {
	var found []string

	for _, name := range names {
		if strings.HasPrefix(name, prefix) && !strings.Contains(name, "/") {
			found = append(found, name)
		}
	}

	return found
}

func TestCIOnceVar_RefusesAnythingButABool(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{"text": "true", "number": json.Number("1"), "list": []any{true}, "dict": map[string]any{"on": true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := ciwRig(t, nil)
			rig.project.Vars[model.CIOnceVar] = value

			_, _, err := ciwRun(t, rig, file)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "vars.ci_once")
			assert.Contains(t, err.Error(), "Write true to run Actions once on the integration pull request")
			assert.Empty(t, rig.models(), "no agent started")
			assert.Empty(t, rig.h.forge.runsAsked, "no read of the runs")
		})
	}
}

func TestCIOnceAccept_ANoSettingMeansNoSweepStep(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, nil)

	_, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.Empty(t, cioStepsWith(names, "ci_sweep:"), "no ci_sweep step")
	assert.Empty(t, rig.h.forge.runsAsked)
}

func TestCIOnceAccept_ASettingCancelsTheRunsOfTheLaneAfterThePushAndSkipsTheCIWait(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.project.Vars[model.CIOnceVar] = true
	rig.h.forge.workflows = 1
	rig.h.forge.runsOf = map[string][]model.WorkflowRun{testItem: {{ID: 41, Workflow: "ci", HeadSHA: "x", Status: "queued"}}}

	_, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.True(t, ciwBefore(names, "push:push-implement#", "ci_sweep:ci-sweep-implement#"), "the sweep follows the push of the lane: %v", names)
	assert.NotEmpty(t, cioStepsWith(names, "ci_sweep:ci-sweep-candidate#"), "each candidate sweeps the lane")
	assert.True(t, slices.Contains(rig.h.forge.runsCancelled, 41), "the active run of the lane branch is canceled")
	assert.Empty(t, rig.h.forge.checksAsked, "a lane reads no CI when Actions runs once on the integration pull request")
	assert.Zero(t, ciwReads(names)+ciwSleeps(names), "no CI wait")
}

func TestCIOnceAccept_AGreenBatchSweepsTheIntegrationBranchOnceAfterTheMerge(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())

	names := stepNames(t, rig.last)

	assert.Len(t, cioStepsWith(names, "ci_sweep:ci-sweep-land-"), 1, "the batch that landed is followed by one sweep of the integration branch: %v", names)
	assert.Contains(t, rig.h.forge.runsRead, "main", "the sweep reads the runs of the integration branch of the round")
}

// cioTipRun answers the runs of the integration branch main with one active run, number 71, at the tip that main has at the time of the read.
func cioTipRun(rig *roundRig) func(branch string) []model.WorkflowRun {
	return func(branch string) []model.WorkflowRun {
		if branch != "main" {
			return nil
		}

		tip := strings.TrimSpace(rig.repo.Run(context.Background(), []string{"rev-parse", "main"}).Stdout)

		return []model.WorkflowRun{{ID: 71, Workflow: "ci", HeadSHA: tip, Status: "in_progress"}}
	}
}

func TestCIOnceAccept_AGateThatHoldsAtTheTipLetsTheRunAtTheTipFinish(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1
	rig.h.forge.runsAt = cioTipRun(rig)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Contains(t, rig.h.forge.runsRead, "main", "the sweep read the runs of the integration branch")
	assert.NotContains(t, rig.h.forge.runsCancelled, int64(71), "a landing that the proof shows on the base lets the run at the tip finish")
}

func TestCIOnceAccept_AMemberThatTheLandingProofCannotShowKeepsTheRunAtTheTipCancelled(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1
	rig.h.forge.runsAt = cioTipRun(rig)
	rig.host.unproven = []landing.Outcome{{Item: "1", Reason: "its branch holds another commit now"}}

	_, err := rig.run(t)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "item 1: its branch holds another commit now")
	assert.Contains(t, rig.h.forge.runsCancelled, int64(71), "the gate is not shown at the tip, so the run at the tip is canceled until it is")
	assert.Empty(t, rig.h.forge.runsRerun)
}

func TestCIOnceAccept_TheRoundWaitsForTheCIOfTheIntegrationPullRequestAfterALanding(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.Vars["ci_wait"] = ciwWait([]any{}, "1s", 3)
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1
	rig.h.forge.checks = PullChecks{Number: 9, Rows: []model.Check{checkOf("build", model.CheckPass, "SUCCESS")}}

	_, err := rig.run(t)

	require.NoError(t, err)
	require.NotEmpty(t, rig.h.forge.checksAsked, "the CI of the integration pull request is read")

	for _, asked := range rig.h.forge.checksAsked {
		assert.True(t, strings.HasSuffix(asked, "|9"), "only the integration pull request is read, and no lane draft: %s", asked)
	}
}

func TestCIOnceAccept_ARedCIOfTheIntegrationPullRequestEndsTheRunWithARefuse(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.Vars["ci_wait"] = ciwWait([]any{}, "1s", 3)
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1
	rig.h.forge.checks = PullChecks{Number: 9, Rows: []model.Check{checkOf("build", model.CheckFail, "FAILURE")}}

	_, err := rig.run(t)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "REFUSE: the integration pull request 9 has a red CI")
	assert.Contains(t, err.Error(), "build")
	assert.Contains(t, err.Error(), "Fix each failing check on the round branch by hand, then run the round again.", "the note names the next step")
}

func TestCIOnceAccept_TheSettleStepSweepsTheLaneAfterItsPush(t *testing.T) {
	t.Parallel()

	base, file := exampleRig(t, func(int) string { return "changes" })
	base.setRound("fix_rounds", oneFixRound)
	base.project.Vars[model.CIOnceVar] = true
	base.h.forge.workflows = 1
	base.h.forge.runsOf = map[string][]model.WorkflowRun{testItem: {{ID: 41, Workflow: "ci", HeadSHA: "x", Status: "queued"}}}
	rig := newCommittingRig(t, base, settleMarker)
	engine := rig.h.engine(t)
	done := pipelineInBackground(engine, file)

	waitOn(t, ownerAsks(t, rig.h))
	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "fix all"}))
	outcome := receive(t, done)
	require.NoError(t, outcome.err)

	names := stepNamesOf(t, engine, testRun)

	assert.True(t, ciwBefore(names, "push:push-settle#", "ci_sweep:ci-sweep-settle#"), "the sweep follows the push of the settle step: %v", names)
}

func TestCIOnceAccept_ARoundThatLandsOnTheTrunkIsRefusedAtTheStart(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.h.forge.workflows = 1

	_, err := rig.run(t)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "vars.ci_once")
	assert.Contains(t, err.Error(), "the round lands on the trunk main")
	assert.Empty(t, rig.merger.landed(), "no merge")
	assert.Empty(t, rig.h.forge.runsRead, "no read of the runs of the trunk")
}

// cioWaitingRound makes a round of one item over the integration branch main with ci_wait set, a green CI on the pull request 9, and a forge that lists workflows.
func cioWaitingRound(t *testing.T) *roundRig {
	t.Helper()

	rig := newRoundRig(t, "1")
	rig.project.Vars["ci_wait"] = ciwWait([]any{}, "1s", 3)
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1
	rig.h.forge.checks = PullChecks{Number: 9, Rows: []model.Check{checkOf("build", model.CheckPass, "SUCCESS")}}

	return rig
}

// cioOnceRound is cioWaitingRound with vars.ci_once true.
func cioOnceRound(t *testing.T) *roundRig {
	t.Helper()

	rig := cioWaitingRound(t)
	rig.project.Vars[model.CIOnceVar] = true

	return rig
}

// cioNothingMerges makes the merge refuse the only item of the round, so that the batch lands nothing.
func cioNothingMerges(rig *roundRig) {
	rig.merger.script["1"] = []merge.Result{{Stop: merge.Refused, Lines: []string{"REFUSE: has the label hold"}, Refusal: []string{"REFUSE: has the label hold"}}}
}

func TestCIOnceAccept_ARoundWithCIWaitAndNoCIOnceDoesNotWaitOnTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	rig := cioWaitingRound(t)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())

	for _, asked := range rig.h.forge.checksAsked {
		assert.False(t, strings.HasSuffix(asked, "|9"), "without ci_once the round reads no CI of the integration pull request: %s", asked)
	}
}

func TestCIOnceAccept_ARoundWithNoCIOnceMakesNoSweepOfTheIntegrationBranchAfterTheMerge(t *testing.T) {
	t.Parallel()

	rig := cioWaitingRound(t)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())
	assert.Empty(t, cioStepsWith(stepNames(t, rig.last), "ci_sweep:"), "no ci_sweep step")
	assert.Empty(t, rig.h.forge.runsRead, "no read of the runs of the integration branch")
}

func TestCIOnceAccept_ABatchThatLandedNothingDoesNotWaitOnTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	rig := cioOnceRound(t)
	cioNothingMerges(rig)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, "README", rig.mainFiles(t), "nothing landed")
	assert.Empty(t, rig.h.forge.checksAsked, "no landing, so no wait for the CI of the integration pull request")
}

func TestCIOnceAccept_ABatchThatLandedNothingMakesNoSweepOfTheIntegrationBranch(t *testing.T) {
	t.Parallel()

	rig := cioOnceRound(t)
	cioNothingMerges(rig)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, "README", rig.mainFiles(t), "nothing landed")
	assert.Empty(t, cioStepsWith(stepNames(t, rig.last), "ci_sweep:ci-sweep-land-"), "no merged member, so no sweep")
	assert.NotContains(t, rig.h.forge.runsRead, "main", "no read of the runs of the integration branch")
}

func TestCIOnceAccept_ALandingWithNoIntegrationPullRequestDoesNotWaitForCI(t *testing.T) {
	t.Parallel()

	rig := cioOnceRound(t)
	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram {
			return CommandOutput{Stdout: "pr=0 state=EMPTY\n"}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the batch landed")
	assert.Empty(t, rig.h.forge.checksAsked, "there is no integration pull request to wait for")
}

// cioSync runs a round of the sync tests with the lines of the sync tool, and with one queued run, number 71, on the sync branch. ciOnce sets vars.ci_once.
func cioSync(t *testing.T, ciOnce bool, lines ...string) (*roundRig, []string) {
	t.Helper()

	rig := newRoundRig(t, "1")
	withSync(t, rig, &syncScript{lines: lines})

	if ciOnce {
		rig.project.Vars[model.CIOnceVar] = true
	}

	rig.h.forge.workflows = 1
	rig.h.forge.runsOf = map[string][]model.WorkflowRun{syncBranch: {{ID: 71, Workflow: "ci", HeadSHA: "x", Status: "queued"}}}

	_, _, err := runSync(t, rig, false)
	require.NoError(t, err)

	return rig, stepNames(t, rig.last)
}

func TestCIOnceAccept_TheRunsOfTheSyncBranchAreCancelledBeforeTheSyncGate(t *testing.T) {
	t.Parallel()

	rig, names := cioSync(t, true, "synced", "state=current")

	assert.True(t, ciwBefore(names, "ci_sweep:ci-sweep-sync-1#", "gate:sync-gate-1#"), "the sweep of the sync branch comes before its gate: %v", names)
	assert.Contains(t, rig.h.forge.runsCancelled, int64(71))
}

func TestCIOnceAccept_AConflictedSyncBranchHasItsRunsCancelled(t *testing.T) {
	t.Parallel()

	conflict := "state=conflict branch=" + syncBranch + " source=main base_tip=abc"
	rig, _ := cioSync(t, true, conflict, conflict)

	assert.Contains(t, rig.h.forge.runsCancelled, int64(71), "the engine pushed the branch, so its runs are canceled")
}

func TestCIOnceAccept_ACurrentRoundBaseMakesNoSweepOfASyncBranch(t *testing.T) {
	t.Parallel()

	_, names := cioSync(t, true, "state=current")

	assert.Empty(t, cioStepsWith(names, "ci_sweep:ci-sweep-sync-"))
}

func TestCIOnceAccept_ASyncWithNoCIOnceMakesNoSweep(t *testing.T) {
	t.Parallel()

	rig, names := cioSync(t, false, "synced", "state=current")

	assert.Empty(t, cioStepsWith(names, "ci_sweep:"))
	assert.Empty(t, rig.h.forge.runsAsked)
}

// A forge can make a run after the last sweep of a candidate, so the landing reads the runs of each merged lane again.
func TestCIOnceAccept_ARunThatStartsAtTheMergeIsCanceledOnTheMergedLane(t *testing.T) {
	t.Parallel()

	rig := cioOnceRound(t)
	rig.h.forge.runsAt = func(branch string) []model.WorkflowRun {
		if branch != "1" || len(rig.merger.landed()) == 0 {
			return nil
		}

		return []model.WorkflowRun{{ID: 72, Workflow: "ci", Status: "queued"}}
	}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Len(t, cioStepsWith(stepNames(t, rig.last), "ci_sweep:ci-sweep-merged-"), 1, "one merged lane, one sweep")
	assert.Contains(t, rig.h.forge.runsCancelled, int64(72))
}

func TestCIOnceAccept_ABatchThatLandedNothingMakesNoSweepOfAMergedLane(t *testing.T) {
	t.Parallel()

	rig := cioOnceRound(t)
	cioNothingMerges(rig)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, cioStepsWith(stepNames(t, rig.last), "ci_sweep:ci-sweep-merged-"))
}

func TestCIOnceAccept_ARoundWithNoCIOnceMakesNoSweepOfAMergedLane(t *testing.T) {
	t.Parallel()

	rig := cioWaitingRound(t)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())
	assert.Empty(t, cioStepsWith(stepNames(t, rig.last), "ci_sweep:"))
}

func TestCIOnceAccept_ASweepThatFailsAfterALandingLeavesNoMergedItemOpen(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1
	rig.h.forge.runsFail = "main"

	_, err := rig.run(t)

	require.NoError(t, err, "a sweep that the forge failed ends no round")
	assert.Contains(t, rig.h.forge.runsRead, "main", "control: the sweep of the integration branch read its runs, and the read failed")

	joined := strings.Join(stepNames(t, rig.last), "\n")
	require.Contains(t, joined, "item_status:closed-1#")
	require.Contains(t, joined, "ci_sweep:ci-sweep-land-")
	assert.Less(t, strings.Index(joined, "item_status:closed-1#"), strings.Index(joined, "ci_sweep:ci-sweep-land-"), "the merged item closes before the sweep")
}

// cioRerunRound is cioOnceRound whose integration branch holds one canceled run at the tip, so that the landing starts it again. The reads of the checks answer with reads, then with a pass.
func cioRerunRound(t *testing.T, reads ...model.CheckBucket) *roundRig {
	t.Helper()

	rig := cioOnceRound(t)
	rig.h.forge.runsAt = func(branch string) []model.WorkflowRun {
		runs := cioTipRun(rig)(branch)
		for i := range runs {
			runs[i].Status, runs[i].Conclusion = "completed", "cancelled" //nolint:misspell // GitHub's spelling of the conclusion
		}

		return runs
	}

	for _, bucket := range reads {
		rig.h.forge.checksSeq = append(rig.h.forge.checksSeq, PullChecks{Number: 9, Rows: []model.Check{checkOf("build", bucket, string(bucket))}})
	}

	return rig
}

func TestCIOnceAccept_TheCanceledChecksRightAfterARerunAreNoRedCI(t *testing.T) {
	t.Parallel()

	rig := cioRerunRound(t, "cancel")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []int64{71}, rig.h.forge.runsRerun, "control: the landing started the canceled run again")
	assert.Len(t, rig.h.forge.checksAsked, 2, "the wait reads again after the canceled rows")
}

func TestCIOnceAccept_ChecksThatStayCanceledAfterARerunAreARedCI(t *testing.T) {
	t.Parallel()

	rig := cioRerunRound(t, "cancel", "cancel", "cancel")

	_, err := rig.run(t)

	require.ErrorContains(t, err, "has a red CI")
}

func TestCIOnceAccept_AFailedCheckAfterARerunIsARedCIAtOnce(t *testing.T) {
	t.Parallel()

	rig := cioRerunRound(t, "fail")

	_, err := rig.run(t)

	require.ErrorContains(t, err, "has a red CI")
	assert.Len(t, rig.h.forge.checksAsked, 1)
}

func TestCIOnceAccept_AFailedRerunLeavesTheCanceledRunARedCI(t *testing.T) {
	t.Parallel()

	rig := cioRerunRound(t, "cancel")
	rig.h.forge.rerunErr = errFake

	_, err := rig.run(t)

	require.ErrorContains(t, err, "has a red CI", "the error of the sweep never counts as a CI result")
	assert.Empty(t, rig.h.forge.runsRerun)
	assert.Len(t, rig.h.forge.checksAsked, 1, "no run was started again, so the canceled rows are red at once")
}

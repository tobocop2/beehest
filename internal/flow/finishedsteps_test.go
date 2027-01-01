package flow

import (
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// resumeWays are the ways in which a person resumes a run. Each sets up what the next engine needs.
var resumeWays = map[string]func(r *pastRig) error{
	"the same file and build": func(r *pastRig) error { return r.client().Resume(testItem) },
	"an edited file": func(r *pastRig) error {
		acc933Write(r.t, r.file, strings.Replace(r.text, `name = "after"`, `name = "edited"`, 1))

		return r.client().ResumeOnThisFile(testItem)
	},
	"another build": func(r *pastRig) error {
		r.h.opts.Version = otherBuild

		return r.h.client(r.t, otherBuild).ResumeOnThisBuild(testItem)
	},
}

func TestFinishedSteps_AResumeRunsARefusedJobWhenFinishRecordedARefusedCommand(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for way, resume := range resumeWays {
			t.Run(kind+", "+way, func(t *testing.T) {
				t.Parallel()

				onBothStores(t, func(t *testing.T, h *harness) {
					t.Helper()

					rig := newPastRigOn(t, h, endsFailed, refusals["the claim is lost"])
					h.slots = func(_, _, asked string) (SlotGrant, error) {
						if asked == "nope" {
							return SlotGrant{}, errFake
						}

						return SlotGrant{Host: "box", Count: 1}, nil
					}

					done := rig.start(job + `
    command(name = "after", run = ["after"])

def finish(item):
    command(name = "far", run = ["far"], host = "box", slots = "nope", failure = "return")
    command(name = "bye", run = ["bye"])
`)
					require.ErrorIs(t, receive(t, done).err, errClaimLost)
					require.Equal(t, map[string]int{"job": 1, "bye": 1}, rig.ran(), "control: finish went on after its refused command")
					require.NoError(t, rig.engine.Shutdown(t.Context()))

					expireLease(h)
					require.NoError(t, resume(rig))

					last := acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
					require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
					assert.Equal(t, map[string]int{"job": 2, "after": 1, "bye": 2}, rig.ran())
				})
			})
		}
	}
}

func TestPatch_MainFailedKeepsARunThatStartedItsFinishBeforeThePatch(t *testing.T) {
	t.Parallel()

	for name, old := range map[string]bool{"before the patch": true, "after the patch": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			rig := newPastRigOn(t, h, endsCanceled, nil)
			done := rig.start(`    fail("main broke")

def finish(item):
    command(name = "one", run = ["one"])
    command(name = "hold", run = ["hold"])
    command(name = "two", run = ["two"])
`)
			receive(t, rig.holding)
			require.NoError(t, rig.engine.Shutdown(t.Context()))
			require.Error(t, receive(t, done).err)
			require.Equal(t, 1, countSteps(rig.steps(), mainFailedStep), "control: this build records the marker")

			if old {
				db := sqlOf(t, h)
				_, err := db.ExecContext(t.Context(), "DELETE FROM operation_outputs WHERE workflow_uuid = ? AND function_name = ?", testRun, mainFailedStep)
				require.NoError(t, err)

				// The steps of finish move one place down, one at a time, to the places that they have in a history with no marker.
				for _, step := range rig.steps() {
					if strings.HasPrefix(step.StepName, "command:") {
						_, err := db.ExecContext(t.Context(), "UPDATE operation_outputs SET function_id = function_id - 1 WHERE workflow_uuid = ? AND function_id = ?", testRun, step.StepID)
						require.NoError(t, err)
					}
				}
			}

			next := receive(t, runInBackground2(launchedWith(t, h, rig.change), rig.file))
			require.ErrorContains(t, next.err, "main broke")
			assert.Equal(t, map[string]int{"one": 1, "hold": 2, "two": 1}, rig.ran(), "the run ends its finish and runs no finished step again")
			assert.Equal(t, map[bool]int{true: 0, false: 1}[old], countSteps(rig.steps(), mainFailedStep))
		})
	}
}

func TestFinishedSteps_AnEditedMainThatNoLongerFailsGoesOnWhenFinishRecordedNoStep(t *testing.T) {
	t.Parallel()

	for name, repaired := range map[string]string{
		"with a new step": `command(name = "after", run = ["after"])`,
		"with no step":    `pass`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				rig := newPastRigOn(t, h, endsFailed, nil)
				done := rig.start(`    command(name = "local", run = ["local"])
    fail("main broke")

def finish(item):
    pass
`)
				require.ErrorContains(t, receive(t, done).err, "main broke")
				require.NoError(t, rig.engine.Shutdown(t.Context()))

				acc933Write(t, rig.file, strings.Replace(rig.text, `fail("main broke")`, repaired, 1))
				require.NoError(t, rig.client().ResumeOnThisFile(testItem))

				last := acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
				require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
				assert.Equal(t, 1, rig.ran()["local"], "the finished step does not run again")
				assert.Equal(t, strings.Count(repaired, "command("), rig.ran()["after"])
			})
		})
	}
}

func TestPatch_MainFailedIsOnRecordOnlyWhenAnUndoOrFinishCanFollow(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body string
		id   string
		want int
	}{
		"no undo and no finish": {`    fail("broke")`, testRun, 0},
		"a finish": {`    fail("broke")

def finish(item):
    pass
`, testRun, 1},
		"an undo": {`    write(name = "a", run = ["make"], undo = ["drop"])
    fail("broke")
`, testRun, 1},
		"an item run, which has no finish": {`    gather(spawn(items = ["21"], entry = "w").runs)

def w(item):
    fail("broke")

def finish(item):
    pass
`, runID("21", 1), 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newPastRig(t, endsFailed, nil)
			require.ErrorContains(t, receive(t, rig.start(tc.body)).err, "broke")

			steps, err := dbos.GetWorkflowSteps(rig.client().flow, tc.id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, countSteps(steps, mainFailedStep))
		})
	}
}

func TestReleaseStart_IsTheMarkOfAFailedMainOnlyWhenNoStepFollowsIt(t *testing.T) {
	t.Parallel()

	const limit = 99

	mark, tree, work := dbos.StepInfo{StepName: mainFailedStep}, dbos.StepInfo{StepName: treeStepName}, dbos.StepInfo{StepName: "command:x#1"}

	for name, tc := range map[string]struct {
		steps []dbos.StepInfo
		want  int
	}{
		"no step at all":                   {nil, limit},
		"no release":                       {[]dbos.StepInfo{work}, limit},
		"the mark and no release":          {[]dbos.StepInfo{work, mark}, 1},
		"the mark and the release":         {[]dbos.StepInfo{work, mark, tree}, 1},
		"finish ran a step after the mark": {[]dbos.StepInfo{mark, work, tree}, 2},
		"finish runs after the mark":       {[]dbos.StepInfo{mark, work}, limit},
		"main did not fail":                {[]dbos.StepInfo{work, tree}, 1},
	} {
		for i := range tc.steps {
			tc.steps[i].StepID = i
		}

		assert.Equal(t, tc.want, releaseStart(tc.steps, limit), name)
	}
}

func TestPatch_MainFailedIsNoNameOfAPatchInAWorkflowFile(t *testing.T) {
	t.Parallel()

	require.NoError(t, workflow.CheckPatchName("main-failed"), "control: a name with a dash")
	require.Error(t, workflow.CheckPatchName(mainFailedPatch))
}

func TestPastSteps_AJobIsPastOnlyWhenTheRunTookItsEndAndFinishedAStep(t *testing.T) {
	t.Parallel()

	start := dbos.StepInfo{StepName: exclusiveName, ChildWorkflowID: "g"}
	stop := dbos.StepInfo{StepName: "gate:stop", Output: "[]"}
	passed := dbos.StepInfo{StepName: resultStepName, ChildWorkflowID: "g", Output: "{}"}
	refused := dbos.StepInfo{StepName: resultStepName, ChildWorkflowID: "g", Output: `{"failure":{}}`}
	other := dbos.StepInfo{StepName: resultStepName, ChildWorkflowID: "other", Output: "{}"}
	work := dbos.StepInfo{StepName: "command:x#1", Output: "{}"}
	failed := dbos.StepInfo{StepName: "command:x#1", Error: errFake}

	for name, tc := range map[string]struct {
		steps []dbos.StepInfo
		want  int
	}{
		"a gate that stopped older jobs passed":          {[]dbos.StepInfo{start, stop, passed, work}, 3},
		"a gate that passed":                             {[]dbos.StepInfo{start, passed, work}, 2},
		"only a failed step follows":                     {[]dbos.StepInfo{start, stop, passed, failed}, 0},
		"the gate was refused":                           {[]dbos.StepInfo{start, stop, refused, work}, 0},
		"the result is the one of another job":           {[]dbos.StepInfo{start, stop, other, work}, 0},
		"the run never read the result":                  {[]dbos.StepInfo{start, stop}, 0},
		"the work follows the failure of main":           {[]dbos.StepInfo{start, passed, {StepName: mainFailedStep}, work}, 0},
		"the work follows the cancel for a lost claim":   {[]dbos.StepInfo{start, passed, {StepName: gateCutStepName}, work}, 0},
		"the work follows the start of the release":      {[]dbos.StepInfo{start, passed, {StepName: treeStepName}, work}, 0},
		"control: the same work with no cancel is taken": {[]dbos.StepInfo{start, passed, work, {StepName: gateCutStepName}}, 2},
	} {
		for i := range tc.steps {
			tc.steps[i].StepID = i
		}

		assert.Len(t, pastSteps(tc.steps), tc.want, name)
	}
}

func TestCanceledStep_AWaitForTheEarlierProgramCountsOnlyWhenItFailed(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)

	for name, tc := range map[string]struct {
		step dbos.StepInfo
		want bool
	}{
		"it ended":  {dbos.StepInfo{StepName: jobStopStepName}, false},
		"it failed": {dbos.StepInfo{StepName: jobStopStepName, Error: errFake}, true},
	} {
		got, err := client.canceledStep(tc.step)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}

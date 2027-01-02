package flow

import (
	"context"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// lateChild is the entry of an item run that fails only after its parent gave up on it. Its second call ends well.
const lateChild = `
def w(item):
    command(name = "slow", run = ["slow"])
`

// takenEnds are calls whose end the run takes without a failure, each with the functions that the workflow file needs beside main.
var takenEnds = map[string]struct{ call, rest string }{
	"a first_of that ended empty": {call: `    first_of(topics = ["go"], timeout = "1s", name = "w")`},
	"a recv that ended empty":     {call: `    recv(topic = "go", timeout = "1s", name = "w")`},
	"a recv with any label":       {call: `    recv(topic = "go", timeout = "1s", name = "fix #12\nnext")`},
	"a wait with no answer":       {call: `    wait(name = "ask", question = "Go?", timeout = "1s")`},
	"a gate that passed":          {call: `    gate(name = "g")`},
	"a command that finished":     {call: slotJob},
	"a child that the run left open": {
		call: `    gather(spawn(items = ["21"], entry = "w", name = "fan").runs, timeout = "1s", on_timeout = "return", name = "fan", failure = "return")`,
		rest: lateChild,
	},
}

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

// takenRig is a pastRig whose command "again" also fails once, so the run needs a second resume, and whose command "slow" fails once after late is closed.
func takenRig(t *testing.T, h *harness, end string) (rig *pastRig, late chan struct{}) {
	t.Helper()

	rig = newPastRigOn(t, h, end, func(context.Context) error { return nil })
	late = make(chan struct{})
	again, slow := brokenOnce([]string{testItem}), brokenOnce([]string{"21"})
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		err := rig.call(ctx, request)

		switch request.Run[0] {
		case "again":
			return again(request)
		case "slow":
			select {
			case <-late:
				return slow(request)
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		return err
	}

	return rig, late
}

func TestFinishedSteps_NoResumeRunsAStepAfterATakenEndAgain(t *testing.T) {
	t.Parallel()

	for name, taken := range takenEnds {
		for way, resume := range resumeWays {
			for _, end := range []string{endsFailed, endsCanceled} {
				t.Run(name+", "+way+", "+end, func(t *testing.T) {
					t.Parallel()

					onBothStores(t, func(t *testing.T, h *harness) {
						t.Helper()

						rig, late := takenRig(t, h, end)
						rig.start(taken.call + `
    command(name = "local", run = ["local"])
    command(name = "hold", run = ["hold"])
    command(name = "again", run = ["again"])
    command(name = "after", run = ["after"])
` + taken.rest)
						receive(t, rig.holding)
						require.Equal(t, 1, rig.ran()["local"], "control: the run finished a step after the call")
						close(late)

						if taken.rest != "" {
							waitOn(t, condition(func() bool { return childStatus(t, rig.engine, "21") == dbos.WorkflowStatusError }))
						}

						rig.endInHold()
						expireLease(h)
						require.NoError(t, resume(rig))

						engine := launchedWith(t, h, rig.change)
						last := acc933Last(t, engine, run.terminal)
						require.Equal(t, dbos.WorkflowStatusError, last.Status.Status, "control: the first resume ends in the command again")
						require.Equal(t, 2, rig.ran()["hold"], "control: the first resume ran the step that ended the run")
						require.NoError(t, engine.Shutdown(t.Context()))

						require.NoError(t, h.client(t, h.opts.Version).Resume(testItem))

						last = acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
						require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

						ran := rig.ran()
						assert.Equal(t, 1, ran["local"], "the finished step does not run again")
						assert.Equal(t, 2, ran["hold"])
						assert.Equal(t, 2, ran["again"])
						assert.Equal(t, 1, ran["after"])
						assert.LessOrEqual(t, ran["job"], 1, "the finished job does not run again")
					})
				})
			}
		}
	}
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
    command(name = "far", run = ["far"], host = "build", slots = "nope", failure = "return")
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

func TestFinishedSteps_AResumeAsksAgainWhenAnEmptyWaitEndedTheRunBeforeItsLastSteps(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ before, rest string }{
		"finish": {rest: `
def finish(item):
    command(name = "one", run = ["one"])
    command(name = "two", run = ["two"])
`},
		"undo": {before: `    write(name = "a", run = ["make"], undo = ["drop"])
    write(name = "b", run = ["make"], undo = ["drop"])
`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				rig := newPastRigOn(t, h, endsFailed, nil)
				done := rig.start(tc.before + `    r = wait(name = "ask", question = "Go?", timeout = "1s")
    if r.timed_out:
        fail("TIMED OUT")
` + tc.rest)
				require.ErrorContains(t, receive(t, done).err, "TIMED OUT")
				require.NoError(t, rig.engine.Shutdown(t.Context()))

				asked := waitDeadlineOf(t, rig.steps(), deadlineStep)

				require.NoError(t, rig.client().Resume(testItem))

				last := acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
				require.ErrorContains(t, last.Status.Error, "TIMED OUT")
				assert.NotEqual(t, asked, waitDeadlineOf(t, rig.steps(), deadlineStep), "the resumed wait has a new deadline")
			})
		})
	}
}

func TestFinishedSteps_AResumeWaitsAgainForAnOpenChildWhenOnlyFinishWentOn(t *testing.T) {
	t.Parallel()

	const deadline = "gather:fan#1" + deadlineSuffix

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		rig, late := takenRig(t, h, endsFailed)
		done := rig.start(`    got = gather(spawn(items = ["21"], entry = "w", name = "fan").runs, timeout = "1s", on_timeout = "return", name = "fan", failure = "return")
    if got.results[0].open:
        fail("STILL OPEN")

def finish(item):
    command(name = "bye", run = ["bye"])
` + lateChild)
		require.ErrorContains(t, receive(t, done).err, "STILL OPEN")
		close(late)
		waitOn(t, condition(func() bool { return childStatus(t, rig.engine, "21") == dbos.WorkflowStatusError }))
		require.NoError(t, rig.engine.Shutdown(t.Context()))

		waited := waitDeadlineOf(t, rig.steps(), deadline)

		require.NoError(t, rig.client().Resume(testItem))
		acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
		assert.NotEqual(t, waited, waitDeadlineOf(t, rig.steps(), deadline), "the resumed run waits for the child again")
		assert.Equal(t, 2, rig.ran()["slow"], "the child runs again")
	})
}

func TestFinishedSteps_AResumeKeepsWhatAFinishWentOnFromAfterAFailedMain(t *testing.T) {
	t.Parallel()

	const endsWell = "ended well"

	for kind, call := range map[string]string{
		"a refused slot command":     asValue(slotJob),
		"a refused host command":     asValue(hostJob),
		"a recv that ended empty":    `    recv(topic = "go", timeout = "1s", name = "w")`,
		"a child that was left open": takenEnds["a child that the run left open"].call,
	} {
		for _, end := range []string{endsFailed, endsCanceled, endsWell} {
			t.Run(kind+", finish "+end, func(t *testing.T) {
				t.Parallel()

				onBothStores(t, func(t *testing.T, h *harness) {
					t.Helper()

					rig, late := takenRig(t, h, end)
					rig.job = refusals["the claim is lost"]

					last := `    command(name = "hold", run = ["hold"])`
					if end == endsWell {
						last = "    pass"
					}

					done := rig.start(`    fail("main broke")

def finish(item):
` + call + `
    command(name = "local", run = ["local"])
` + last + "\n" + lateChild)

					if end == endsWell {
						require.ErrorContains(t, receive(t, done).err, "main broke")
						close(late)
						require.NoError(t, rig.engine.Shutdown(t.Context()))
					} else {
						receive(t, rig.holding)
						close(late)
						rig.endInHold()
					}

					before := rig.ran()
					require.Equal(t, 1, before["local"], "control: finish finished a step after the call")

					require.NoError(t, rig.client().Resume(testItem))

					again := acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
					require.ErrorContains(t, again.Status.Error, "main broke")

					ran := rig.ran()
					assert.Equal(t, 1, ran["local"], "the finished step of finish does not run again")
					assert.Equal(t, before["job"], ran["job"], "the refusal stays the value that finish took")
					assert.Equal(t, 2*before["hold"], ran["hold"])
				})
			})
		}
	}
}

func TestFinishedSteps_ARepairedMainEndsARunWhoseFinishRecordedAStep(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		rig := newPastRigOn(t, h, endsFailed, nil)
		done := rig.start(`    command(name = "local", run = ["local"])
    fail("main broke")

def finish(item):
    command(name = "bye", run = ["bye"])
`)
		require.ErrorContains(t, receive(t, done).err, "main broke")
		require.NoError(t, rig.engine.Shutdown(t.Context()))

		acc933Write(t, rig.file, strings.Replace(rig.text, `fail("main broke")`, "pass", 1))
		require.NoError(t, rig.client().ResumeOnThisFile(testItem))

		last := acc933Last(t, launchedWith(t, h, rig.change), run.terminal)
		require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
		assert.Equal(t, map[string]int{"local": 1, "bye": 1}, rig.ran(), "no finished step runs again")
		assert.Equal(t, 1, countSteps(rig.steps(), mainFailedStep), "the history keeps the mark")
	})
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
		"an item run, which has no finish": {`    gather(spawn(items = ["21"], entry = "w").runs, failure = "raise")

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

func TestPatch_MainFailedThatCannotBeRecordedFailsTheEndOfTheRun(t *testing.T) {
	t.Parallel()

	run, _ := outsideRun(t)
	run.undos = []undoStep{{write: "a"}}

	require.ErrorContains(t, run.markFailed(nil), "record the failure of main")
}

func TestPatch_MainFailedThatCannotBeReadFailsTheEndOfTheRun(t *testing.T) {
	t.Parallel()

	run, _ := outsideRun(t)

	require.ErrorContains(t, run.passMark(), "read the recorded failure of main")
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

// waitDeadlineOf returns the record of the one step with the name, the deadline step of a wait.
func waitDeadlineOf(t *testing.T, steps []dbos.StepInfo, name string) any {
	t.Helper()
	require.Equal(t, 1, countSteps(steps, name))

	for _, step := range steps {
		if step.StepName == name {
			return step.Output
		}
	}

	return nil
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
	mark := dbos.StepInfo{StepName: mainFailedStep}
	value := dbos.StepInfo{StepName: "command:job#1", Output: `{"class":"mutation"}`}
	empty := dbos.StepInfo{StepName: takeStep, Output: `{"timed_out":true}`}
	waited := dbos.StepInfo{StepName: "recv:w#1", Output: "{}"}
	stopped := dbos.StepInfo{StepName: stepPrefix(kindHostTeardown, workflow.ChainEndedLabel) + "1", Output: "{}"}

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
		"only finish went on after a refusal as a value": {[]dbos.StepInfo{start, refused, value, mark, work}, 0},
		"finish went on after a refusal as a value":      {[]dbos.StepInfo{mark, start, refused, value, work}, 2},
		"a refused job ended finish":                     {[]dbos.StepInfo{work, mark, start, refused, {StepName: treeStepName}}, 0},
		"only finish went on after an empty wait":        {[]dbos.StepInfo{empty, waited, mark, work}, 0},
		"finish went on after an empty wait":             {[]dbos.StepInfo{mark, empty, waited, work}, 1},
		"the engine stopped the host after finish":       {[]dbos.StepInfo{empty, waited, stopped}, 0},
		"finish went on before that stop":                {[]dbos.StepInfo{empty, waited, work, stopped}, 1},
		"control: the same work with no cancel is taken": {[]dbos.StepInfo{start, passed, work, {StepName: gateCutStepName}}, 2},
	} {
		for i := range tc.steps {
			tc.steps[i].StepID = i
		}

		assert.Len(t, pastSteps(tc.steps), tc.want, name)
	}
}

func TestRecordsCall_ReadsTheNameOfAWholeCallWithAnyLabel(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{
		"recv#1":                        true,
		"recv:go#1":                     true,
		"recv:a/b#1":                    true,
		"recv:fix #12#1":                true,
		"recv:one\ntwo#1":               true,
		"wait:ask#1/clear1":             false,
		"wait:fix #12#1/clear1":         false,
		"gather:fan#1" + deadlineSuffix: false,
		"gate:stop":                     false,
		takeStep:                        false,
		sleepStep:                       false,
	} {
		assert.Equal(t, want, recordsCall(dbos.StepInfo{StepName: name}), name)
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

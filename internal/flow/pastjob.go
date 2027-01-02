package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// resultStepName is the name that DBOS gives to the recorded read of the result of a child.
	resultStepName = "DBOS.getResult"
	// rewindStepName is the name that DBOS gives to the recorded rewind of another run.
	rewindStepName = "DBOS.rewindWorkflow"
	// mainFailedPatch is the patch whose marker a run records when its main failed, before the undos and finish. A run that passed that point before the patch has no marker.
	// The space keeps the name apart from the patches of a workflow file, whose names hold none.
	mainFailedPatch = "main failed"
	// mainFailedStep is the name of that marker. The name is in stored histories.
	mainFailedStep = dbosStepPrefix + "patch-" + mainFailedPatch
)

// pastSteps returns the ids of the steps of each job and of each empty take from the inbox that the run is past: the run took the end and finished other work after it.
// A resume leaves these steps as they are, so finished work never runs again.
func pastSteps(steps []dbos.StepInfo) map[int]bool {
	past := map[int]bool{}

	for i := range steps {
		for _, one := range steps[i : i+pastAt(steps[i:])] {
			past[one.StepID] = true
		}
	}

	return past
}

// pastAt counts the steps of the job or of the empty take that steps starts with. It is 0 when steps starts with neither, or when the run is not past it.
func pastAt(steps []dbos.StepInfo) int {
	switch {
	case startsJob(steps[0]):
		later := workOf(steps[1:])

		end := waitsOf(later, steps[0].ChildWorkflowID)
		if wentOn(steps[end], later[end:]) {
			return end + 1
		}
	case tookNothing(steps[0]) && wentOnEmpty(workOf(steps[1:])):
		return 1
	}

	return 0
}

// workOf returns the steps of later that are work of the same function: the steps before the failure of main, the stop of the host after a failed finish, the cancel of the gates for a lost claim, or the release.
// later holds the steps after a job, a wait or the start of a child. So the undos and finish of a failed run are no work after a step of main, and they are work after an earlier step of finish.
func workOf(later []dbos.StepInfo) []dbos.StepInfo {
	at := slices.IndexFunc(later, func(step dbos.StepInfo) bool {
		return slices.Contains([]string{mainFailedStep, treeStepName, gateCutStepName}, step.StepName) || strings.HasPrefix(step.StepName, stepPrefix(kindHostTeardown, workflow.ChainEndedLabel))
	})
	if at < 0 {
		return later
	}

	return later[:at]
}

// startsJob reports whether the step starts a gate, a merge or a host job.
func startsJob(step dbos.StepInfo) bool {
	return step.StepName == exclusiveName || step.StepName == hostJobName
}

// waitsOf counts the steps from the start of after to the end of the wait for the job with the id. The wait ends with the last read of the result of the job, or with the steps that open the job again after that read (see awaitHeld).
func waitsOf(after []dbos.StepInfo, job string) int {
	end := 0

	for i, step := range after {
		opens := i == end && slices.Contains([]string{jobStopStepName, rewindStepName, jobOpenStepName}, step.StepName)
		if opens || (step.StepName == resultStepName && step.ChildWorkflowID == job) {
			end = i + 1
		}
	}

	return end
}

// wentOn reports whether the run took the end of a job and finished a step after it. last is the last step that awaits the job, and later holds the steps after it.
// A call that raises the failure of its job records no end of its own and ends main, so a command record right after the wait is the record of the job.
func wentOn(last dbos.StepInfo, later []dbos.StepInfo) bool {
	switch {
	case len(later) > 0 && recordsJob(later[0]):
		later = later[1:]
	case !jobPassed(last):
		return false
	}

	return finishedOne(later)
}

// wentOnEmpty reports whether the run took the end of a wait that got no message and finished a step after it. later holds the steps after the take that timed out.
// The first record of a whole call is the one of the wait: a wait records it when it ends, and no other call runs before that.
func wentOnEmpty(later []dbos.StepInfo) bool {
	at := slices.IndexFunc(later, recordsCall)

	return at >= 0 && finishedOne(later[at+1:])
}

// wentOnWithout reports whether the run finished a step while it held no end of the child run of the item. later holds the steps after the start of the child.
// A wait that gave up on an open child recorded no end of it. The run opens such a child again where it replays the start, and no step has to run again for it.
func wentOnWithout(later []dbos.StepInfo, item string) bool {
	for i, step := range slices.Backward(later) {
		for _, one := range outcomesOf(step) {
			if one.Item == item {
				return one.Open && finishedOne(later[i+1:])
			}
		}
	}

	return finishedOne(later)
}

// finishedOne reports whether one of the steps ended with no error.
func finishedOne(steps []dbos.StepInfo) bool {
	return slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return step.Error == nil })
}

// recordsCall reports whether the step is the record of a whole call of a builtin. The name of a part of a call goes on after the number of the call.
func recordsCall(step dbos.StepInfo) bool { return callName.MatchString(step.StepName) }

// recordsJob reports whether the step is the record of a command call that ran as a host job. Only such a record names a slot class.
func recordsJob(step dbos.StepInfo) bool {
	var record stepResult

	kind, _ := kindOfStep(step.StepName)

	return kind == kindCommand && json.Unmarshal([]byte(fmt.Sprint(step.Output)), &record) == nil && record.Class != ""
}

// jobPassed reports whether the step read the result of a job that ended with no failure. A read that failed has no output.
func jobPassed(step dbos.StepInfo) bool {
	var out ExclusiveOutput

	return step.StepName == resultStepName && json.Unmarshal([]byte(fmt.Sprint(step.Output)), &out) == nil && out.Failure == nil
}

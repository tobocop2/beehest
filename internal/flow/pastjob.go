package flow

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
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

// pastSteps returns the ids of the steps of each job that the run is past: the run took the end and finished other work after it.
// A resume leaves these steps as they are, so finished work never runs again.
func pastSteps(steps []dbos.StepInfo) map[int]bool {
	past := map[int]bool{}
	work := workOf(steps)

	for i := range work {
		for _, one := range work[i : i+pastAt(work[i:])] {
			past[one.StepID] = true
		}
	}

	return past
}

// pastAt counts the steps of the job that steps starts with. It is 0 when steps starts with no job, or when the run is not past it.
func pastAt(steps []dbos.StepInfo) int {
	if !startsJob(steps[0]) {
		return 0
	}

	end := 1 + waitsOf(steps[1:], steps[0].ChildWorkflowID)
	if !wentOn(steps[end-1], steps[end:]) {
		return 0
	}

	return end
}

// workOf returns the steps before the end of the work of the run: the failure of its main, the cancel of its gates for a lost claim, or its release.
// The undos and finish of a failed run take no end of a job, so their steps do not count as work after it.
func workOf(steps []dbos.StepInfo) []dbos.StepInfo {
	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool {
		return slices.Contains([]string{mainFailedStep, treeStepName, gateCutStepName}, step.StepName)
	})
	if at < 0 {
		return steps
	}

	return steps[:at]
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

// finishedOne reports whether one of the steps ended with no error.
func finishedOne(steps []dbos.StepInfo) bool {
	return slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return step.Error == nil })
}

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

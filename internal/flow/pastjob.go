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
)

// pastJobs returns the ids of the steps that start and await each job that the run is past: the run took the end of the job and finished other work after it.
// A resume leaves such a job and its steps as they are, so finished work never runs again.
func pastJobs(steps []dbos.StepInfo) map[int]bool {
	past := map[int]bool{}
	work := workOf(steps)

	for i, step := range work {
		if !startsJob(step) {
			continue
		}

		end := i + 1 + waitsOf(work[i+1:])
		if !wentOn(work[end-1], work[end:]) {
			continue
		}

		for _, one := range work[i:end] {
			past[one.StepID] = true
		}
	}

	return past
}

// workOf returns the steps before the end of the work of the run: the cancel of its gates for a lost claim, or its release.
func workOf(steps []dbos.StepInfo) []dbos.StepInfo {
	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool {
		return step.StepName == treeStepName || step.StepName == gateCutStepName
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

// waitsOf counts the steps at the start of after that await the job which the step before them started (see awaitHeld).
func waitsOf(after []dbos.StepInfo) int {
	waits := []string{resultStepName, jobStopStepName, rewindStepName, jobOpenStepName}

	at := slices.IndexFunc(after, func(step dbos.StepInfo) bool { return !slices.Contains(waits, step.StepName) })
	if at < 0 {
		return len(after)
	}

	return at
}

// wentOn reports whether the run took the end of a job and finished a step after it. last is the last step that awaits the job, and later holds the steps after it.
// A call that raises the failure of its job records no end of its own, and the steps of finish or of an undo can follow it.
func wentOn(last dbos.StepInfo, later []dbos.StepInfo) bool {
	switch {
	case len(later) > 0 && recordsJob(later[0]):
		later = later[1:]
	case !jobPassed(last):
		return false
	}

	return slices.ContainsFunc(later, func(step dbos.StepInfo) bool { return step.Error == nil })
}

// recordsJob reports whether the step is the record of a command call that ran as a host job. Only such a record names a slot class.
func recordsJob(step dbos.StepInfo) bool {
	var record stepResult

	kind, _ := kindOfStep(step.StepName)

	return kind == kindCommand && json.Unmarshal([]byte(fmt.Sprint(step.Output)), &record) == nil && record.Class != ""
}

// jobPassed reports whether the step read the result of a job that ended with no failure.
func jobPassed(step dbos.StepInfo) bool {
	var out ExclusiveOutput

	return step.StepName == resultStepName && step.Error == nil && json.Unmarshal([]byte(fmt.Sprint(step.Output)), &out) == nil && out.Failure == nil
}

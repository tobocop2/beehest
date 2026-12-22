// Package ciruns decides which workflow runs of a branch the engine cancels or starts again, so that Actions runs once for each batch.
package ciruns

import (
	"cmp"
	"slices"
)

// The kinds of branch. A lane is every head branch that is neither the integration branch nor the trunk.
const (
	Lane        = "lane"
	Integration = "integration"
	Trunk       = "trunk"
)

// The actions of a step.
const (
	ActionCancel = "cancel"
	ActionRerun  = "rerun"
)

// statusDone is the status that the forge gives a run that has ended. Any other status is a run that is queued or runs.
const statusDone = "completed"

// conclusionCanceled is the conclusion of a run that was canceled.
const conclusionCanceled = "cancelled" //nolint:misspell // the spelling of the conclusion that the forge uses

// Run is one workflow run. Status and Conclusion are the words of the forge.
type Run struct {
	ID         int64
	Workflow   string
	HeadSHA    string
	Status     string
	Conclusion string
}

// Input is what Decide reads. Kind is Lane, Integration or Trunk. Tip is the commit at the tip of the branch. GateGreen is true when the host gate at Tip passed.
// Enabled is false when the project does not set ci_once. Moved is true when the branch moved past the tip that the gate ran on: Tip is then the commit at the tip now, and no gate passed on it.
type Input struct {
	Kind      string
	Tip       string
	Enabled   bool
	GateGreen bool
	Moved     bool
	Runs      []Run
}

// Step is one write: Action is ActionCancel or ActionRerun, and ID is the run.
type Step struct {
	Action string
	ID     int64
}

func (r Run) active() bool { return r.Status != statusDone }

func (r Run) canceled() bool { return r.Status == statusDone && r.Conclusion == conclusionCanceled }

// Decide returns the steps that make Actions run once for each batch. A run of the trunk is never touched.
// A lane run that is active is canceled. On the integration branch an active run at another commit than Tip is canceled, an active run at Tip is canceled until the gate at Tip is green,
// and once the gate is green the newest run of each workflow whose runs at Tip are all canceled is started again.
// On a branch that Moved, only the runs at other commits than the new tip are canceled, and nothing is started again.
func Decide(in Input) []Step {
	switch {
	case !in.Enabled:
		return nil
	case in.Kind == Lane:
		return cancelActive(in.Runs, func(Run) bool { return true })
	case in.Kind != Integration:
		return nil
	case in.Moved:
		return cancelActive(in.Runs, func(r Run) bool { return r.HeadSHA != in.Tip })
	}

	steps := cancelActive(in.Runs, func(r Run) bool { return r.HeadSHA != in.Tip || !in.GateGreen })

	if in.GateGreen {
		steps = append(steps, rerunCancelled(in.Runs, in.Tip)...)
	}

	return steps
}

// cancelActive lists a cancel for each active run that the test accepts.
func cancelActive(runs []Run, accept func(Run) bool) []Step {
	var steps []Step

	for _, run := range runs {
		if run.active() && accept(run) {
			steps = append(steps, Step{Action: ActionCancel, ID: run.ID})
		}
	}

	return steps
}

// rerunCancelled lists a rerun of the newest run, by id, of each workflow whose runs at the tip are all canceled. The steps are in the order of the ids.
func rerunCancelled(runs []Run, tip string) []Step {
	newest, spoiled := canceledAtTip(runs, tip)

	var steps []Step

	for workflow, id := range newest {
		if !spoiled[workflow] {
			steps = append(steps, Step{Action: ActionRerun, ID: id})
		}
	}

	slices.SortFunc(steps, func(a, b Step) int { return cmp.Compare(a.ID, b.ID) })

	return steps
}

// canceledAtTip reads the runs at the tip: newest is the highest id of the canceled runs of each workflow, and spoiled holds each workflow that has a run at the tip that is not canceled.
func canceledAtTip(runs []Run, tip string) (newest map[string]int64, spoiled map[string]bool) {
	newest = map[string]int64{}
	spoiled = map[string]bool{}

	for _, run := range runs {
		switch {
		case run.HeadSHA != tip:
		case !run.canceled():
			spoiled[run.Workflow] = true
		default:
			newest[run.Workflow] = max(newest[run.Workflow], run.ID)
		}
	}

	return newest, spoiled
}

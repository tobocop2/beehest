package ciruns

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/model"
)

// Runs is what Sweep needs from a forge: the runs and the tip of a branch, the cancel and the rerun of one run, and the count of workflows that are not disabled.
type Runs interface {
	WorkflowRuns(ctx context.Context, branch, tip string) ([]model.WorkflowRun, error)
	BranchTip(ctx context.Context, branch string) (string, error)
	CancelRun(ctx context.Context, id int64) error
	RerunRun(ctx context.Context, id int64) error
	ActiveWorkflows(ctx context.Context) (int, error)
}

// Request is one sweep of the runs of Branch. Kind, Tip and GateGreen are the fields of Input.
type Request struct {
	Branch    string
	Kind      string
	Tip       string
	GateGreen bool
}

// Result lists the ids of the runs that the sweep canceled and started again. Both lists are never nil.
type Result struct {
	Canceled []int64
	Rerun    []int64
	// Failure is the read or the write of the forge that ended the sweep early, or empty. The caller of Sweep sets it: a sweep that fails breaks nothing, so it ends no run.
	Failure string
}

// Sweep reads the runs of the branch, decides, and writes each step. A repository with no active workflow has nothing to sweep, so the sweep reads no run.
// The runs are read again at each call, so a run that the forge made after an earlier call is met at the next one. A failed write ends the sweep and returns what it did before.
// A cancel that the forge refuses because the run has ended is no failure.
func Sweep(ctx context.Context, runs Runs, req Request) (Result, error) {
	done := Result{Canceled: []int64{}, Rerun: []int64{}}

	active, err := runs.ActiveWorkflows(ctx)
	if err != nil || active == 0 {
		return done, err
	}

	in, err := read(ctx, runs, req)
	if err != nil {
		return done, err
	}

	for _, step := range Decide(in) {
		if err := write(ctx, runs, req.Branch, step, &done); err != nil {
			return done, fmt.Errorf("%s workflow run %d of branch %s: %w", step.Action, step.ID, req.Branch, err)
		}
	}

	return done, nil
}

// read reads the runs of the branch and builds the input of the decision. The tip of an integration branch is read after the runs, so a run of a newer commit is never taken for an old one.
// A branch that moved past the tip of the request has a tip that no gate has passed on.
func read(ctx context.Context, runs Runs, req Request) (Input, error) {
	in := Input{Kind: req.Kind, Enabled: true}
	if req.Kind == Integration {
		in.Tip, in.GateGreen = req.Tip, req.GateGreen
	}

	listed, err := runs.WorkflowRuns(ctx, req.Branch, in.Tip)
	if err != nil {
		return in, err
	}

	in.Runs = runsOf(listed)
	if req.Kind != Integration {
		return in, nil
	}

	return atTheTipNow(ctx, runs, req, in)
}

// atTheTipNow reads the tip of the branch again and marks an input whose tip the branch has left.
func atTheTipNow(ctx context.Context, runs Runs, req Request, in Input) (Input, error) {
	now, err := runs.BranchTip(ctx, req.Branch)
	if now != req.Tip {
		in.Tip, in.Moved = now, true
	}

	return in, err
}

// runsOf turns the runs of the forge into the runs of the decision.
func runsOf(listed []model.WorkflowRun) []Run {
	out := make([]Run, len(listed))
	for i, run := range listed {
		out[i] = Run(run)
	}

	return out
}

// write does one step and adds its run to the list of the result.
func write(ctx context.Context, runs Runs, branch string, step Step, done *Result) error {
	if step.Action == ActionRerun {
		if err := runs.RerunRun(ctx, step.ID); err != nil {
			return err
		}

		done.Rerun = append(done.Rerun, step.ID)

		return nil
	}

	if err := runs.CancelRun(ctx, step.ID); err != nil {
		return refusedCancel(ctx, runs, branch, step.ID, err)
	}

	done.Canceled = append(done.Canceled, step.ID)

	return nil
}

// refusedCancel returns nil when the run ended between the list and the cancel, so that nothing is left to cancel. It returns the refusal in every other case.
func refusedCancel(ctx context.Context, runs Runs, branch string, id int64, refusal error) error {
	listed, err := runs.WorkflowRuns(ctx, branch, "")
	if err != nil {
		return refusal
	}

	for _, run := range runsOf(listed) {
		if run.ID == id && run.active() {
			return refusal
		}
	}

	return nil
}

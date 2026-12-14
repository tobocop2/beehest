package ciruns

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/model"
)

// Runs is what Sweep needs from a forge: the runs of a branch, the cancel and the rerun of one run, and the count of workflows that are not disabled.
type Runs interface {
	WorkflowRuns(ctx context.Context, branch string) ([]model.WorkflowRun, error)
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

// Result lists the ids of the runs that the sweep cancelled and started again. Both lists are never nil.
type Result struct {
	Cancelled []int64
	Rerun     []int64
}

// Sweep reads the runs of the branch, decides, and writes each step. A repository with no active workflow has nothing to sweep, so the sweep reads no run.
// The runs are read again at each call, so a run that GitHub made after an earlier call is met at the next one. A failed write ends the sweep and returns what it did before.
func Sweep(ctx context.Context, runs Runs, req Request) (Result, error) {
	done := Result{Cancelled: []int64{}, Rerun: []int64{}}

	active, err := runs.ActiveWorkflows(ctx)
	if err != nil || active == 0 {
		return done, err
	}

	listed, err := runs.WorkflowRuns(ctx, req.Branch)
	if err != nil {
		return done, err
	}

	for _, step := range Decide(Input{Kind: req.Kind, Tip: req.Tip, Enabled: true, GateGreen: req.GateGreen, Runs: runsOf(listed)}) {
		if err := write(ctx, runs, step, &done); err != nil {
			return done, fmt.Errorf("%s workflow run %d of branch %s: %w", step.Action, step.ID, req.Branch, err)
		}
	}

	return done, nil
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
func write(ctx context.Context, runs Runs, step Step, done *Result) error {
	if step.Action == ActionRerun {
		if err := runs.RerunRun(ctx, step.ID); err != nil {
			return err
		}

		done.Rerun = append(done.Rerun, step.ID)

		return nil
	}

	if err := runs.CancelRun(ctx, step.ID); err != nil {
		return err
	}

	done.Cancelled = append(done.Cancelled, step.ID)

	return nil
}

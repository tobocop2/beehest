package flow

import (
	"context"
	"errors"
	"fmt"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/workflow"
)

// gateGreenKeyword names the keyword of ci_sweep that says the gate at the tip is green.
const gateGreenKeyword = "gate_green"

// ciSweepKind is the step kind and the builtin name of ci_sweep.
const ciSweepKind = "ci_sweep"

// ciSweep cancels and reruns the Actions runs of a branch for a project that sets vars.ci_once. A project that does not set it gets no read and no write.
// The run must hold a trusted claim, so a run that lost its item cancels nothing.
func (s *script) ciSweep(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var (
		req   ciruns.Request
		label string
	)

	err := unpack(b, args, kwargs, map[string]any{branchKeyword: &req.Branch, kindKeyword: &req.Kind, tipField: &req.Tip, gateGreenKeyword: &req.GateGreen, nameKeyword: &label})
	if err == nil {
		err = errors.Join(workflow.NotEmpty(branchKeyword, req.Branch), workflow.NotEmpty(kindKeyword, req.Kind), integrationNeedsTip(req), notTheTrunk(req.Branch, s.Project().BaseBranch))
	}

	if err != nil {
		return nil, err
	}

	return s.durable(ciSweepKind, label, func(ctx context.Context, _ string) (stepResult, error) { return s.sweepRuns(ctx, req) })
}

// sweepRuns does the sweep of the request when the project sets vars.ci_once, and returns what it did even when a write failed.
func (s *script) sweepRuns(ctx context.Context, req ciruns.Request) (stepResult, error) {
	done := ciruns.Result{Canceled: []int64{}, Rerun: []int64{}}

	if !s.Project().CIOnce() {
		return stepResult{Outputs: ciSweepOutputs(done)}, nil
	}

	done, err := s.writes().SweepRuns(ctx, s.in.Project, req)

	return stepResult{Outputs: ciSweepOutputs(done)}, err
}

// notTheTrunk refuses a sweep of the trunk, whatever kind the call gives, so that a run of the trunk is never read, canceled or started again.
func notTheTrunk(branch, trunk string) error {
	if branch != trunk {
		return nil
	}

	return fmt.Errorf("%s is the trunk, and ci_sweep never touches the runs of the trunk: name an item branch or an integration branch", branch)
}

// integrationNeedsTip refuses a sweep of an integration branch that names no tip, since every run would then count as a run of another commit.
func integrationNeedsTip(req ciruns.Request) error {
	if req.Kind == ciruns.Integration {
		return workflow.NotEmpty(tipField, req.Tip)
	}

	return nil
}

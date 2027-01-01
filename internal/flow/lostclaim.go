package flow

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/proc"
)

// gateCutStepName is the step that the library records when a run cancels its gates. Its output lists the ids that the cancel reached. The name is in stored histories.
const gateCutStepName = "DBOS.cancelWorkflows"

// errGateCut is the cause that ends the context of a canceled gate. It stops the host job of a project gate and of a gate program.
var errGateCut = errors.Join(gatepkg.ErrCanceled, host.ErrCanceled)

// errWaitCut is the cause that ends the context of a canceled command. It stops no host job, so a resume waits for the same job.
var errWaitCut = errors.New("the wait for the command was canceled")

// stopLostGates cancels the gates of a run that lost its claim, as a cancel by the user does. It runs when the work of the run has ended, so the run queues no gate after it.
// The run stays open until the store took the cancel. An engine that no longer owns the run cancels nothing: the gates belong to the engine that continues the run.
// A stop of the engine is no loss: the next engine waits for the gates.
func (e *Engine) stopLostGates(ctx dbos.Context, run, item, project string) {
	if _, lost := e.claimed(run, item, project); lost == nil {
		return
	}

	for err := e.cancelGates(ctx, run); err != nil && !leftRun(err) && proc.Sleep(e.ctx, cmp.Or(e.deps.Clock.Poll, trustPoll)) == nil; err = e.cancelGates(ctx, run) {
		e.logger.Warn("cannot cancel the gates of a run that lost its claim; the engine tries again", "run", run, "error", err)
	}
}

// leftRun reports whether err says that this execution no longer has the run: another engine continues it, or a user canceled it with its gates.
func leftRun(err error) bool {
	return errors.Is(err, dbos.ErrConflictingWorkflowID) || errors.Is(err, dbos.ErrWorkflowCancelled)
}

// cancelGates cancels the gates of the run in a recorded step of the run. The library makes the cancel, the record and the check of the owner in one transaction,
// so the cancel of an execution that lost the run is undone. The context of the run has ended with its claim, so the step runs without that end.
func (e *Engine) cancelGates(ctx dbos.Context, run string) error {
	gates, err := e.gatesOf(run)
	if err != nil || len(gates) == 0 {
		return err
	}

	own := dbos.WithoutCancel(ctx)
	if err := e.passRecorded(own, run); err != nil {
		return err
	}

	return dbos.CancelWorkflows(own, gates, dbos.WithCancelChildren()) //nolint:wrapcheck // stopLostGates logs the error with its context
}

// passRecorded moves the run past the last step that an earlier process recorded. A run that loses its claim before it replayed its steps would else record the cancel among them.
// The library has no call that sets the step id. It refuses a step with no function after the step took its id, and it records nothing.
func (e *Engine) passRecorded(ctx dbos.Context, run string) error {
	steps, err := dbos.GetWorkflowSteps(e.ctx, run)
	if err != nil {
		return fmt.Errorf("read the steps of %s: %w", run, err)
	}

	last := 0
	for _, step := range steps {
		last = max(last, step.StepID)
	}

	for {
		reached, err := dbos.GetStepID(ctx)
		if err != nil || reached >= last {
			return err //nolint:wrapcheck // stopLostGates logs the error with its context
		}

		_, _ = ctx.RunAsStep(ctx, nil) //nolint:errcheck // the refusal is the purpose
	}
}

// gatesOf lists what a cancel of the gates of the run must reach: each open gate, and the open build job of each canceled gate.
// A gate that a person holds is left out. It does not run, its job is stopped, and it stays held until its release.
func (e *Engine) gatesOf(run string) ([]string, error) {
	rows, err := e.store().Open(e.ctx, "", dbos.WithFilterParentWorkflowID(run), dbos.WithFilterName(exclusiveName), dbos.WithFilterLoadInput(true))
	ids, jobsErr := e.strandedJobs(run)

	if err := errors.Join(err, jobsErr); err != nil {
		return nil, fmt.Errorf("read the gates of %s: %w", run, err)
	}

	for _, row := range rows {
		if _, gate := gateInputOf(row.Input); gate && row.QueueName != heldQueueName {
			ids = append(ids, row.ID)
		}
	}

	return ids, nil
}

// strandedJobs lists the open build jobs of the canceled gates of the run.
func (e *Engine) strandedJobs(run string) ([]string, error) {
	jobs, err := e.store().Open(e.ctx, "", dbos.WithFilterName(hostJobName))
	stranded, strandedErr := canceledGatesWithAJob(e.ctx, e.store())

	if err := errors.Join(err, strandedErr); err != nil {
		return nil, err
	}

	var ids []string

	for _, job := range jobs {
		if slices.ContainsFunc(stranded, func(row dbos.WorkflowStatus) bool {
			return row.ID == job.ParentWorkflowID && row.ParentWorkflowID == run
		}) {
			ids = append(ids, job.ID)
		}
	}

	return ids, nil
}

// cutReason says what an earlier process did to the gates of a run that lost its claim. It is empty when the run recorded no cancel of them.
// The step of a cancel that the store refused holds the error. Its gates are still open, and stopLostGates cancels them when this execution ends.
func cutReason(steps []dbos.StepInfo) string {
	if gateCut(steps, -1) < 0 {
		return ""
	}

	if slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == gateCutStepName && step.Error == nil }) {
		return "the engine that lost it canceled the gates of the run and stopped before the run ended"
	}

	return "the engine that lost it tried to cancel the gates of the run, but the state database refused the cancel, and the engine stopped before the run ended"
}

// gateCut returns the id of the first step that canceled the gates of the run for a lost claim, or that tried to, or limit when there is none.
func gateCut(steps []dbos.StepInfo, limit int) int {
	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == gateCutStepName })
	if at < 0 {
		return limit
	}

	return steps[at].StepID
}

// reopenCutGates puts each gate that the run canceled for a lost claim back to work. The run replays its steps and waits for the same gate.
// The rewind of the run drops the steps that name the gates, so a gate that is canceled after the resume stays canceled.
func (c *Client) reopenCutGates(steps []dbos.StepInfo, opts ...dbos.RewindWorkflowOption) error {
	for _, step := range steps {
		text, ok := step.Output.(string)
		if !ok || step.Error != nil || step.StepName != gateCutStepName {
			continue
		}

		var ids []string
		if err := json.Unmarshal([]byte(text), &ids); err != nil {
			return fmt.Errorf("read the canceled gates of step %d: %w", step.StepID, err)
		}

		for _, id := range ids {
			if err := c.reopenCutGate(id, opts...); err != nil {
				return fmt.Errorf("reopen the gate %s: %w", id, err)
			}
		}
	}

	return nil
}

// reopenCutGate puts one gate back to work when it is still canceled. A build job goes back to work with its gate only.
// A gate that a person held in the moment of the cancel goes back to the held queue, and its job stays canceled.
func (c *Client) reopenCutGate(id string, opts ...dbos.RewindWorkflowOption) error {
	row, err := c.row(id)
	if err != nil || row.Name != exclusiveName || stateOf(row.Status) != runCancelled {
		return err
	}

	if in, gate := gateInputOf(row.Input); gate && row.QueueName == heldQueueName {
		return c.reopen(id, append(slices.Clone(opts), dbos.WithRewindQueue(heldQueueName), dbos.WithRewindQueuePartitionKey(in.Project))...)
	}

	return c.reopenCanceledPhase(id, opts...)
}

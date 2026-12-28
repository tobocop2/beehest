package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/proc"
)

// lostClaimAttribute names the attribute of a gate that the engine canceled because the run of the gate lost its claim.
const lostClaimAttribute = "lost_claim"

// errGateCut is the cause that ends the context of a canceled gate. It stops the host job of a project gate and of a gate program.
var errGateCut = errors.Join(gatepkg.ErrCanceled, host.ErrCanceled)

// stoppedForClaim reports whether the row is a gate that the engine canceled because its run lost the claim, and that no resume put back to work.
func stoppedForClaim(row dbos.WorkflowStatus) bool {
	var stopped bool

	found, err := decodeAttribute(row, lostClaimAttribute, &stopped)

	return found && err == nil && stopped
}

// stopLostGates cancels the gates of a run that lost its claim, as a cancel by the user does. It runs when the work of the run has ended, so the run queues no gate after it.
// The run stays open until the store took the cancel, so an engine that dies first finds the loss and the gates again. A stop of the engine is no loss: the next engine waits for the gates.
func (e *Engine) stopLostGates(run, item string) {
	if _, lost := e.claimed(run, item); lost == nil {
		return
	}

	for ended := e.ctx.Err(); ended == nil; ended = proc.Sleep(e.ctx, cmp.Or(e.deps.Clock.Poll, trustPoll)) {
		err := e.cancelGates(e.ctx, run)
		if err == nil {
			return
		}

		e.logger.Warn("cannot cancel the gates of a run that lost its claim; the engine tries again", "run", run, "error", err)
	}
}

// cancelGates marks and cancels each open gate of the run, and each canceled one whose build job is still open. The mark comes first, so a resume finds each gate that the cancel reached.
func (e *Engine) cancelGates(ctx context.Context, run string) error {
	gates, err := e.gatesOf(ctx, run)
	if err != nil || len(gates) == 0 {
		return err
	}

	for _, id := range gates {
		if err := dbos.SetWorkflowAttributes(e.ctx, id, map[string]any{lostClaimAttribute: true}, dbos.WithMergeAttributes()); err != nil {
			return fmt.Errorf("mark the gate %s: %w", id, err)
		}
	}

	return dbos.CancelWorkflows(dbos.WithoutCancel(e.ctx), gates, dbos.WithCancelChildren()) //nolint:wrapcheck // stopLostGates logs the error with its context
}

// gatesOf lists the ids of the gates that the run queued and that are open, or canceled with an open build job.
func (e *Engine) gatesOf(ctx context.Context, run string) ([]string, error) {
	rows, err := e.store().Open(ctx, "", dbos.WithFilterParentWorkflowID(run), dbos.WithFilterName(exclusiveName), dbos.WithFilterLoadInput(true))
	stranded, strandedErr := canceledGatesWithAJob(ctx, e.store())

	if err := errors.Join(err, strandedErr); err != nil {
		return nil, fmt.Errorf("read the gates of %s: %w", run, err)
	}

	var gates []string

	for _, row := range append(rows, stranded...) {
		if _, gate := gateInputOf(row.Input); gate && row.ParentWorkflowID == run {
			gates = append(gates, row.ID)
		}
	}

	return gates, nil
}

// reopenLostGates puts each gate of the run that a lost claim canceled back to work. The run replays its steps and waits for the same gate.
// A marked gate that is not canceled only loses its mark: an earlier resume put it back and stopped before the clear.
func (c *Client) reopenLostGates(run string, opts ...dbos.RewindWorkflowOption) error {
	rows, err := c.store().Exact(dbos.WithFilterParentWorkflowID(run), dbos.WithFilterName(exclusiveName))
	if err != nil {
		return fmt.Errorf("read the gates of %s: %w", run, err)
	}

	for _, row := range rows {
		if !stoppedForClaim(row) {
			continue
		}

		if err := c.reopenLostGate(row, opts...); err != nil {
			return fmt.Errorf("reopen the gate %s: %w", row.ID, err)
		}
	}

	return nil
}

// reopenLostGate puts one marked gate back to work, or clears its mark when it is not canceled.
func (c *Client) reopenLostGate(row dbos.WorkflowStatus, opts ...dbos.RewindWorkflowOption) error {
	if stateOf(row.Status) == runCancelled {
		return c.reopenCanceledPhase(row.ID, opts...)
	}

	return c.clearLostClaim(row)
}

// reopenStopped puts a canceled gate or build job back to work and clears the mark of a gate that lost its claim.
func (c *Client) reopenStopped(row dbos.WorkflowStatus, opts ...dbos.RewindWorkflowOption) error {
	if err := c.reopen(row.ID, opts...); err != nil {
		return err
	}

	return c.clearLostClaim(row)
}

// clearLostClaim removes the mark of a gate that a resume put back to work, so a later cancel of the gate stays a cancel. A row with no mark is not written.
func (c *Client) clearLostClaim(row dbos.WorkflowStatus) error {
	if !stoppedForClaim(row) {
		return nil
	}

	return dbos.SetWorkflowAttributes(c.flow, row.ID, map[string]any{lostClaimAttribute: nil}, dbos.WithMergeAttributes()) //nolint:wrapcheck // the caller names the gate
}

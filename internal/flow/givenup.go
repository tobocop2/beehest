package flow

import (
	"context"
	"errors"
	"strconv"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/ledger"
)

const (
	// givenUpAttribute holds on a run the time of the last give-up that an engine recorded, so each give-up gives one notice.
	givenUpAttribute = "beehest.givenUp"
	// givenUpCause is what a notice says of a run that the workflow library gave up.
	givenUpCause = "the engine started its run too many times and gave it up"
	// givenUpHappened is what a command says of such a run, in the words of its notice.
	givenUpHappened = "stopped for good: " + givenUpCause
)

// givenUp reports whether the workflow library gave the run up after too many starts.
func (r run) givenUp() bool { return r.Status.Status == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded }

// recordGivenUp records each item run that the workflow library gave up since the last look. Such a run never reaches the end that releases its claim and records its notice.
// An engine that lost its database records none, and neither does the engine of a dry run.
func (e *Engine) recordGivenUp() {
	if e.holder.reason() != nil || e.walksOneRun {
		return
	}

	rows, err := e.store().List(dbos.WithFilterName(itemName), dbos.WithFilterStatus(dbos.WorkflowStatusMaxRecoveryAttemptsExceeded), dbos.WithFilterLoadInput(true))
	if err != nil {
		e.warnNotices(err)

		return
	}

	for _, row := range rows {
		if !giveUpRecorded(row) {
			e.warnNotices(e.recordOneGivenUp(row))
		}
	}
}

// recordOneGivenUp releases the claim of the run of the row, so the resume that the notice names can take the item, and records the notice.
// The worktree stays for that resume. A run that a later run of its item replaced gets neither: beehest resume continues the later run.
// The mark comes last, so an engine that stops before it does the work again.
func (e *Engine) recordOneGivenUp(row dbos.WorkflowStatus) error {
	in, err := run{Status: row}.input()
	if err != nil {
		return err
	}

	last, _, err := latestRun(e.store(), in.Item)
	if err != nil {
		return err
	}

	if last.Status.ID == row.ID {
		if err = e.releaseAndRecord(row.ID, in); err != nil {
			return err
		}
	}

	return dbos.SetWorkflowAttributes(e.ctx, row.ID, map[string]any{givenUpAttribute: giveUpMark(row)}, dbos.WithMergeAttributes())
}

// releaseAndRecord releases the claim of the run and records its notice when the project has a notify command.
func (e *Engine) releaseAndRecord(id string, in ItemInput) error {
	e.releaseGivenUp(id, in)

	if len(e.facts(in.Project).Notify) == 0 {
		return nil
	}

	return e.recordNotice(e.noticeCtx, id, in)
}

// giveUpMark is the time of the last give-up of the run of the row, as givenUpAttribute holds it.
func giveUpMark(row dbos.WorkflowStatus) string {
	return strconv.FormatInt(endOf(row).UnixMilli(), 10)
}

// giveUpRecorded reports whether an engine recorded the last give-up of the run of the row.
func giveUpRecorded(row dbos.WorkflowStatus) bool {
	return row.Attributes[givenUpAttribute] == giveUpMark(row)
}

// givenUpEnd is the end of a run that was given up. It stays open until its give-up is recorded, so no notice goes out before the claim is released.
// The state stays empty, so the run sends nothing, when its parent failed or stopped: the parent sends the notice.
func (e *Engine) givenUpEnd(one runEnd) (runEnd, bool) {
	if !giveUpRecorded(one.run.Status) {
		return one, true
	}

	told, err := e.parentEnded(one.row.Run)
	if err != nil {
		e.warnNotices(err)

		return one, true
	}

	if !told {
		one.state, one.cause = runFailed, givenUpCause
	}

	return one, false
}

// parentEnded reports whether the run has a parent that failed or stopped.
func (e *Engine) parentEnded(id string) (bool, error) {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterLoadInput(true))
	if err != nil || len(rows) == 0 {
		return false, err
	}

	in, err := run{Status: rows[0]}.input()
	if err != nil || in.Parent == "" {
		return false, err
	}

	parents, err := e.statusByID([]string{in.Parent})
	if err != nil || parents[in.Parent].ID == "" {
		return false, err
	}

	state := settledState(run{Status: parents[in.Parent]})

	return state == runFailed || state == runStopped, nil
}

// releaseGivenUp releases the claim of the run that was given up. It holds probe.lock, so no beehest resume claims the item in between.
// A release that fails is logged: the claim then ends with its lease.
func (e *Engine) releaseGivenUp(id string, in ItemInput) {
	ctx, cancel := ReleaseDeps{Clock: e.deps.Clock}.limit(context.WithoutCancel(e.ctx))
	defer cancel()

	err := e.asClient().underProbe(func() error { return e.releaseSaved(ctx, id, in) })
	if err != nil && !errors.Is(err, errNoOwner) {
		e.logger.Warn("cannot release the item of a run that was given up", "item", in.Item, "error", err)
	}
}

// releaseSaved releases the claim with the token that the run saved.
func (e *Engine) releaseSaved(ctx context.Context, id string, in ItemInput) error {
	saved, err := savedOwner(e.dir, id)
	if err != nil {
		return err
	}

	a := &attempt{id: id, in: in, owner: saved}
	if a.owner, err = releaseOwner(e.ctx, a); err != nil {
		return err
	}

	return e.giveClaim(ctx, a)
}

// givenUpNote says what happened to a run that the engine gave up, in the words of its notice. The latest run of its item also gets the command that goes on with it.
// It is empty for any other run.
func (c *Client) givenUpNote(row dbos.WorkflowStatus) (string, error) {
	given := run{Status: row}
	if !given.givenUp() {
		return "", nil
	}

	note := givenUpHappened

	if in, unread := given.input(); unread == nil {
		last, _, err := latestRun(c.store(), in.Item)
		if err != nil || last.Status.ID != row.ID {
			return note, err
		}

		note += ". " + noticeStep(runEnd{run: given, row: ledger.Notice{Item: in.Item}, state: runFailed}, c.version)
	}

	return note, nil
}

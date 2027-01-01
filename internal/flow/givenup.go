package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/ledger"
)

const (
	// maxRecoveries is the number of times that the workflow library starts an item run again before it gives the run up.
	maxRecoveries = 100
	// givenUpAttribute holds on a run the time of the last give-up that an engine recorded, so each give-up gives one notice.
	givenUpAttribute = "beehest.givenUp"
	// givenUpCause is what a notice says of a run that the workflow library gave up.
	givenUpCause = "the engine started its run too many times and gave it up"
	// givenUpHappened is what a command says of such a run, in the words of its notice.
	givenUpHappened = "stopped for good: " + givenUpCause
)

// givenUp reports whether the workflow library gave the run up after too many starts.
func (r run) givenUp() bool { return r.Status.Status == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded }

// pastRecoveries reports whether the run was started more often than the library allows. A cancel of a given-up run keeps this count.
func (r run) pastRecoveries() bool { return r.Status.Attempts > maxRecoveries+1 }

// failedFirst reports whether the canceled run ended before its cancel: it failed, or the workflow library gave it up. Its failure is on record, so only a rewind runs the failed step again.
func (r run) failedFirst() bool { return r.pastRecoveries() || hasClosedMark(r.Status) }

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

	// One time limit holds all releases of a look, so a stop does not wait for each run. The next look takes the runs that are left.
	ctx, cancel := ReleaseDeps{Clock: e.deps.Clock}.limit(context.WithoutCancel(e.ctx))
	defer cancel()

	for _, row := range rows {
		if !giveUpRecorded(row) && ctx.Err() == nil {
			e.warnNotices(e.recordOneGivenUp(ctx, row))
		}
	}
}

// recordOneGivenUp releases the claim of the run of the row, so the resume that the notice names can take the item, and records the notice.
// The worktree stays for that resume. A run that a later run of its item replaced gets neither: beehest resume continues the later run.
// The mark comes last, so an engine that stops before it does the work again.
func (e *Engine) recordOneGivenUp(ctx context.Context, row dbos.WorkflowStatus) error {
	in, err := run{Status: row}.input()
	if err != nil {
		return err
	}

	later, err := replaced(e.store(), row.ID, in.Item)
	if err != nil {
		return err
	}

	if !later {
		resumed, err := e.releaseAndRecord(ctx, row, in)
		if err != nil || resumed {
			return err
		}
	}

	return dbos.SetWorkflowAttributes(e.ctx, row.ID, map[string]any{givenUpAttribute: giveUpMark(row)}, dbos.WithMergeAttributes())
}

// replaced reports whether a later run of the item took the place of the run with the id. A later run is an attempt, or a pass of a round.
func replaced(c storeView, id, item string) (bool, error) {
	rows, err := c.List(dbos.WithFilterWorkflowIDPrefix(runPrefixes(item)...), dbos.WithFilterName(itemName))
	if err != nil {
		return false, fmt.Errorf("list the runs of item %s: %w", item, err)
	}

	return slices.ContainsFunc(rows, newerThan(id, item, rows)), nil
}

// releaseAndRecord releases the claim of the run of the row and records its notice when the project has a notify command.
// It does neither for a run that a person resumed since the look listed it.
func (e *Engine) releaseAndRecord(ctx context.Context, row dbos.WorkflowStatus, in ItemInput) (resumed bool, err error) {
	resumed, err = e.releaseGivenUp(ctx, row, in)
	if err != nil || resumed || len(e.facts(in.Project).Notify) == 0 {
		return resumed, err
	}

	return false, e.recordNotice(ctx, row.ID, in)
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
func givenUpEnd(one runEnd) (runEnd, bool) {
	if !giveUpRecorded(one.run.Status) {
		return one, true
	}

	one.state, one.cause = runFailed, givenUpCause

	return one, false
}

// releaseGivenUp releases the claim of the run of the row. It holds probe.lock, which a beehest resume holds while it takes the item, and reads the run again under it.
// A run that is not given up any more, or was given up again, keeps its claim, and resumed is true. A release that fails is logged: the claim then ends with its lease.
func (e *Engine) releaseGivenUp(ctx context.Context, row dbos.WorkflowStatus, in ItemInput) (resumed bool, err error) {
	err = e.asClient().underProbe(func() error {
		now, unread := e.workflowRow(row.ID)
		if unread != nil {
			return unread
		}

		if resumed = !(run{Status: now}).givenUp() || giveUpMark(now) != giveUpMark(row); resumed {
			return nil
		}

		if released := e.releaseSaved(ctx, row.ID, in); released != nil {
			e.logger.WarnContext(ctx, "cannot release the item of a run that was given up", "item", in.Item, "error", released)
		}

		return nil
	})

	return resumed, err
}

// releaseSaved releases the claim with the token that the run saved.
func (e *Engine) releaseSaved(ctx context.Context, id string, in ItemInput) error {
	saved, err := savedOwner(e.dir, id)
	if err != nil {
		return err
	}

	a := &attempt{id: id, in: in, owner: saved}

	a.owner, err = releaseOwner(e.ctx, a)
	if errors.Is(err, errNoOwner) {
		return e.asClient().giveUnrecorded(ctx, id)
	}

	if err != nil {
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
		later, err := replaced(c.store(), row.ID, in.Item)
		if err != nil || later {
			return note, err
		}

		note += ". " + noticeStep(runEnd{run: given, row: ledger.Notice{Item: in.Item}, state: runFailed}, c.version)
	}

	return note, nil
}

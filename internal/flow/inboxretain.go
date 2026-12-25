package flow

import (
	"context"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/inbox"
)

// deleteRuns deletes the runs with every run below them. Their messages go first: a crash between the two leaves runs with no messages,
// and never messages with no run, which a new run with the same id would read as its own.
func (e *Engine) deleteRuns(ids []string) error {
	if err := e.forgetMessages(ids); err != nil {
		return err
	}

	return e.forgetDeleted(ids, dbos.DeleteWorkflows(e.ctx, ids, dbos.WithDeleteChildren()))
}

// forgetMessages deletes the messages of the runs and of every run below them. It reads no tree when no run has a message.
func (e *Engine) forgetMessages(ids []string) error {
	held, err := e.inbox.Runs(context.Background())
	if err != nil || len(held) == 0 {
		return err
	}

	all := slices.Clone(ids)

	for _, id := range ids {
		below, err := e.store().under(id)
		if err != nil {
			return err
		}

		for _, row := range below {
			all = append(all, row.ID)
		}
	}

	return e.inbox.Forget(context.Background(), all)
}

// sweepInbox deletes the messages of the runs that are not in the workflow store: a run can tell its parent that it ended after the retention deleted the parent.
// It lists the messages before the runs, so a message to a run that starts in between stays.
func (e *Engine) sweepInbox() error {
	held, err := e.inbox.Runs(context.Background())
	if err != nil {
		return err
	}

	var gone []inbox.Held

	for part := range slices.Chunk(held, closedBatch) {
		left, err := e.withoutRun(part)
		if err != nil {
			return err
		}

		gone = append(gone, left...)
	}

	return e.inbox.ForgetHeld(context.Background(), gone)
}

// withoutRun returns the entries whose run is not in the workflow store.
func (e *Engine) withoutRun(held []inbox.Held) ([]inbox.Held, error) {
	ids := make([]string, len(held))
	for i, one := range held {
		ids[i] = one.Run
	}

	rows, err := e.store().Exact(dbos.WithFilterWorkflowIDs(ids...))
	if err != nil {
		return nil, fmt.Errorf("list the runs that have messages: %w", err)
	}

	return slices.DeleteFunc(slices.Clone(held), func(one inbox.Held) bool {
		return slices.ContainsFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ID == one.Run })
	}), nil
}

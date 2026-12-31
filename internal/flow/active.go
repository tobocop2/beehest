package flow

import (
	"context"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// Active reports whether an open run of this build works or waits on the clock and not for a person. A run that only waits for its child runs, in gather or in first_of, counts through them.
func (e *Engine) Active() (bool, error) {
	rows, err := e.store().List(dbos.WithFilterName(itemName), dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed))
	if err != nil {
		return false, fmt.Errorf("list the open runs: %w", err)
	}

	client := e.asClient()

	for _, row := range rows {
		// A run of another build never runs on this engine.
		if _, waits := e.childWaits.Load(row.ID); waits || row.ApplicationVersion != e.version {
			continue
		}

		if waits, err := client.waitsForAPerson(row.ID); err != nil || !waits {
			return err == nil, err
		}
	}

	return false, nil
}

// onlyWaitsForChildren marks the run until the returned func is called.
func (e *Engine) onlyWaitsForChildren(run string) (done func()) {
	e.childWaits.Store(run, true)

	return func() { e.childWaits.Delete(run) }
}

// gatherAs is gather with the run marked as one that only waits for its child runs.
func (e *Engine) gatherAs(ctx context.Context, run string, in ItemInput, refs []spawnedRun, rule gatherRule) (gathered, error) {
	defer e.onlyWaitsForChildren(run)()

	return e.gather(ctx, in, refs, rule)
}

// waitsForAPerson reports whether the run asks a question or waits for the owner to merge.
func (c *Client) waitsForAPerson(id string) (bool, error) {
	question, _, err := c.waitOf(id)
	if err != nil || question != "" {
		return question != "", err
	}

	merge, err := c.mergeOf(id)

	return merge == mergeOwner, err
}

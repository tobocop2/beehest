package flow

import (
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// Active reports whether an open run of this build works or waits on the clock and not for a person. A run with open child runs counts through them.
func (e *Engine) Active() (bool, error) {
	rows, err := e.store().List(dbos.WithFilterName(itemName), dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed))
	if err != nil {
		return false, fmt.Errorf("list the open runs: %w", err)
	}

	parents, client := e.openParents(rows), e.asClient()

	for _, row := range rows {
		if row.ApplicationVersion != e.version || parents[row.ID] {
			continue
		}

		if waits, err := client.waitsForAPerson(row.ID); err != nil || !waits {
			return err == nil, err
		}
	}

	return false, nil
}

// openParents is the set of the runs that have an open child run of this build.
func (e *Engine) openParents(rows []dbos.WorkflowStatus) map[string]bool {
	parents := map[string]bool{}

	for _, row := range rows {
		// A run of another build never runs on this engine.
		if row.ApplicationVersion == e.version {
			parents[row.ParentWorkflowID] = true
		}
	}

	return parents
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

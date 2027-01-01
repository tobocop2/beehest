package flow

import (
	"context"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// Active reports whether an open run of this build works or waits on the clock and not for a person. A run that only waits for its child runs, in gather or in first_of, counts through them.
func (e *Engine) Active() (bool, error) {
	// The marks come before the list. A run that enters its wait after this can have a new child that the list lacks.
	marked := e.marked()

	rows, err := e.store().List(dbos.WithFilterName(itemName), dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed))
	if err != nil {
		return false, fmt.Errorf("list the open runs: %w", err)
	}

	listed := idsOf(rows)

	for _, row := range rows {
		// A run of another build never runs on this engine.
		if row.ApplicationVersion != e.version {
			continue
		}

		if idle, err := e.waitsElsewhere(row.ID, marked[row.ID], listed); err != nil || !idle {
			return err == nil, err
		}
	}

	return false, nil
}

// idsOf returns the ids of the rows.
func idsOf(rows []dbos.WorkflowStatus) map[string]bool {
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		ids[row.ID] = true
	}

	return ids
}

// waitsElsewhere reports whether the run has no work of its own: it only waits for its child runs, or it waits for a person. marked says that the run was marked
// before the list, and listed holds the ids of the open runs of the list. A run that first_of watches and that ended is work for the run, with or without a notice.
func (e *Engine) waitsElsewhere(run string, marked bool, listed map[string]bool) (bool, error) {
	// A run with no mark now has no list, so holds is false for it.
	watched, _ := e.childWaits.Load(run)
	if ids, holds := watched.([]string); marked && holds {
		return e.allOpen(slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return listed[id] }))
	}

	return e.asClient().waitsForAPerson(run)
}

// allOpen reports whether each of the runs is still open. A run under a move is open, although the list of Active lacks it.
func (e *Engine) allOpen(ids []string) (bool, error) {
	if len(ids) == 0 {
		return true, nil // a filter with no id would list every run
	}

	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(ids...))
	if err != nil {
		return false, fmt.Errorf("read the runs that a first_of call watches: %w", err)
	}

	// A call can name one run twice, so each id looks for its row.
	ended := slices.ContainsFunc(ids, func(id string) bool {
		return !slices.ContainsFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ID == id && !(run{Status: row}).terminal() })
	})

	return !ended, nil
}

// marked returns the ids of the runs that only wait for their child runs.
func (e *Engine) marked() map[string]bool {
	ids := map[string]bool{}

	e.childWaits.Range(func(key, _ any) bool {
		if id, isRun := key.(string); isRun {
			ids[id] = true
		}

		return true
	})

	return ids
}

// onlyWaitsForChildren marks the run until the returned func is called. watched lists the runs whose end gives the run work before the call reads them.
// gather passes none: it needs the end of each of its runs, and it reads them at each poll.
func (e *Engine) onlyWaitsForChildren(run string, watched []string) (done func()) {
	e.childWaits.Store(run, watched)

	return func() { e.childWaits.Delete(run) }
}

// gatherAs is gather with the run marked as one that only waits for its child runs. A gather with a deadline waits on the clock too, so its run has no mark.
func (e *Engine) gatherAs(ctx context.Context, run string, in ItemInput, refs []spawnedRun, rule gatherRule) (gathered, error) {
	if rule.end.IsZero() {
		defer e.onlyWaitsForChildren(run, nil)()
	}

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

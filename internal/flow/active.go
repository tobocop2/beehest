package flow

import (
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// childWait is one wait of a run for its child runs, and watched lists the runs whose end gives the run work before it reads them.
// Each wait is a value of its own, so Active sees a run that left one wait and entered the next.
type childWait struct {
	watched atomic.Pointer[[]string]
}

// Active reports whether an open run of this build works or waits on the clock and not for a person. A run that only waits for its child runs, in a gather or a first_of call with no timeout, counts through them.
func (e *Engine) Active() (bool, error) {
	// The waits come before the list. A run that enters a wait after this can have a new child that the list lacks.
	marked := e.marked()

	rows, err := e.store().List(dbos.WithFilterName(itemName), openFilter())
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

// openFilter keeps the runs that Active counts as open.
func openFilter() dbos.ListWorkflowsOption {
	return dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed)
}

// idsOf returns the ids of the rows.
func idsOf(rows []dbos.WorkflowStatus) map[string]bool {
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		ids[row.ID] = true
	}

	return ids
}

// waitsElsewhere reports whether the run has no work of its own: it only waits for its child runs, or it waits for a person. before is the wait of the run
// before the list, or nil, and listed holds the ids of the open runs of the list. A watched run that ended is work for the run until the run reads it,
// and so is one that was opened again since. A run that asks has work while it has an open child run that the list lacks.
func (e *Engine) waitsElsewhere(run string, before *childWait, listed map[string]bool) (bool, error) {
	if now, _ := e.childWaits.Load(run); before != nil && now == before {
		return e.allMoving(slices.DeleteFunc(slices.Clone(*before.watched.Load()), func(id string) bool { return listed[id] }))
	}

	asks, err := e.asClient().waitsForAPerson(run)
	if err != nil || !asks {
		return false, err
	}

	// The run can have started a child run and asked after the list.
	return e.noChildBeyond(run, listed)
}

// noChildBeyond reports whether every open child run of the run is in listed.
func (e *Engine) noChildBeyond(run string, listed map[string]bool) (bool, error) {
	children, err := e.store().List(dbos.WithFilterParentWorkflowID(run), dbos.WithFilterName(itemName), openFilter())
	if err != nil {
		return false, fmt.Errorf("list the child runs of a run that asks: %w", err)
	}

	return !slices.ContainsFunc(children, func(child dbos.WorkflowStatus) bool { return !listed[child.ID] }), nil
}

// allMoving reports whether a live mover holds each of the runs. The list of Active lacks such a run, although it did not end.
func (e *Engine) allMoving(ids []string) (bool, error) {
	if len(ids) == 0 {
		return true, nil // a filter with no id would list every run
	}

	view := e.store()

	rows, err := view.Exact(dbos.WithFilterWorkflowIDs(ids...))
	if err != nil {
		return false, fmt.Errorf("read the child runs that a run waits for: %w", err)
	}

	moving, err := view.allUnderMove(rows, ids)
	if err != nil {
		return false, fmt.Errorf("read the child runs that a run waits for: %w", err)
	}

	return moving, nil
}

// rowWithID returns the row of id, or a row with no status, which no move holds.
func rowWithID(rows []dbos.WorkflowStatus, id string) dbos.WorkflowStatus {
	at := slices.IndexFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ID == id })
	if at < 0 {
		return dbos.WorkflowStatus{}
	}

	return rows[at]
}

// marked returns the wait of each run that only waits for its child runs.
func (e *Engine) marked() map[string]*childWait {
	waits := map[string]*childWait{}

	e.childWaits.Range(func(key, value any) bool {
		// The map holds run ids and their waits only.
		id, isRun := key.(string)
		if wait, isWait := value.(*childWait); isRun && isWait {
			waits[id] = wait
		}

		return true
	})

	return waits
}

// onlyWaitsForChildren marks the run with a wait of its own until the returned func is called. watched lists the runs that the wait watches.
func (e *Engine) onlyWaitsForChildren(run string, watched []string) (done func()) {
	wait := &childWait{}
	wait.watched.Store(&watched)
	e.childWaits.Store(run, wait)

	return func() { e.childWaits.Delete(run) }
}

// markChildWait marks the run of a gather with the runs that its last read showed as open: the end of one of them is work for the run until the next read.
// A gather with a deadline waits on the clock too, so its run has no mark.
func (e *Engine) markChildWait(rule gatherRule, looks []look) {
	if !rule.end.IsZero() {
		return
	}

	var open []string

	for _, l := range looks {
		if l.open {
			open = append(open, l.ref.Run)
		}
	}

	rule.wait.watched.Store(&open)
	e.childWaits.Store(rule.parent.id, rule.wait)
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

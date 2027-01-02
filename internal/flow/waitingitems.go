package flow

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// An items queue has agents.max_concurrent places. An item that waits for a person gives its place back, for at most agents.max_waiting items of the queue.
// The engine computes the limit from the store each time and keeps no count, so a kill leaves no wrong number.

// askedQuery lists the question events that the open runs set. The tables are named by the caller, because on Postgres they are in the schema of the workflow library.
// The library reads one event of one run at a time, and it logs a warning for each event that the run did not set. This read is raw, so the engine reads only the events that are set.
// CROSS JOIN makes SQLite start from the open runs. With JOIN it reads the events of every finished run. The order of the two states is the order in the index of the library on the open runs, which SQLite uses only then.
const askedQuery = `SELECT e.workflow_uuid, e.key FROM %s r CROSS JOIN %s e WHERE r.status IN ('ENQUEUED', 'PENDING') AND e.workflow_uuid = r.workflow_uuid AND e.key IN ($1, $2)`

// asked returns the question events that each open run set, by the id of the run. An event stays set after the answer, so a run in the map does not always wait now.
func (p *placeStore) asked(ctx context.Context) (map[string][]string, error) {
	if p == nil {
		return map[string][]string{}, nil
	}

	db, err := p.handle(ctx)
	if err != nil {
		return nil, failed("open the store to read the runs that asked", err)
	}

	rows, err := db.QueryContext(ctx, fmt.Sprintf(askedQuery, workflowTable(p.database), eventTable(p.database)), questionKey, askKey)
	if err != nil {
		return nil, failed("read the runs that asked", err)
	}

	defer rows.Close()

	return scanAsked(rows)
}

// scanAsked reads the two columns of askedQuery: the id of a run, and the key of an event.
func scanAsked(rows *sql.Rows) (map[string][]string, error) {
	asked := map[string][]string{}

	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, failed("read a run that asked", err)
		}

		asked[id] = append(asked[id], key)
	}

	return asked, failed("read the runs that asked", rows.Err())
}

// asked returns the question events that each open run set. With max_waiting 0 no item gives its place back, and the call reads nothing.
func (e *Engine) asked(ctx context.Context) (map[string][]string, error) {
	if e.maxWaiting == 0 {
		return map[string][]string{}, nil
	}

	return e.places.asked(ctx)
}

// asksPerson reports whether the row is an item run that waits for a person now. set holds the question events that the run set.
// A run of another build holds no place, because this engine never starts it. A queued run that never started asks nothing.
func (e *Engine) asksPerson(row dbos.WorkflowStatus, set []string) (bool, error) {
	unstarted := row.Status == dbos.WorkflowStatusEnqueued && row.Attempts == 0
	if unstarted || row.ApplicationVersion != e.version || row.Name != itemName {
		return false, nil
	}

	question, _, err := e.asClient().waitFrom(row.ID, set...)

	return question != "", err
}

// limitOf is max_concurrent and one more for each item of open that gave its place back.
func (e *Engine) limitOf(open []dbos.WorkflowStatus, asked map[string][]string) (int, error) {
	gave, err := e.gavePlace(open, asked)

	return e.maxConcurrent + len(gave), err
}

// gavePlace names the runs of open that gave their place back: the items that wait for a person, in the order of open, up to max_waiting. asked holds the question events of the open runs.
func (e *Engine) gavePlace(open []dbos.WorkflowStatus, asked map[string][]string) ([]string, error) {
	var gave []string

	for _, row := range open {
		if len(gave) == e.maxWaiting {
			break
		}

		asks, err := e.asksPerson(row, asked[row.ID])
		if err != nil {
			return nil, err
		}

		if asks {
			gave = append(gave, row.ID)
		}
	}

	return gave, nil
}

// storedItemsLimit reads the open runs of the queue and returns its limit. When no open run ever asked, the limit is max_concurrent, and the call lists no run.
func (e *Engine) storedItemsLimit(queue string) (int, error) {
	asked, err := e.asked(e.ctx)
	if err != nil {
		return 0, err
	}

	if len(asked) == 0 {
		return e.maxConcurrent, nil
	}

	open, err := e.store().Exact(dbos.WithFilterQueueName(queue), dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	if err != nil {
		return 0, fmt.Errorf("list the open runs of the %s queue: %w", queue, err)
	}

	return e.limitOf(open, asked)
}

// moveItemsLimits sets the limit of each items queue again. A failed read or write leaves the old limit, and the next tick tries again.
func (e *Engine) moveItemsLimits() {
	if e.maxWaiting == 0 {
		return
	}

	for level := range e.itemQueues {
		if err := e.moveItemsLimit(itemsQueueOf(level)); err != nil {
			e.logger.Warn("cannot set the limit of an items queue", "queue", itemsQueueOf(level), "error", err)
		}
	}
}

// moveItemsLimit writes the limit of one items queue when it differs from the stored one. It writes through a handle of its own: a write changes the handle, and spawn reads the handles of the engine.
func (e *Engine) moveItemsLimit(name string) error {
	limit, err := e.storedItemsLimit(name)
	if err != nil {
		return err
	}

	queue, err := dbos.RetrieveQueue(e.ctx, name)
	if err != nil {
		return fmt.Errorf("read the %s queue: %w", name, err)
	}

	if stored := queue.GetWorkerConcurrency(); stored != nil && *stored == limit {
		return nil
	}

	if err := queue.SetWorkerConcurrency(e.ctx, &limit); err != nil {
		return fmt.Errorf("write the limit %d: %w", limit, err)
	}

	return nil
}

// withoutWaiting leaves out the item runs that wait for a person. An agent step that is still open stays in the list, so its login stays held. With max_waiting 0 it leaves out none.
func (e *Engine) withoutWaiting(ctx context.Context, rows []dbos.WorkflowStatus) ([]dbos.WorkflowStatus, error) {
	asked, err := e.asked(ctx)
	if err != nil {
		return nil, err
	}

	var working []dbos.WorkflowStatus

	for _, row := range rows {
		asks, err := e.asksPerson(row, asked[row.ID])
		if err != nil {
			return nil, err
		}

		if !asks {
			working = append(working, row)
		}
	}

	return working, nil
}

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/step"
)

const (
	// moveLockName names the lock that a mover holds from before the cancel to after the rewind of a move. A held lock means the mover lives.
	moveLockName = "move.lock"
	// moveIDName is the file where a mover writes the id of its move before it takes move.lock. Each mark of the move carries the id, so a held lock says nothing about the mark of another move.
	moveIDName = "move.id"
	// moveAttribute names the attribute of a run that a mover sets before it cancels the run.
	moveAttribute = "move"
)

// moveMark is the value of the move attribute: the id of the move, where the run goes, and the queue that it ran on.
type moveMark struct {
	Move  string `json:"move,omitempty"`
	To    string `json:"to"`
	Queue string `json:"queue,omitempty"`
}

// moveMarkOf decodes the move attribute of a row. A row with no mark, or a cleared one, returns false.
func moveMarkOf(row dbos.WorkflowStatus) (moveMark, bool) {
	var mark moveMark

	found, err := decodeAttribute(row, moveAttribute, &mark)

	return mark, found && err == nil && mark.To != ""
}

// decodeAttribute decodes the attribute of a row into value, a pointer to the type of the attribute. It returns false for a row with no such attribute or a cleared one, and an error for a value that does not decode into it.
func decodeAttribute(row dbos.WorkflowStatus, name string, value any) (bool, error) {
	raw, found := row.Attributes[name]
	if !found || raw == nil {
		return false, nil
	}

	text, marshalErr := json.Marshal(raw)
	if err := errors.Join(marshalErr, json.Unmarshal(text, value)); err != nil {
		return false, err
	}

	return true, nil
}

// storeView is the one reader of the workflow store. A run that a live mover has canceled and not yet rewound reads as open on the version it moves to, so no reader takes the cancel of a move for the end of the run.
// Every read of runs goes through it (see docs/design/durable-loop.md). dir is the state folder that holds move.lock.
type storeView struct {
	flow dbos.Client
	dir  string
	// registry holds the builtins and the slot classes of the step modules. A record of a call of a builtin ends a call in the step lines that the view makes,
	// and the line of the class of a command call gives the fields of its line.
	registry step.Registry
	// places reads the closed runs. A view with none reads no closed run as open.
	places *placeStore
}

// withPlaces returns the view that finds the closed runs through places.
func (v storeView) withPlaces(places *placeStore) storeView {
	v.places = places

	return v
}

// withRegistry returns the view that makes its step lines against the registry of the step modules.
func (v storeView) withRegistry(registry step.Registry) storeView {
	v.registry = registry

	return v
}

// viewOf returns the view of the store that client reads, for the state folder dir.
func viewOf(client dbos.Client, dir string) storeView {
	return storeView{flow: client, dir: dir}
}

// store returns the view of the store that the client reads.
func (c *Client) store() storeView {
	return viewOf(c.flow, c.dir).withRegistry(c.registry).withPlaces(c.places)
}

// store returns the view of the store that the engine reads. It wraps the context of the engine for reads only: the library runs a workflow only on its own context.
func (e *Engine) store() storeView {
	return viewOf(e.ctx, e.dir).withRegistry(e.registry).withPlaces(e.places)
}

// List lists the runs that match opts, with a moving run read as open.
func (v storeView) List(opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	rows, err := dbos.ListWorkflows(v.flow, opts...)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the read
	}

	return v.settled(rows)
}

// Exact lists the runs that match opts as the store holds them. A mover reads this way, because it needs the true rows of its own move, and the read of the closed runs does too, because it keeps the options of its caller.
func (v storeView) Exact(opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	return dbos.ListWorkflows(v.flow, opts...) //nolint:wrapcheck // the caller names the read
}

// Open lists the open runs that match opts: the pending and the enqueued ones, in queue when queue is not empty, and the runs that a live mover has canceled and not yet rewound.
// The status filter of the store cannot see the mark, so a second read asks for the canceled runs that match opts and keeps the moving ones. A run canceled by an older library holds no queue, so the mark holds it.
func (v storeView) Open(ctx context.Context, queue string, opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	first := append(slices.Clone(opts), dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued))
	if queue != "" {
		first = append(first, dbos.WithFilterQueueName(queue))
	}

	open, err := dbos.ListWorkflows(v.flow, first...)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the read
	}

	return v.addMoving(ctx, open, queue, opts)
}

// addMoving adds to open the runs that match opts and that a live mover has canceled and not yet rewound, in queue when queue is not empty. A run that open lists stays once.
func (v storeView) addMoving(ctx context.Context, open []dbos.WorkflowStatus, queue string, opts []dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	canceled, err := v.canceledFor(ctx, opts)
	if err != nil {
		return nil, err
	}

	for _, row := range canceled {
		if isOpen(row) && (queue == "" || row.QueueName == queue) && !slices.ContainsFunc(open, func(have dbos.WorkflowStatus) bool { return have.ID == row.ID }) {
			open = append(open, row)
		}
	}

	return open, nil
}

// canceledFor lists the canceled runs that match opts, as the view reads them, and the failed runs that beehest cancel ended. Such a run is stored as failed, and it reads as canceled
// or, while its mover lives, as open. The read finds the failed runs by their ids.
// A filter of opts on workflow ids does not narrow the failed runs.
func (v storeView) canceledFor(ctx context.Context, opts []dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	canceled, err := dbos.ListWorkflows(v.flow, append(slices.Clone(opts), dbos.WithFilterStatus(dbos.WorkflowStatusCancelled))...)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the read
	}

	ids, err := v.places.closedIDs(ctx)
	if err != nil {
		return nil, err
	}

	closed, err := listByIDs(v.Exact, ids, closedBatch, opts...)
	if err != nil {
		return nil, err
	}

	return v.settled(append(canceled, closed...))
}

// isOpen reports whether the row is pending or enqueued.
func isOpen(row dbos.WorkflowStatus) bool {
	return row.Status == dbos.WorkflowStatusPending || row.Status == dbos.WorkflowStatusEnqueued
}

// settled reads a failed run that beehest cancel ended as canceled, and each canceled row that carries a move mark as the mover leaves it. A row with no mark costs a map lookup.
func (v storeView) settled(rows []dbos.WorkflowStatus) ([]dbos.WorkflowStatus, error) {
	out := slices.Clone(rows)

	for i, row := range out {
		row = closedRead(row)
		out[i] = row

		mark, marked := moveMarkOf(row)
		if row.Status != dbos.WorkflowStatusCancelled || !marked {
			continue
		}

		read, err := v.moving(row, mark)
		if err != nil {
			return nil, err
		}

		out[i] = closedRead(read)
	}

	return out, nil
}

// underMove reports whether a live mover has canceled the run of raw, a row as the store holds it, and not yet rewound it.
// A run that is open again is not under a move, and neither is one that ended.
func (v storeView) underMove(raw dbos.WorkflowStatus) (bool, error) {
	if closedRead(raw).Status != dbos.WorkflowStatusCancelled {
		return false, nil
	}

	read, err := v.settled([]dbos.WorkflowStatus{raw})
	if err != nil {
		return false, err
	}

	_, marked := moveMarkOf(read[0])

	return marked && !(run{Status: read[0]}).terminal(), nil
}

// allUnderMove reports whether a live mover holds each of ids in rows. A call can name one run twice, so each id looks for its row.
func (v storeView) allUnderMove(rows []dbos.WorkflowStatus, ids []string) (bool, error) {
	for _, id := range ids {
		moving, err := v.underMove(rowWithID(rows, id))
		if err != nil || !moving {
			return false, err
		}
	}

	return true, nil
}

// moving reads a canceled row with a mark. A held move.lock with the id of the mark means the mover lives, and the row reads as the run that the rewind makes of it.
// A free lock means the mover ended or died: the view reads the row again under the lock, so a finished move shows its open row and a dead mover shows the cancel.
// A lock that another move holds means the same for the mover of this mark.
func (v storeView) moving(row dbos.WorkflowStatus, mark moveMark) (dbos.WorkflowStatus, error) {
	lock := lockFile(v.dir, moveLockName)

	// Readers share the lock, so only a mover makes it read as held.
	taken, err := lock.TryRLock()
	if err != nil {
		return row, fmt.Errorf("lock %s: %w", moveLockName, err)
	}

	if !taken {
		return v.asMoved(row, mark)
	}

	again, err := v.reread(row)

	return again, errors.Join(err, lock.Unlock())
}

// asMoved reads a canceled row with a mark while a mover holds move.lock. The row reads as the run that the rewind of that mover makes of it, when the mark is of its move.
func (v storeView) asMoved(row dbos.WorkflowStatus, mark moveMark) (dbos.WorkflowStatus, error) {
	id, err := moveID(v.dir)
	if err != nil {
		return row, err
	}

	if mark.Move != id {
		return v.pastMove(row, mark)
	}

	row.Status = dbos.WorkflowStatusPending
	row.ApplicationVersion = mark.To
	row.QueueName = mark.Queue

	return row, nil
}

// pastMove reads a row again whose mark is of a move that ended or died. The move that runs now can have marked the run since the first read, and then the new mark counts.
func (v storeView) pastMove(row dbos.WorkflowStatus, mark moveMark) (dbos.WorkflowStatus, error) {
	again, err := v.reread(row)
	if err != nil {
		return row, err
	}

	now, _ := moveMarkOf(again)
	if closedRead(again).Status != dbos.WorkflowStatusCancelled || now.Move == mark.Move {
		return again, nil
	}

	return v.moving(again, now)
}

// moveID reads the id of the last move of a state folder, or an empty text when no run moved.
func moveID(dir string) (string, error) {
	id, err := os.ReadFile(filepath.Clean(filepath.Join(dir, moveIDName)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read the id of the move: %w", err)
	}

	return string(id), nil
}

// reread reads one row again, with its input and output. It returns the row it was given when the store no longer lists it.
func (v storeView) reread(row dbos.WorkflowStatus) (dbos.WorkflowStatus, error) {
	again, err := dbos.ListWorkflows(v.flow, dbos.WithFilterWorkflowIDs(row.ID), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil || len(again) == 0 {
		return row, err //nolint:wrapcheck // the caller names the read
	}

	return again[0], nil
}

// settledStatus reads the status of the run of a handle, with a moving run read as open.
func settledStatus[R any](v storeView, handle dbos.WorkflowHandle[R]) (dbos.WorkflowStatus, error) {
	status, err := handle.GetStatus()
	if err != nil {
		return status, err //nolint:wrapcheck // the caller names the read
	}

	rows, err := v.settled([]dbos.WorkflowStatus{status})
	if err != nil {
		return status, err
	}

	return rows[0], nil
}

// retrieve returns the handle of a run. Read its status with settledStatus.
func retrieve[R any](v storeView, id string) (dbos.WorkflowHandle[R], error) {
	return dbos.RetrieveWorkflow[R](v.flow, id) //nolint:wrapcheck // the caller names the read
}

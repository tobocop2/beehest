package flow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/config"
)

// closedAttribute names the attribute of a failed run that beehest cancel ended.
const closedAttribute = "closed"

// errNoCompletion is returned when a failed run has no completion time, so no closed mark can name it.
var errNoCompletion = errors.New("the failed run has no completion time")

// closedMark is the value of the closed attribute: the run that beehest cancel ended after it failed, and the completion time of that failure in unix milliseconds.
// A run that is resumed and fails again completes at another time, so the old mark names a failure that is over.
type closedMark struct {
	Run       string `json:"run"`
	Completed int64  `json:"completed"`
}

// closedMarkFor returns the closed mark of a failed run, or an error when the run has no completion time.
func closedMarkFor(row dbos.WorkflowStatus) (closedMark, error) {
	if row.CompletedAt.IsZero() {
		return closedMark{}, fmt.Errorf("%w: %s", errNoCompletion, row.ID)
	}

	return closedMark{Run: row.ID, Completed: row.CompletedAt.UnixMilli()}, nil
}

// closedMarkOf decodes the closed attribute of a row. A row with no mark, or a cleared or unreadable one, returns false.
func closedMarkOf(row dbos.WorkflowStatus) (closedMark, bool) {
	var mark closedMark

	found, err := decodeAttribute(row, closedAttribute, &mark)

	return mark, found && err == nil
}

// hasClosedMark reports whether the row is a failed run that beehest cancel ended: its closed mark names its own id and its own completion time.
// A row that settled already reads as canceled and is still closed.
func hasClosedMark(row dbos.WorkflowStatus) bool {
	mark, found := closedMarkOf(row)

	return found && !row.CompletedAt.IsZero() && mark.Run == row.ID && mark.Completed == row.CompletedAt.UnixMilli()
}

// closedIDsQuery lists the ids of the failed runs that hold a closed mark. The table is named by the caller, because on Postgres it is in the schema of the workflow library.
// The store filters runs by attribute on Postgres only, so the one read of the attribute column is raw: it is the same text on SQLite and Postgres.
const closedIDsQuery = `SELECT workflow_uuid FROM %s WHERE status = 'ERROR' AND attributes ->> '` + closedAttribute + `' IS NOT NULL`

// placeStore is the handle on the store for the raw reads of beehest. It opens on the first read and stays open, so a read of the closed runs costs no open of a handle.
// The engine and the client each own one and close it when they stop. A nil placeStore holds no store and reads no closed run.
type placeStore struct {
	database config.Database
	dir      string
	mu       sync.Mutex
	db       *sql.DB
}

// newPlaceStore returns the handle on the store of dir. It opens nothing until the first read.
func newPlaceStore(database config.Database, dir string) *placeStore {
	return &placeStore{database: database, dir: dir}
}

// handle returns the open handle, and opens it when no read has yet.
func (p *placeStore) handle(ctx context.Context) (*sql.DB, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.db != nil {
		return p.db, nil
	}

	db, err := openPlaceStore(context.WithoutCancel(ctx), p.database, p.dir)
	if err != nil {
		return nil, failed("open the store to read the closed runs", err)
	}

	p.db = db

	return db, nil
}

// Close closes the handle. A later read opens it again.
func (p *placeStore) Close() error {
	if p == nil {
		return nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	db := p.db
	p.db = nil

	if db == nil {
		return nil
	}

	return db.Close()
}

// closedIDs returns the ids of the failed runs that hold a closed mark.
func (p *placeStore) closedIDs(ctx context.Context) ([]string, error) {
	if p == nil {
		return nil, nil
	}

	db, err := p.handle(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := db.QueryContext(ctx, fmt.Sprintf(closedIDsQuery, workflowTable(p.database)))
	if err != nil {
		return nil, failed("read the closed runs", err)
	}

	defer rows.Close()

	return scanIDs(rows)
}

// scanIDs reads the one column of ids of rows.
func scanIDs(rows *sql.Rows) ([]string, error) {
	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, failed("read a closed run", err)
		}

		ids = append(ids, id)
	}

	return ids, failed("read the closed runs", rows.Err())
}

// closedBatch is the most run ids that one read of the store binds. SQLite binds one variable for each id and refuses a statement above 32766 variables.
const closedBatch = 500

// listByIDs lists the failed runs with the ids that match opts, in reads of at most batch ids, so the count of closed runs never decides the size of one statement.
func listByIDs(list func(...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error), ids []string, batch int, opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	var rows []dbos.WorkflowStatus

	for part := range slices.Chunk(ids, batch) {
		got, err := list(append(slices.Clone(opts), dbos.WithFilterStatus(dbos.WorkflowStatusError), dbos.WithFilterWorkflowIDs(part...))...)
		if err != nil {
			return nil, err
		}

		rows = append(rows, got...)
	}

	return rows, nil
}

// closedRead returns a closed run as canceled, and every other row as it is. The store holds the run as failed.
func closedRead(row dbos.WorkflowStatus) dbos.WorkflowStatus {
	if row.Status == dbos.WorkflowStatusError && hasClosedMark(row) {
		row.Status = dbos.WorkflowStatusCancelled
	}

	return row
}

// withoutFailed drops the rows that read as failed. A list that asked for failed rows to find the closed ones keeps only those that read as canceled and the rows of its other statuses.
func withoutFailed(rows []dbos.WorkflowStatus) []dbos.WorkflowStatus {
	return slices.DeleteFunc(rows, func(row dbos.WorkflowStatus) bool { return row.Status == dbos.WorkflowStatusError })
}

package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/tobocop2/beehest/internal/store"
)

// RerunMark ends the name of an execution that runs a call again, such as a new try or the rerun after a provider limit. A call counts as one lane whatever its reruns.
const RerunMark = "/rerun"

// Call is one agent execution as the spend table records it. ID is the execution id that the agent step made.
type Call struct {
	ID          string
	Tree        string
	Run         string
	Step        int
	Item        string
	PullRequest int
	Name        string
	// Login is the name of the login that runs the call.
	Login string
	At    time.Time
}

// Sum is the cost of a set of spend rows. Unknown is true when a row of the set has no cost.
type Sum struct {
	Dollars float64
	Unknown bool
}

// StartCall inserts the row of an agent execution that starts now. Its cost is unknown until EndCall sets it.
func (l *Ledger) StartCall(ctx context.Context, call Call) error {
	if err := l.insertCall(ctx, call); err != nil {
		return fmt.Errorf("record the agent call %s in the ledger: %w", call.ID, err)
	}

	l.mu.Lock()
	l.running[call.ID] = struct{}{}
	l.mu.Unlock()

	return nil
}

// insertCall writes the spend row of the call and the row of its login in one transaction.
func (l *Ledger) insertCall(ctx context.Context, call Call) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // a transaction that committed answers ErrTxDone, and one that failed has nothing to keep

	_, err = tx.ExecContext(ctx,
		`INSERT INTO spend (call, tree, run_id, step, session, item, pull_request, call_name, cost, at) VALUES ($1, $2, $3, $4, '', $5, $6, $7, NULL, $8)`,
		call.ID, call.Tree, call.Run, call.Step, call.Item, call.PullRequest, call.Name, call.At.UnixMilli())
	if err != nil {
		return err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO spend_login (call, login) VALUES ($1, $2)`, call.ID, call.Login); err != nil {
		return err
	}

	return tx.Commit()
}

// Use is one recorded call of a login: the time it started and the cost it reported. A call with no cost has Cost 0.
type Use struct {
	At   time.Time
	Cost float64
}

// usesFirstFree is the number of the first parameter that the query of UsesOf leaves for the running ids: $1 is the login and $2 the time.
const usesFirstFree = 3

// UsesOf lists the executions of the login that started at since or later and that this process does not run now. An execution with no cost reads 0.
func (l *Ledger) UsesOf(ctx context.Context, login string, since time.Time) ([]Use, error) {
	running, args := notIn(usesFirstFree, l.runningIDs())
	query := `SELECT at, cost FROM spend WHERE call IN (SELECT call FROM spend_login WHERE login = $1) AND at >= $2` + running //nolint:gosec // G202: running holds only numbered placeholders that notIn builds

	rows, err := l.db.QueryContext(ctx, query, append([]any{login, since.UnixMilli()}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("list the calls of the login %s in the ledger: %w", login, err)
	}

	defer func() { _ = rows.Close() }()

	return scanUses(rows, login)
}

// scanUses reads the rows of the query of UsesOf. A row that cannot be read ends the loop, and its error joins the error that the rows hold.
func scanUses(rows *sql.Rows, login string) ([]Use, error) {
	var (
		uses []Use
		err  error
	)

	for err == nil && rows.Next() {
		var use Use

		if use, err = scanUse(rows); err == nil {
			uses = append(uses, use)
		}
	}

	if err = errors.Join(err, rows.Err()); err != nil {
		return nil, fmt.Errorf("read the calls of the login %s in the ledger: %w", login, err)
	}

	return uses, nil
}

// scanUse reads the current row of the query of UsesOf.
func scanUse(rows *sql.Rows) (Use, error) {
	var (
		at   int64
		cost sql.NullFloat64
	)

	err := rows.Scan(&at, &cost)

	return Use{At: time.UnixMilli(at), Cost: cost.Float64}, err
}

// EndCall sets the session and the cost of the execution id. A cost that is not valid leaves the cost unknown.
// The execution is no longer running, whether or not the write works: a row that keeps no cost is unknown.
func (l *Ledger) EndCall(ctx context.Context, id, session string, cost sql.NullFloat64) error {
	l.mu.Lock()
	delete(l.running, id)
	l.mu.Unlock()

	_, err := l.db.ExecContext(ctx, `UPDATE spend SET session = $1, cost = $2 WHERE call = $3`, session, cost, id)
	if err != nil {
		return fmt.Errorf("set the cost of the agent call %s in the ledger: %w", id, err)
	}

	return nil
}

// TreeSpend sums the cost of every execution of one item tree. The tree is the id of its root run.
// An execution that runs in this process adds 0 until it ends. A row of another process with no cost is unknown.
func (l *Ledger) TreeSpend(ctx context.Context, tree string) (Sum, error) {
	return l.sum(ctx, `tree =`, tree)
}

// SpendSince sums the cost of every execution that started at since or later. An execution that runs in this process adds 0 until it ends.
func (l *Ledger) SpendSince(ctx context.Context, since time.Time) (Sum, error) {
	return l.sum(ctx, `at >=`, since.UnixMilli())
}

// sum sums the cost of the spend rows whose column compares with arg as test says, for example `tree =`. A row with no cost is unknown unless this process runs its execution.
func (l *Ledger) sum(ctx context.Context, test string, arg any) (Sum, error) {
	var (
		sum     Sum
		unknown int
	)

	running, args := notIn(1, l.runningIDs())
	query := `SELECT COALESCE(SUM(cost), 0), COALESCE(SUM(CASE WHEN cost IS NULL` + running + ` THEN 1 ELSE 0 END), 0) FROM spend WHERE ` + test + ` $` + strconv.Itoa(len(args)+1)

	if err := l.db.QueryRowContext(ctx, query, append(args, arg)...).Scan(&sum.Dollars, &unknown); err != nil {
		return Sum{}, fmt.Errorf("sum the spend in the ledger: %w", err)
	}

	sum.Unknown = unknown > 0

	return sum, nil
}

// runningIDs returns the ids of the executions that this process runs.
func (l *Ledger) runningIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	running := make([]string, 0, len(l.running))
	for id := range l.running {
		running = append(running, id)
	}

	return running
}

// notIn returns the condition that leaves out the executions whose id is in ids, and the ids as its parameters, numbered from $first. No id gives no condition.
func notIn(first int, ids []string) (string, []any) {
	if len(ids) == 0 {
		return "", nil
	}

	list, args := store.InList(first, ids)

	return ` AND call NOT IN ` + list, args
}

// CountCalls counts the lanes of an item: the executions whose call name starts with prefix and does not hold the rerun mark. It leaves out the executions whose id is in skip.
func (l *Ledger) CountCalls(ctx context.Context, item, prefix string, skip []string) (int, error) {
	var count int

	// $1 to $3 are the item, the prefix and the rerun mark, so the skipped ids are numbered from the next place.
	lead := []any{item, prefix, RerunMark}
	skipped, args := notIn(len(lead)+1, skip)
	query := `SELECT count(*) FROM spend WHERE item = $1 AND substr(call_name, 1, length(CAST($2 AS TEXT))) = $2 AND replace(call_name, $3, '') = call_name` + skipped

	err := l.db.QueryRowContext(ctx, query, append(lead, args...)...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count the agent calls of item %s in the ledger: %w", item, err)
	}

	return count, nil
}

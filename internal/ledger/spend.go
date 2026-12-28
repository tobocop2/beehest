package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	// Bound is the most dollars that the execution can spend. It is not valid for an execution with no such limit.
	Bound sql.NullFloat64
}

// Sum is the cost of a set of spend rows: the dollars of the rows that have a cost, and the rows that have none.
// Estimated is true when some of the dollars are the bound of an execution that was lost.
type Sum struct {
	Dollars   float64
	Estimated bool
	Unpriced  []Unpriced
}

// Unpriced is an execution with no cost that this process does not run: its run, the name of its call and the time it started.
// Lost is true for an execution that named no session at its end: a stop, a crash or a panic ended it before it reported a cost.
type Unpriced struct {
	Run, Name string
	At        time.Time
	Lost      bool
}

// Execution is one agent execution as the ledger holds it: its id, its run, the name of its call, the time it started, the session that it named at its end and its cost.
// A cost that is not valid is unknown.
type Execution struct {
	ID, Run, Name string
	At            time.Time
	Session       string
	Cost          sql.NullFloat64
}

// SumOf sums the cost of the executions.
func SumOf(executions []Execution) Sum {
	var sum Sum

	for _, execution := range executions {
		sum.count(execution)
	}

	return sum
}

// ending is what an execution ended with.
type ending struct {
	session string
	cost    sql.NullFloat64
}

// StartCall inserts the row of an agent execution that starts now. Its cost is the bound of the execution until EndCall sets it, so a crash leaves the bound on record.
// The write, with its wait for a connection, takes at most the limit of the ledger.
func (l *Ledger) StartCall(ctx context.Context, call Call) error {
	fresh, written := l.markStarted(call.ID), false

	// A start that fails or panics leaves no mark, so a row that the server holds all the same counts at its bound.
	defer func() {
		if fresh && !written {
			l.Release(call.ID)
		}
	}()

	err := l.insertCall(ctx, call)
	if err != nil {
		return fmt.Errorf("record the agent call %s in the ledger: %w", call.ID, err)
	}

	written = true

	return nil
}

// insertCall writes the spend row of the call and the row of its login in one transaction. The limit of the ledger covers both.
func (l *Ledger) insertCall(ctx context.Context, call Call) error {
	ctx, cancel := context.WithTimeout(ctx, l.writeLimit)
	defer cancel()

	tx, err := l.writes.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // a transaction that committed answers ErrTxDone, and one that failed has nothing to keep

	if err = insertRows(ctx, tx, call); err != nil {
		return err
	}

	return tx.Commit()
}

// insertRows writes the two rows of the call.
func insertRows(ctx context.Context, tx *sql.Tx, call Call) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO spend (call, tree, run_id, step, session, item, pull_request, call_name, cost, at) VALUES ($1, $2, $3, $4, '', $5, $6, $7, $8, $9)`,
		call.ID, call.Tree, call.Run, call.Step, call.Item, call.PullRequest, call.Name, call.Bound, call.At.UnixMilli())
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO spend_login (call, login) VALUES ($1, $2)`, call.ID, call.Login)

	return err
}

// Use is one recorded call of a login: the time it started and its cost. A call with no cost has Cost 0.
type Use struct {
	At   time.Time
	Cost float64
}

// UsesOf lists the executions of the login that started at since or later and that this process does not run now.
func (l *Ledger) UsesOf(ctx context.Context, login string, since time.Time) ([]Use, error) {
	executions, _, err := l.executions(ctx, spendRows+`call IN (SELECT call FROM spend_login WHERE login = $1) AND at >= $2`, login, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("list the calls of the login %s in the ledger: %w", login, err)
	}

	uses := make([]Use, 0, len(executions))
	for _, execution := range executions {
		uses = append(uses, Use{At: execution.At, Cost: execution.Cost.Float64})
	}

	return uses, nil
}

// EndCall sets the session and the cost of the execution id. A cost that is not valid makes the cost unknown. An empty session marks an execution that was lost.
// A sum counts the session and the cost while the write runs. The write, with its wait for a connection, takes at most the limit of the ledger.
// The execution is no longer running, whether or not the write works: a row that the write did not reach keeps its bound.
func (l *Ledger) EndCall(ctx context.Context, id, session string, cost sql.NullFloat64) error {
	l.markEnding(id, ending{session: session, cost: cost})
	defer l.Release(id)

	err := l.write(ctx, `UPDATE spend SET session = $1, cost = $2 WHERE call = $3`, session, cost, id)
	if err != nil {
		return fmt.Errorf("set the cost of the agent call %s in the ledger: %w", id, err)
	}

	return nil
}

// write runs one write of cost. The limit of the ledger covers the wait for a connection and the statement.
func (l *Ledger) write(ctx context.Context, query string, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, l.writeLimit)
	defer cancel()

	_, err := l.writes.ExecContext(ctx, query, args...)

	return err
}

// Release ends the running mark of the execution id and leaves its row as it is, so the sums count what the row holds. It does nothing for an execution with no mark.
func (l *Ledger) Release(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.running, id)
}

// markStarted marks the execution id as running. It is false for an id that has a mark already, which stays.
func (l *Ledger) markStarted(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, marked := l.running[id]; marked {
		return false
	}

	l.running[id] = nil

	return true
}

// markEnding records what the execution id ended with, for the sums that read while the row is written.
func (l *Ledger) markEnding(id string, end ending) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.running[id] = &end
}

// TreeSpend sums the cost of every execution of one item tree. The tree is the id of its root run.
// An execution that runs in this process adds 0 until it ends. A row of another process with no cost is unknown.
func (l *Ledger) TreeSpend(ctx context.Context, tree string) (Sum, error) {
	return l.sum(ctx, spendRows+`tree = $1`, tree)
}

// SpendSince sums the cost of every execution that started at since or later. An execution that runs in this process adds 0 until it ends.
func (l *Ledger) SpendSince(ctx context.Context, since time.Time) (Sum, error) {
	return l.sum(ctx, spendRows+`at >= $1`, since.UnixMilli())
}

// UnpricedOfRun lists the executions of one run that have no cost. An execution that runs in this process is not one of them.
func (l *Ledger) UnpricedOfRun(ctx context.Context, run string) ([]Unpriced, error) {
	sum, err := l.sum(ctx, spendRows+`run_id = $1`, run)

	return sum.Unpriced, err
}

// RunExecutions lists the executions of one run in the order that they started. An execution that runs in this process is not one of them,
// and running is true when the run has one, so its cost is in no row of the list.
func (l *Ledger) RunExecutions(ctx context.Context, run string) (ended []Execution, running bool, err error) {
	return l.executions(ctx, spendRows+`run_id = $1 ORDER BY at, call`, run)
}

// spendRows selects the columns that a sum reads. A sum adds the condition that picks its rows.
const spendRows = `SELECT call, run_id, call_name, at, session, cost FROM spend WHERE `

// spendFailure is the error of a read of the spend rows.
const spendFailure = "sum the spend in the ledger: %w"

// sum sums the cost of the spend rows that query selects with args.
func (l *Ledger) sum(ctx context.Context, query string, args ...any) (Sum, error) {
	executions, _, err := l.executions(ctx, query, args...)

	return SumOf(executions), err
}

// executions reads the spend rows that query selects with args. The query is spendRows and a condition. The row of an execution that this process runs is left out,
// and the row of one that ends now holds what it ended with. running is true when a row was left out.
func (l *Ledger) executions(ctx context.Context, query string, args ...any) (kept []Execution, running bool, err error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf(spendFailure, err)
	}

	for rows.Next() {
		execution, err := scanExecution(rows)
		if err != nil {
			return nil, false, errors.Join(fmt.Errorf(spendFailure, err), rows.Close())
		}

		kept = append(kept, execution)
	}

	kept, running = asMarked(kept, l.running)

	return kept, running, errors.Join(rows.Err(), rows.Close())
}

// asMarked leaves out the executions that still run, and gives each one that ends now the session and the cost that it ended with. left is true when it left one out.
func asMarked(executions []Execution, running map[string]*ending) (kept []Execution, left bool) {
	kept = executions[:0]

	for _, execution := range executions {
		end, marked := running[execution.ID]
		if marked && end == nil {
			continue
		}

		if marked {
			execution.Session, execution.Cost = end.session, end.cost
		}

		kept = append(kept, execution)
	}

	return kept, len(kept) < len(executions)
}

// scanExecution reads the row that rows stands on.
func scanExecution(rows *sql.Rows) (Execution, error) {
	var (
		execution Execution
		at        int64
	)

	err := rows.Scan(&execution.ID, &execution.Run, &execution.Name, &at, &execution.Session, &execution.Cost)
	execution.At = time.UnixMilli(at)

	return execution, err //nolint:wrapcheck // the caller names the read
}

// count adds the cost of an execution, or the execution itself when it has no cost.
func (s *Sum) count(execution Execution) {
	lost := execution.Session == ""

	if !execution.Cost.Valid {
		s.Unpriced = append(s.Unpriced, Unpriced{Run: execution.Run, Name: execution.Name, At: execution.At, Lost: lost})

		return
	}

	s.Dollars += execution.Cost.Float64
	s.Estimated = s.Estimated || (lost && execution.Cost.Float64 > 0)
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

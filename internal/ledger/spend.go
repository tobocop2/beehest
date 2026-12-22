package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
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
	At          time.Time
}

// Sum is the cost of a set of spend rows: the dollars of the rows that have a cost, and the rows that have none.
type Sum struct {
	Dollars  float64
	Unpriced []Unpriced
}

// Unpriced is an execution with no cost that this process does not run: its run, the name of its call and the time it started.
type Unpriced struct {
	Run, Name string
	At        time.Time
}

// StartCall inserts the row of an agent execution that starts now. Its cost is unknown until EndCall sets it.
func (l *Ledger) StartCall(ctx context.Context, call Call) error {
	_, err := l.db.ExecContext(ctx,
		`INSERT INTO spend (call, tree, run_id, step, session, item, pull_request, call_name, cost, at) VALUES ($1, $2, $3, $4, '', $5, $6, $7, NULL, $8)`,
		call.ID, call.Tree, call.Run, call.Step, call.Item, call.PullRequest, call.Name, call.At.UnixMilli())
	if err != nil {
		return fmt.Errorf("record the agent call %s in the ledger: %w", call.ID, err)
	}

	l.mu.Lock()
	l.running[call.ID] = struct{}{}
	l.mu.Unlock()

	return nil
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
	return l.sum(ctx, spendRows+`tree = $1`, tree)
}

// SpendSince sums the cost of every execution that started at since or later. An execution that runs in this process adds 0 until it ends.
func (l *Ledger) SpendSince(ctx context.Context, since time.Time) (Sum, error) {
	return l.sum(ctx, spendRows+`at >= $1`, since.UnixMilli())
}

// SessionSpend sums the known cost of the executions of one agent session. An execution with no cost adds 0.
func (l *Ledger) SessionSpend(ctx context.Context, session string) (float64, error) {
	sum, err := l.sum(ctx, spendRows+`session = $1`, session)

	return sum.Dollars, err
}

// UnpricedOfRun lists the executions of one run that have no cost. An execution that runs in this process is not one of them.
func (l *Ledger) UnpricedOfRun(ctx context.Context, run string) ([]Unpriced, error) {
	sum, err := l.sum(ctx, spendRows+`run_id = $1`, run)

	return sum.Unpriced, err
}

// spendRows selects the columns that a sum reads. A sum adds the comparison that picks its rows.
const spendRows = `SELECT call, run_id, call_name, at, cost FROM spend WHERE `

// sum sums the cost of the spend rows that query selects with arg. The query is spendRows and one comparison. A row with no cost is unpriced unless this process runs its execution.
func (l *Ledger) sum(ctx context.Context, query string, arg any) (Sum, error) {
	const failure = "sum the spend in the ledger: %w"

	running := l.runningCalls()

	rows, err := l.db.QueryContext(ctx, query, arg)
	if err != nil {
		return Sum{}, fmt.Errorf(failure, err)
	}

	var sum Sum

	for rows.Next() {
		if err := sum.add(rows, running); err != nil {
			return Sum{}, errors.Join(fmt.Errorf(failure, err), rows.Close())
		}
	}

	return sum, errors.Join(rows.Err(), rows.Close())
}

// add counts the row that rows stands on: its cost, or the row itself when it has no cost and its execution is not in running.
func (s *Sum) add(rows *sql.Rows, running map[string]struct{}) error {
	var (
		call string
		row  Unpriced
		at   int64
		cost sql.NullFloat64
	)

	if err := rows.Scan(&call, &row.Run, &row.Name, &at, &cost); err != nil {
		return err //nolint:wrapcheck // the caller names the read
	}

	if _, runs := running[call]; !cost.Valid && !runs {
		row.At = time.UnixMilli(at)
		s.Unpriced = append(s.Unpriced, row)
	}

	s.Dollars += cost.Float64

	return nil
}

// runningCalls returns the ids of the executions that this process runs.
func (l *Ledger) runningCalls() map[string]struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()

	return maps.Clone(l.running)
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

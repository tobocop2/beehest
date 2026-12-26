package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/store"
)

// RoundStatus is the status of a round in the rounds table.
type RoundStatus string

// The statuses of a round. A base has at most one open round. A closed round keeps its rows.
const (
	RoundOpen   RoundStatus = "open"
	RoundClosed RoundStatus = "closed"
)

// ItemState is the state of an item of a round in the round_items table, in the words of the state of its run.
type ItemState string

// The states of an item of a round that the ledger writes itself. A round close marks each item that is still running with ItemCancelled.
const (
	ItemRunning   ItemState = "running"
	ItemCancelled ItemState = ItemState(agent.OutcomeCancelled)
)

// ErrNoRound is returned when the base has no open round.
var ErrNoRound = errors.New("no open round on the base")

// RoundItem is one item of a round as the round_items table records it.
type RoundItem struct {
	Base    string
	Round   int
	Item    string
	Attempt int
	Run     string
	State   ItemState
}

// OpenRound returns the number of the open round of the base, or ErrNoRound.
func (l *Ledger) OpenRound(ctx context.Context, base string) (int, error) {
	var number int

	err := l.db.QueryRowContext(ctx, `SELECT round FROM rounds WHERE base = $1 AND status = $2`, base, RoundOpen).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w %s", ErrNoRound, base)
	}

	if err != nil {
		return 0, fmt.Errorf("read the open round of base %s in the ledger: %w", base, err)
	}

	return number, nil
}

// BeginRound returns the number of the open round of the base. When the base has none, it opens the round after the last one, with the build version and the version of each step module.
func (l *Ledger) BeginRound(ctx context.Context, base, build, steps string) (int, error) {
	err := l.insertRound(ctx, base, build, steps)
	// Postgres has no write lock for the file: a second opener can take the round number between the read and the insert and breaks the key. Its round is open now, so the second insert adds none.
	if store.IsUniqueViolation(err) {
		err = l.insertRound(ctx, base, build, steps)
	}

	if err != nil {
		return 0, fmt.Errorf("open a round of base %s in the ledger: %w", base, err)
	}

	return l.OpenRound(ctx, base)
}

// insertRound adds the round after the last one when the base has no open round.
func (l *Ledger) insertRound(ctx context.Context, base, build, steps string) error {
	_, err := l.db.ExecContext(ctx,
		`INSERT INTO rounds (base, round, status, last_pass, integration_pr, build_version, step_versions)
		 SELECT CAST($1 AS TEXT), COALESCE(MAX(round), 0) + 1, CAST($2 AS TEXT), 0, 0, CAST($3 AS TEXT), CAST($4 AS TEXT) FROM rounds WHERE base = $1
		 HAVING COALESCE(SUM(CASE WHEN status = $2 THEN 1 ELSE 0 END), 0) = 0`,
		base, RoundOpen, build, steps)

	return err
}

// IntegrationPR returns the number of the integration pull request of a round: 0 when the round has none yet.
func (l *Ledger) IntegrationPR(ctx context.Context, base string, round int) (int, error) {
	var pr int

	err := l.db.QueryRowContext(ctx, `SELECT integration_pr FROM rounds WHERE base = $1 AND round = $2`, base, round).Scan(&pr)
	if err != nil {
		return 0, fmt.Errorf("read the integration pull request of round %d of base %s in the ledger: %w", round, base, err)
	}

	return pr, nil
}

// SetIntegrationPR records the number of the integration pull request of a round.
func (l *Ledger) SetIntegrationPR(ctx context.Context, base string, round, pr int) error {
	if _, err := l.db.ExecContext(ctx, `UPDATE rounds SET integration_pr = $1 WHERE base = $2 AND round = $3`, pr, base, round); err != nil {
		return fmt.Errorf("record the integration pull request of round %d of base %s in the ledger: %w", round, base, err)
	}

	return nil
}

// SetRoundItem writes the row of an item of a round. A second write of the same item replaces the row.
func (l *Ledger) SetRoundItem(ctx context.Context, item RoundItem) error {
	_, err := l.db.ExecContext(ctx,
		`INSERT INTO round_items (base, round, item, attempt, run_id, branch, pull_request, head, state) VALUES ($1, $2, $3, $4, $5, '', 0, '', $6)
		 ON CONFLICT (base, round, item) DO UPDATE SET attempt = excluded.attempt, run_id = excluded.run_id, state = excluded.state`,
		item.Base, item.Round, item.Item, item.Attempt, item.Run, item.State)
	if err != nil {
		return fmt.Errorf("record item %s of round %d of base %s in the ledger: %w", item.Item, item.Round, item.Base, err)
	}

	return nil
}

// RunningItems returns the items of the round of the base that are still in the state ItemRunning.
func (l *Ledger) RunningItems(ctx context.Context, base string, round int) ([]RoundItem, error) {
	items, err := l.RoundItems(ctx, base, round)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(items, func(item RoundItem) bool { return item.State != ItemRunning }), nil
}

// RoundItems returns every item of the round of the base, sorted by item.
func (l *Ledger) RoundItems(ctx context.Context, base string, round int) ([]RoundItem, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT item, attempt, run_id, state FROM round_items WHERE base = $1 AND round = $2 ORDER BY item`, base, round)
	if err != nil {
		return nil, fmt.Errorf("read the items of round %d of base %s in the ledger: %w", round, base, err)
	}

	var items []RoundItem

	for rows.Next() {
		item := RoundItem{Base: base, Round: round}
		if err := rows.Scan(&item.Item, &item.Attempt, &item.Run, &item.State); err != nil {
			return nil, errors.Join(fmt.Errorf("read the items of round %d of base %s in the ledger: %w", round, base, err), rows.Close())
		}

		items = append(items, item)
	}

	return items, errors.Join(rows.Err(), rows.Close())
}

// CloseRound marks each item of the open round of the base that is still running with ItemCancelled, then closes the round, and returns its number. The rows stay.
// The items go first, so a close that stops between the two writes leaves the round open, and a second close ends it.
func (l *Ledger) CloseRound(ctx context.Context, base string) (int, error) {
	number, err := l.OpenRound(ctx, base)
	if err != nil {
		return 0, err
	}

	_, err = l.db.ExecContext(ctx, `UPDATE round_items SET state = $1 WHERE base = $2 AND round = $3 AND state = $4`, ItemCancelled, base, number, ItemRunning)
	if err != nil {
		return 0, fmt.Errorf("cancel the running items of round %d of base %s in the ledger: %w", number, base, err)
	}

	_, err = l.db.ExecContext(ctx, `UPDATE rounds SET status = $1 WHERE base = $2 AND round = $3`, RoundClosed, base, number)
	if err != nil {
		return 0, fmt.Errorf("close round %d of base %s in the ledger: %w", number, base, err)
	}

	return number, nil
}

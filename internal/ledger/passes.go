package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// PassState is the state of a pass of a round in the passes table. The engine writes the word of the run state of the pass.
type PassState string

// ErrNoPass is returned when the round has no row for the pass.
var ErrNoPass = errors.New("no such pass of the round")

// Carried is the loop state of a round that a pass gives to the next pass.
type Carried struct {
	Held   string   `json:"held"`
	Seen   int      `json:"seen"`
	Acked  int      `json:"acked"`
	Posted []string `json:"posted"`
	// Host is the build host of the chain of passes. The engine writes it when a pass hands over to the next pass; a script cannot set it. It is nil until a pass asks for the host.
	Host *Host `json:"host,omitempty"`
}

// Host is the build host that a chain of passes uses. Started is true when the chain launched the host, so the chain stops it. Cluster names the host.
type Host struct {
	Started bool   `json:"started"`
	Cluster string `json:"cluster"`
}

// Pass is one pass of a round as the passes table records it.
type Pass struct {
	Base    string
	Round   int
	Number  int
	Run     string
	State   PassState
	Carried Carried
}

// SetPass writes the row of a pass, then raises the last pass of its round to its number. A second write of the same pass replaces the row.
func (l *Ledger) SetPass(ctx context.Context, pass Pass) error {
	carried, err := json.Marshal(pass.Carried)
	if err == nil {
		_, err = l.db.ExecContext(ctx,
			`INSERT INTO passes (base, round, pass, run_id, state, carried) VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT (base, round, pass) DO UPDATE SET run_id = excluded.run_id, state = excluded.state, carried = excluded.carried`,
			pass.Base, pass.Round, pass.Number, pass.Run, pass.State, string(carried))
	}

	if err != nil {
		return fmt.Errorf("record pass %d of round %d of base %s in the ledger: %w", pass.Number, pass.Round, pass.Base, err)
	}

	_, err = l.db.ExecContext(ctx, `UPDATE rounds SET last_pass = MAX(last_pass, ?) WHERE base = ? AND round = ?`, pass.Number, pass.Base, pass.Round)
	if err != nil {
		return fmt.Errorf("record the last pass of round %d of base %s in the ledger: %w", pass.Round, pass.Base, err)
	}

	return nil
}

// SetPassState sets the state of a pass of a round and keeps the rest of its row.
func (l *Ledger) SetPassState(ctx context.Context, base string, round, number int, state PassState) error {
	_, err := l.db.ExecContext(ctx, `UPDATE passes SET state = ? WHERE base = ? AND round = ? AND pass = ?`, state, base, round, number)
	if err != nil {
		return fmt.Errorf("set the state of pass %d of round %d of base %s in the ledger: %w", number, round, base, err)
	}

	return nil
}

// PassOf returns the row of a pass of a round, or an error that wraps ErrNoPass.
func (l *Ledger) PassOf(ctx context.Context, base string, round, number int) (Pass, error) {
	pass := Pass{Base: base, Round: round, Number: number}

	var carried string

	err := l.db.QueryRowContext(ctx, `SELECT run_id, state, carried FROM passes WHERE base = ? AND round = ? AND pass = ?`, base, round, number).Scan(&pass.Run, &pass.State, &carried)
	if errors.Is(err, sql.ErrNoRows) {
		return Pass{}, fmt.Errorf("%w: pass %d of round %d of base %s", ErrNoPass, number, round, base)
	}

	if err == nil {
		err = json.Unmarshal([]byte(carried), &pass.Carried)
	}

	if err != nil {
		return Pass{}, fmt.Errorf("read pass %d of round %d of base %s in the ledger: %w", number, round, base, err)
	}

	return pass, nil
}

// LastPass returns the number of the last pass of a round: 0 when the round has no pass.
func (l *Ledger) LastPass(ctx context.Context, base string, round int) (int, error) {
	var last int

	err := l.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(pass), 0) FROM passes WHERE base = ? AND round = ?`, base, round).Scan(&last)
	if err != nil {
		return 0, fmt.Errorf("read the last pass of round %d of base %s in the ledger: %w", round, base, err)
	}

	return last, nil
}

// EndPasses gives every pass of the open round of the base that is in the state from the state to. A base with no open round gives an error that wraps ErrNoRound.
func (l *Ledger) EndPasses(ctx context.Context, base string, from, to PassState) error {
	number, err := l.OpenRound(ctx, base)
	if err != nil {
		return err
	}

	_, err = l.db.ExecContext(ctx, `UPDATE passes SET state = ? WHERE base = ? AND round = ? AND state = ?`, to, base, number, from)
	if err != nil {
		return fmt.Errorf("end the %s passes of round %d of base %s in the ledger: %w", from, number, base, err)
	}

	return nil
}

// OpenItems returns the items of a round whose state is running, by item. The query gives each row as a JSON object whose keys are the field names of RoundItem.
func (l *Ledger) OpenItems(ctx context.Context, base string, round int) ([]RoundItem, error) {
	var listed string

	err := l.db.QueryRowContext(ctx,
		`SELECT COALESCE(json_group_array(json_object('Base', base, 'Round', round, 'Item', item, 'Attempt', attempt, 'Run', run_id, 'State', state)), '[]')
		 FROM (SELECT base, round, item, attempt, run_id, state FROM round_items WHERE base = ? AND round = ? AND state = ? ORDER BY item)`,
		base, round, ItemRunning).Scan(&listed)

	var items []RoundItem
	if err == nil {
		err = json.Unmarshal([]byte(listed), &items)
	}

	if err != nil {
		return nil, fmt.Errorf("read the running items of round %d of base %s in the ledger: %w", round, base, err)
	}

	return items, nil
}

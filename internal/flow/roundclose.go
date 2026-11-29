package flow

import (
	"context"
	"errors"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

// OpenRound returns the number of the open round of the base in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound.
func (c *Client) OpenRound(ctx context.Context, base string) (int, error) {
	held, err := ledger.Open(ctx, c.dir)
	if err != nil {
		return 0, fmt.Errorf("read the round of base %s: %w", base, err)
	}

	number, err := held.OpenRound(ctx, base)

	return number, errors.Join(err, held.Close())
}

// CloseRound stops the open run of the round item of the base with its children, gives each item of the round the end state of its run, and closes the round, and returns its number.
// An item whose run is still open or gone gets ledger.ItemCancelled.
// The rows stay in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) CloseRound(ctx context.Context, base string) (int, error) {
	held, err := ledger.Open(ctx, c.dir)
	if err != nil {
		return 0, fmt.Errorf("close the round of base %s: %w", base, err)
	}

	number, err := c.closeRound(ctx, held, base)

	return number, errors.Join(err, held.Close())
}

// closeRound checks that the base has an open round, stops the round run, writes the end state of each item whose run ended, then closes the round in the ledger.
func (c *Client) closeRound(ctx context.Context, held *ledger.Ledger, base string) (int, error) {
	number, err := held.OpenRound(ctx, base)
	if err != nil {
		return 0, err
	}

	if err := c.stopRound(ctx, base); err != nil {
		return 0, err
	}

	if err := c.settleItems(ctx, held, base, number); err != nil {
		return 0, err
	}

	return held.CloseRound(ctx, base)
}

// settleItems gives each running item of the round whose run has ended the state of that run, in the words of RunState. An item whose run is open or gone stays running.
func (c *Client) settleItems(ctx context.Context, held *ledger.Ledger, base string, number int) error {
	items, err := held.RunningItems(ctx, base, number)
	if err != nil || len(items) == 0 {
		return err
	}

	ended, err := c.endedRuns(items)
	if err != nil {
		return fmt.Errorf("read the runs of round %d of base %s: %w", number, base, err)
	}

	for _, item := range items {
		if state, ok := ended[item.Run]; ok {
			item.State = ledger.ItemState(state)
			if err := held.SetRoundItem(ctx, item); err != nil {
				return err
			}
		}
	}

	return nil
}

// endedRuns returns the state of each run of the items that has ended, by run id.
func (c *Client) endedRuns(items []ledger.RoundItem) (map[string]RunState, error) {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.Run
	}

	rows, err := c.store().List(dbos.WithFilterWorkflowIDs(ids...))
	if err != nil {
		return nil, err
	}

	ended := map[string]RunState{}

	for _, row := range rows {
		if (run{Status: row}).terminal() {
			ended[row.ID] = stateOf(row.Status)
		}
	}

	return ended, nil
}

// stopRound cancels the open run of the round item of the base. A round item with no run, or with no run to cancel, is already stopped.
func (c *Client) stopRound(ctx context.Context, base string) error {
	err := c.cancelItem(ctx, model.RoundItem(base))
	if errors.Is(err, errNoRun) || errors.Is(err, ErrWrongState) {
		return nil
	}

	return err
}

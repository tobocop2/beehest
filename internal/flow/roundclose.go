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

// CloseRound stops the open run of the round item of the base with its children, then each open run of an item of the round by its run id, gives each item the end state of its run,
// and closes the round, and returns its number. An item whose run is gone gets ledger.ItemCancelled.
// The rows stay in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) CloseRound(ctx context.Context, base string) (int, error) {
	held, err := ledger.Open(ctx, c.dir)
	if err != nil {
		return 0, fmt.Errorf("close the round of base %s: %w", base, err)
	}

	number, err := c.closeRound(ctx, held, base)

	return number, errors.Join(err, held.Close())
}

// closeRound checks that the base has an open round, stops the round run, stops the open item runs and writes the end state of each item, then closes the round in the ledger.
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

// RestartRound cancels the open run of the round item of the base with its children when another build started it, so the caller can run the round item again on this build.
// A run of this build, a run that ended and no run are left alone. The round stays open in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) RestartRound(ctx context.Context, base string) error {
	if _, err := c.OpenRound(ctx, base); err != nil {
		return err
	}

	return c.stopStranded(ctx, model.RoundItem(base))
}

// stopStranded cancels the newest run of the item with its children when it is open under another build: no build of this version can finish it.
func (c *Client) stopStranded(ctx context.Context, item string) error {
	last, err := c.newest(item)
	if errors.Is(err, errNoRun) {
		return nil
	}

	if err != nil {
		return err
	}

	if last.terminal() || last.Status.ApplicationVersion == c.version {
		return nil
	}

	return c.cancelRun(ctx, item, last)
}

// settleItems stops each open run of the running items of the round and gives each item the end state of its run, in the words of RunState. An item whose run is gone stays running.
func (c *Client) settleItems(ctx context.Context, held *ledger.Ledger, base string, number int) error {
	items, err := held.RunningItems(ctx, base, number)
	if err != nil || len(items) == 0 {
		return err
	}

	ended, err := c.endRuns(ctx, items)
	if err != nil {
		return fmt.Errorf("stop the runs of round %d of base %s: %w", number, base, err)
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

// endRuns cancels each open run of the items through the cancel chain, as beehest cancel does with a run id, and returns the end state of each run by run id.
// A run that a spawn joined is no child of the round run, so only this cancel stops it.
func (c *Client) endRuns(ctx context.Context, items []ledger.RoundItem) (map[string]RunState, error) {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.Run
	}

	rows, err := c.store().List(dbos.WithFilterWorkflowIDs(ids...), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return nil, err
	}

	ended := map[string]RunState{}

	for _, row := range rows {
		if ended[row.ID], err = c.endRun(ctx, run{Status: row}); err != nil {
			return nil, err
		}
	}

	return ended, nil
}

// endRun returns the state of a run that has ended, and cancels an open run, whose state is then runCancelled.
func (c *Client) endRun(ctx context.Context, target run) (RunState, error) {
	if target.terminal() {
		return stateOf(target.Status.Status), nil
	}

	return runCancelled, c.cancelTarget(ctx, target)
}

// stopRound cancels the open run of the round item of the base. A round item with no run, or with no run to cancel, is already stopped.
func (c *Client) stopRound(ctx context.Context, base string) error {
	err := c.cancelItem(ctx, model.RoundItem(base))
	if errors.Is(err, errNoRun) || errors.Is(err, ErrWrongState) {
		return nil
	}

	return err
}

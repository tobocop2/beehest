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

// CloseRound stops the open run of the round of the base with its children, an attempt of the round item or a pass, marks the running items of the round canceled and closes the round, and returns its number.
// The rows stay in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) CloseRound(ctx context.Context, base string) (int, error) {
	held, err := ledger.Open(ctx, c.dir)
	if err != nil {
		return 0, fmt.Errorf("close the round of base %s: %w", base, err)
	}

	number, err := c.closeRound(ctx, held, base)

	return number, errors.Join(err, held.Close())
}

// closeRound checks that the base has an open round, stops the round run, marks each running pass of the round canceled, then closes the round in the ledger.
func (c *Client) closeRound(ctx context.Context, held *ledger.Ledger, base string) (int, error) {
	if _, err := held.OpenRound(ctx, base); err != nil {
		return 0, err
	}

	if err := c.stopRound(ctx, base); err != nil {
		return 0, err
	}

	if err := held.EndPasses(ctx, base, ledger.PassState(runRunning), ledger.PassState(runCancelled)); err != nil {
		return 0, err
	}

	return held.CloseRound(ctx, base)
}

// RestartRound cancels the open run of the round of the base with its children, an attempt of the round item or a pass, when another build started it, so the caller can run the round item again on this build.
// A run of this build, a run that ended and no run are left alone. The round stays open in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) RestartRound(ctx context.Context, base string) error {
	if _, err := c.OpenRound(ctx, base); err != nil {
		return err
	}

	return c.stopStranded(ctx, base)
}

// stopStranded cancels the run of the round of the base with its children when it is open under another build: no build of this version can finish it.
func (c *Client) stopStranded(ctx context.Context, base string) error {
	last, err := c.roundRun(base)
	if errors.Is(err, errNoRun) {
		return nil
	}

	if err != nil {
		return err
	}

	if last.terminal() || last.Status.ApplicationVersion == c.version {
		return nil
	}

	return c.cancelRun(ctx, model.RoundItem(base), last)
}

// stopRound cancels the open run of the round of the base. A round item with no run, or with no run to cancel, is already stopped. A run of another build is refused.
func (c *Client) stopRound(ctx context.Context, base string) error {
	last, err := c.roundRun(base)

	switch {
	case errors.Is(err, errNoRun):
		return nil
	case err != nil:
		return err
	case !last.terminal() && last.Status.ApplicationVersion != c.version:
		return strandedError(last, c.version)
	case !last.cancelable():
		return nil
	}

	if err := c.cancelRun(ctx, model.RoundItem(base), last); !errors.Is(err, ErrWrongState) {
		return err
	}

	return nil
}

// roundRun returns the run of the round of the base: the newest attempt of the round item, or a pass of the base that started after it.
func (c *Client) roundRun(base string) (run, error) {
	item := model.RoundItem(base)

	last, err := c.newest(item)
	if err != nil {
		return run{}, err
	}

	rows, err := c.store().List(dbos.WithFilterWorkflowIDPrefix(passPrefix+base+attemptMarker), dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return run{}, fmt.Errorf("list the passes of %s: %w", item, err)
	}

	for _, row := range rows {
		if passOfBase(base, row.ID) && row.CreatedAt.After(last.Status.CreatedAt) {
			last = run{Status: row}
		}
	}

	return last, nil
}

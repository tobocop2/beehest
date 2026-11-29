package flow

import (
	"context"
	"errors"
	"fmt"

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

// CloseRound stops the open run of the round item of the base with its children, marks the running items of the round canceled and closes the round, and returns its number.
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

// stopRound cancels the open run of the round item of the base. A round item with no run, or with no run to cancel, is already stopped.
func (c *Client) stopRound(ctx context.Context, base string) error {
	err := c.cancelItem(ctx, model.RoundItem(base))
	if errors.Is(err, errNoRun) || errors.Is(err, ErrWrongState) {
		return nil
	}

	return err
}

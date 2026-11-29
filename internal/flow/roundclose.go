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

// closeRound checks that the base has an open round, stops the round run, then closes the round in the ledger.
func (c *Client) closeRound(ctx context.Context, held *ledger.Ledger, base string) (int, error) {
	if _, err := held.OpenRound(ctx, base); err != nil {
		return 0, err
	}

	if err := c.stopRound(ctx, base); err != nil {
		return 0, err
	}

	return held.CloseRound(ctx, base)
}

// stopRound cancels the open run of the round item of the base. A round item with no run, or with no run to cancel, is already stopped.
func (c *Client) stopRound(ctx context.Context, base string) error {
	err := c.cancelItem(ctx, model.RoundItem(base))
	if errors.Is(err, errNoRun) || errors.Is(err, ErrWrongState) {
		return nil
	}

	return err
}

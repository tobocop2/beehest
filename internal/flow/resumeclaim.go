package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// underClaim runs reopen while this client holds the claim on the item of the run last. The run keeps the claim when it opens again. The claim goes back when reopen fails.
func (c *Client) underClaim(ctx context.Context, item string, last run, reopen func() error) error {
	project, owner, err := c.takeClaim(ctx, item, last)
	if err != nil {
		return err
	}

	stop := c.keepClaim(ctx, project, last.Status.ID, owner)
	err = reopen()

	stop()

	if err != nil {
		return errors.Join(err, c.dropClaim(ctx, project, item, last.Status.ID, owner))
	}

	return nil
}

// takeClaim takes the claim on the item of a run for its resume and saves the token for the run, also when the run never had a claim. The run reads that token in place of the recorded one.
// Another resume can have run the run to its end since last was read, and that end frees the claim. So the run is read again once the claim is held, and a run that changed gives the claim back.
func (c *Client) takeClaim(ctx context.Context, item string, last run) (project, owner string, err error) {
	in, err := last.input()
	if err != nil {
		return "", "", err
	}

	key, err := c.resumeKeyOf(in, last)
	if err != nil {
		return "", "", err
	}

	owner, err = c.claimSaved(ctx, in.Project, item, last.Status.ID, key)
	if err != nil {
		return "", "", err
	}

	if err := c.requireSameEnd(last.Status); err != nil {
		return "", "", errors.Join(err, c.dropClaim(ctx, in.Project, item, last.Status.ID, owner))
	}

	return in.Project, owner, nil
}

// resumeKeyOf returns the key of the claim of a resume of last. It refuses a run that changed since last was read.
func (c *Client) resumeKeyOf(in ItemInput, last run) (string, error) {
	now, err := c.sameEnd(last.Status)
	if err != nil {
		return "", err
	}

	return in.resumeKey(now, c.dir)
}

// claimSaved saves the token of the key for the run id and then takes the claim with it, so a resume that stops in the take leaves a token that a cancel gives back.
// A refused take puts the earlier token back. After any other error the store can hold the claim, so the token stays: the same resume takes the same claim again.
func (c *Client) claimSaved(ctx context.Context, project, item, id, key string) (string, error) {
	earlier, err := savedOwner(c.dir, id)
	if err != nil {
		return "", err
	}

	owner := c.give.Lifecycle.Owner(key)
	if err := saveOwner(c.dir, id, owner); err != nil {
		return "", err
	}

	_, err = c.claimWith(ctx, project, item, key, "the same command")
	if claimHeld(err) {
		err = errors.Join(err, restoreOwner(c.dir, id, owner, earlier))
	}

	return owner, err
}

// claimWith takes the claim on the item with the key, under a timeout. again is the command that the error tells the user to run once the claim is free.
func (c *Client) claimWith(ctx context.Context, project, item, key, again string) (string, error) {
	bound, cancel := c.give.limit(context.WithoutCancel(ctx))
	defer cancel()

	owner, err := c.give.Lifecycle.Claim(bound, project, item, key)
	if claimHeld(err) {
		agent, unread := recordedAgent(bound, c.dir, project, item)
		err = errors.Join(withAgent(err, agent), unread)
	}

	if err != nil {
		return "", fmt.Errorf("%s of item %s: %w%s If a canceled run holds the claim, the next beehest run frees it. Then run %s again", model.StepClaim, item, err, fullStop(err), again)
	}

	return owner, nil
}

// keepClaim renews the claim of the run id until the returned function is called, so a reopen that takes longer than the lease keeps it. That function returns when the last renewal ended.
func (c *Client) keepClaim(ctx context.Context, project, id, owner string) (stop func()) {
	if c.give.Beats == nil {
		return func() {}
	}

	bound, cancel := context.WithCancel(context.WithoutCancel(ctx))

	var renewals sync.WaitGroup

	renewals.Go(func() {
		for proc.Sleep(bound, cmp.Or(c.give.Clock.Poll, tickInterval)) == nil {
			if err := c.renewClaim(bound, project, id, owner); err != nil && bound.Err() == nil {
				c.logger.WarnContext(bound, "cannot renew the claim of a run that is being resumed; beehest tries again", "run", id, "error", err)
			}
		}
	})

	return func() {
		cancel()
		renewals.Wait()
	}
}

// renewClaim renews the claim once, and the age of the saved token with it: a gate of the run waits for the resume only while the token is young.
// A claim that is gone leaves the token as it is. The run then ends at its first renewal, before it works.
func (c *Client) renewClaim(ctx context.Context, project, id, owner string) error {
	bound, cancel := c.give.limit(ctx)
	defer cancel()

	gone, err := c.give.Beats.Beat(bound, project, owner)
	if err != nil || gone != "" {
		return err //nolint:wrapcheck // keepClaim logs the error with its context
	}

	return touchOwner(c.dir, id, owner)
}

// giveHeld gives back what a canceled attempt holds, and returns its token. The claim of an attempt that recorded no token goes back without a worktree, see giveUnrecorded.
func (c *Client) giveHeld(ctx context.Context, a *attempt) (string, error) {
	owner, err := releaseOwner(c.flow, a)
	if errors.Is(err, errNoOwner) {
		return "", c.giveUnrecorded(ctx, a.id)
	}

	if err != nil {
		return "", err
	}

	return owner, c.giveOwned(ctx, a, owner)
}

// giveUnrecorded gives back the claim that the run id took and did not record, as a stop in the claim step leaves it. A run with no such claim gives nothing back.
// The worktree stays: a run cuts none before its claim, so the folder is the work of another run.
func (c *Client) giveUnrecorded(ctx context.Context, id string) error {
	row, err := c.row(id)
	if errors.Is(err, errNoRow) {
		return nil
	}

	if err != nil {
		return err
	}

	in, err := run{Status: row}.input()
	if err != nil || in.ClaimKey == "" {
		return err
	}

	return c.releaseOwn(ctx, in, c.give.Lifecycle.Owner(in.claimKey(id)))
}

// releaseOwn gives the claim of the owner on the item back, under a timeout. An item that another owner holds is no error: this owner has no claim to give back.
func (c *Client) releaseOwn(ctx context.Context, in ItemInput, owner string) error {
	bound, cancel := c.give.limit(context.WithoutCancel(ctx))
	defer cancel()

	if err := c.give.Lifecycle.Release(bound, in.Project, in.Item, owner); err != nil && !claimHeld(err) {
		return fmt.Errorf("%s of item %s: %w", model.StepRelease, in.Item, err)
	}

	return nil
}

// giveUnstarted gives back the claim of a run that failed before its work began, and nothing else.
// A run that was refused because another run holds the item took no claim, so it gives nothing back.
// A canceled run has a give-back of its own. An engine that stops, or that lost the run or its database, gives nothing back: the engine that continues the run holds the same claim.
func (e *Engine) giveUnstarted(ctx dbos.Context, a *attempt, failed error) {
	if ctx.Err() != nil || claimHeld(failed) || leftRun(failed) || e.holder.reason() != nil {
		return
	}

	if err := e.dropUnstarted(ctx, a); err != nil {
		e.logger.Warn("cannot release the item of a run that did not start; the claim ends with its lease", "item", a.in.Item, "error", err)
	}
}

// dropUnstarted releases the claim that the resume of the run saved, else the one that the run took and did not record.
func (e *Engine) dropUnstarted(ctx context.Context, a *attempt) error {
	saved, err := savedOwner(e.dir, a.id)
	if err != nil {
		return err
	}

	if saved == "" {
		return e.asClient().giveUnrecorded(ctx, a.id)
	}

	return e.asClient().dropClaim(ctx, a.in.Project, a.in.Item, a.id, saved)
}

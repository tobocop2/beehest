package flow

import (
	"context"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/workflow"
)

// replaces reports whether the start cancels the open run of its item before it starts one. A start that names a run waits for that run, so it cancels none.
func (in ItemInput) replaces() bool {
	return in.OnOpen == workflow.OnOpenReplace && in.Continues == ""
}

// underReplace runs start, which reads the newest run of the item and starts or joins a run. A start that replaces first cancels the open run, and it holds probe.lock from the cancel
// to the end of start, so a reader that holds the lock never sees the item with no open run between the cancel and the new run.
func (c *Client) underReplace(in ItemInput, start func() error) error {
	if !in.replaces() {
		return start()
	}

	return c.underProbe(func() error {
		// A replace starts a new attempt, so the config check comes before the cancel: a refused start changes nothing.
		if err := c.sameConfigAsEngine(in); err != nil {
			return err
		}

		if err := c.replaceHeld(in.Item, in.Project, in.Debounce > 0); err != nil {
			return err
		}

		return start()
	})
}

// moveInStart moves the run of another build for a start. A start that replaces holds probe.lock already, and a second take of the lock in the same process waits for ever,
// so it moves under the lock it holds. Such a start names no run.
func (c *Client) moveInStart(ctx context.Context, plan attemptPlan, in ItemInput) error {
	if !in.replaces() || !plan.Move {
		return c.moveNamed(ctx, plan, in.Item, in.Continues)
	}

	return c.moveHeld(ctx, in.Item, "")
}

// planReplacing plans one spawned item after the replace that the spawn call asks for.
func (e *Engine) planReplacing(ctx context.Context, in ItemInput, id string, taken []string, policy workflow.OnOpen, again bool) (spawnedRun, error) {
	if policy == workflow.OnOpenReplace {
		if err := refuseAncestor(in, id, e.parentOf); err != nil {
			return spawnedRun{}, err
		}
	}

	if err := e.asClient().replaceOpen(id, in.Project, policy); err != nil { //nolint:contextcheck // the cancel and the release bound their own work, as in moveHeld
		return spawnedRun{}, err
	}

	return e.planOne(ctx, in, id, taken, again)
}

// refuseAncestor refuses a replace of the item of the spawning run, or of an item that a run above it executes: the cancel would stop the run that spawns it.
// parentOf returns the id of the run that spawned a run, or an empty text at the top.
func refuseAncestor(in ItemInput, id string, parentOf func(string) (string, error)) error {
	if in.Item == id {
		return fmt.Errorf("item %s spawns itself, and on_open=%q would cancel the run that spawns it. Leave it out of items", id, workflow.OnOpenReplace)
	}

	for above := in.Parent; above != ""; {
		if item, ok := itemOfRun(above); ok && item == id {
			return fmt.Errorf("item %s is an ancestor of item %s, and on_open=%q would cancel the run that spawns it. Leave it out of items", id, in.Item, workflow.OnOpenReplace)
		}

		next, err := parentOf(above)
		if err != nil {
			return fmt.Errorf("read the run %s above item %s: %w", above, in.Item, err)
		}

		above = next
	}

	return nil
}

// parentOf returns the id of the run that spawned the run, or an empty text when the run has no parent.
func (e *Engine) parentOf(id string) (string, error) {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(id))
	if err != nil || len(rows) == 0 {
		return "", err
	}

	return rows[0].ParentWorkflowID, nil
}

// replaceOpen cancels the open run of the item, with its children, when the policy is replace. The next attempt then starts through planOf, because a canceled run is terminal.
// The read of the run, the project check and the cancel run under probe.lock, so a mover of the run finishes first and the read sees the rewound run.
func (c *Client) replaceOpen(item, project string, policy workflow.OnOpen) error {
	if policy != workflow.OnOpenReplace {
		return nil
	}

	return c.underProbe(func() error { return c.replaceHeld(item, project, false) })
}

// replaceHeld is replaceOpen while probe.lock is held. It reads the run again: a run that ended since needs no cancel, and a run of another project is refused before any cancel.
// A failed run is left alone, so planOf refuses it as it does for a start with no option.
// A debounced start (debounced is true) leaves a delayed run alone: the start bounces that run in place of replacing it.
func (c *Client) replaceHeld(item, project string, debounced bool) error {
	last, found, err := latestRun(c.store(), item)
	if err != nil || !found || last.terminal() {
		return err
	}

	if err := startProject(last, item, project, c.version); err != nil {
		return err
	}

	if debounced && last.delayed() {
		return nil
	}

	// The new run that follows the cancel is refused first, so no refused start cancels a run.
	if err := refuseUncappedRound(c.uncappedRound, item); err != nil {
		return err
	}

	return c.cancelHeld(context.Background(), item, last)
}

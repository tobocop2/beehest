package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

// OpenRound returns the number of the open round of the base in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound.
func (c *Client) OpenRound(ctx context.Context, base string) (int, error) {
	held, err := ledger.Open(ctx, c.database, c.dir)
	if err != nil {
		return 0, fmt.Errorf("read the round of base %s: %w", base, err)
	}

	number, err := held.OpenRound(ctx, base)

	return number, errors.Join(err, held.Close())
}

// CloseRound stops the open run of the round of the base with its children, an attempt of the round item or a pass, then each open run of an item of the round by its run id,
// marks each running pass canceled, gives each item the end state of its run, closes the round and returns its number. An item whose run is gone gets ledger.ItemCancelled.
// The rows stay in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) CloseRound(ctx context.Context, base string) (int, error) {
	held, err := ledger.Open(ctx, c.database, c.dir)
	if err != nil {
		return 0, fmt.Errorf("close the round of base %s: %w", base, err)
	}

	number, err := c.closeRound(ctx, held, base)

	return number, errors.Join(err, held.Close())
}

// closeRound checks that the base has an open round, stops the round run, marks each running pass canceled, stops the open item runs and writes the end state of each item, then closes the round.
func (c *Client) closeRound(ctx context.Context, held *ledger.Ledger, base string) (int, error) {
	number, err := held.OpenRound(ctx, base)
	if err != nil {
		return 0, err
	}

	if err := c.stopRound(ctx, base); err != nil {
		return 0, err
	}

	if err := held.EndPasses(ctx, base, ledger.PassState(runRunning), ledger.PassState(runCancelled)); err != nil {
		return 0, err
	}

	if err := c.settleItems(ctx, held, base, number, c.closeStop()); err != nil {
		return 0, err
	}

	return held.CloseRound(ctx, base)
}

// RestartRound cancels the open run of the round of the base with its children, an attempt of the round item or a pass, when another build started it, so the caller can run the round item again on this build.
// When it cancels that run, it marks each running pass canceled: the canceled pass, and a pass that next_pass recorded and no run started.
// Whether or not it canceled a run now, it stops each open item run of the round that another build started, so a restart that failed part-way, or that a build without this fix ran, is finished by the next one.
// A run of this build, a run that ended with its ledger row, and no run are left alone.
// The round stays open in the ledger. A base with no open round gives an error that wraps ledger.ErrNoRound, and nothing is stopped.
func (c *Client) RestartRound(ctx context.Context, base string) error {
	held, err := ledger.Open(ctx, c.database, c.dir)
	if err != nil {
		return fmt.Errorf("restart the round of base %s: %w", base, err)
	}

	return errors.Join(c.restartRound(ctx, held, base), held.Close())
}

// restartRound checks that the base has an open round, stops the run of the round when another build started it and then marks each running pass canceled, then stops the open item runs of the round that another build started.
func (c *Client) restartRound(ctx context.Context, held *ledger.Ledger, base string) error {
	number, err := held.OpenRound(ctx, base)
	if err != nil {
		return err
	}

	if err := c.refuseUncappedRestart(base); err != nil {
		return err
	}

	stopped, err := c.stopStranded(ctx, base)
	if err != nil {
		return err
	}

	if stopped {
		if err := held.EndPasses(ctx, base, ledger.PassState(runRunning), ledger.PassState(runCancelled)); err != nil {
			return err
		}
	}

	return c.settleItems(ctx, held, base, number, c.restartStop())
}

// refuseUncappedRestart refuses, before the restart stops anything, a restart that a new run of the round follows. An open run of this build is joined, so no run follows.
func (c *Client) refuseUncappedRestart(base string) error {
	last, err := c.roundRun(base)
	if err != nil && !errors.Is(err, errNoRun) {
		return err
	}

	if err == nil && !last.terminal() && last.Status.ApplicationVersion == c.version {
		return nil
	}

	return refuseUncappedRound(c.uncappedRound, model.KeyItem(base))
}

// keepsRow reports whether a restart leaves a run and the ledger row of its item as they are: a run that ended, and a run of this build.
func (c *Client) keepsRow(one run) bool {
	return one.terminal() || one.Status.ApplicationVersion == c.version
}

// itemStop says how settleItems ends the open item runs of a round: which runs it leaves open, and how it cancels the others.
type itemStop struct {
	spare  func(run) bool
	cancel func(context.Context, run) error
}

// closeStop is the stop of a round close: it cancels every open item run, and refuses a run that another build started.
func (c *Client) closeStop() itemStop {
	return itemStop{spare: func(run) bool { return false }, cancel: c.cancelTarget}
}

// restartStop is the stop of a round restart: it leaves the runs of this build open and cancels the runs that another build started, which no build of this version can finish.
func (c *Client) restartStop() itemStop {
	return itemStop{spare: c.keepsRow, cancel: c.cancelOpen}
}

// stopStranded cancels the run of the round of the base with its children when it is open under another build: no build of this version can finish it. stopped says whether it canceled a run.
func (c *Client) stopStranded(ctx context.Context, base string) (bool, error) {
	last, err := c.roundRun(base)
	if errors.Is(err, errNoRun) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if last.terminal() || last.Status.ApplicationVersion == c.version {
		return false, nil
	}

	return true, c.cancelRun(ctx, model.KeyItem(base), last)
}

// settleItems stops each open run of the running items of the round, except the runs that stop.spare names, and gives each item the end state of its run, in the words of RunState.
// An item whose run is gone, or that stop.spare names, stays running.
func (c *Client) settleItems(ctx context.Context, held *ledger.Ledger, base string, number int, stop itemStop) error {
	items, err := held.RunningItems(ctx, base, number)
	if err != nil || len(items) == 0 {
		return err
	}

	ended, err := c.endRuns(ctx, items, stop)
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

// endRuns cancels each open run of the items through the cancel chain, as beehest cancel does with a run id, and returns the end state of each run by run id. A run that stop.spare names is left alone and has no end state.
// A run that a spawn joined is no child of the round run, so only this cancel stops it.
func (c *Client) endRuns(ctx context.Context, items []ledger.RoundItem, stop itemStop) (map[string]RunState, error) {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.Run
	}

	rows, err := c.store().List(dbos.WithFilterWorkflowIDs(ids...), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return nil, err
	}

	ended := map[string]RunState{}

	for _, row := range unspared(rows, stop.spare) {
		if ended[row.ID], err = c.endRun(ctx, run{Status: row}, stop.cancel); err != nil {
			return nil, err
		}
	}

	return ended, nil
}

// unspared returns the rows of the runs that spare does not name.
func unspared(rows []dbos.WorkflowStatus, spare func(run) bool) []dbos.WorkflowStatus {
	return slices.DeleteFunc(slices.Clone(rows), func(row dbos.WorkflowStatus) bool { return spare(run{Status: row}) })
}

// endRun returns the state of a run that has ended, and cancels an open run, whose state is then runCancelled.
func (c *Client) endRun(ctx context.Context, target run, cancel func(context.Context, run) error) (RunState, error) {
	if target.terminal() {
		return stateOf(target.Status.Status), nil
	}

	return runCancelled, cancel(ctx, target)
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

	if err := c.cancelRun(ctx, model.KeyItem(base), last); !errors.Is(err, ErrWrongState) {
		return err
	}

	return nil
}

// roundRun returns the run of the round of the base: the newest attempt of the round item, or a pass of the base that started after it.
func (c *Client) roundRun(base string) (run, error) { return roundRunOf(c.store(), base) }

// roundRunOf is roundRun on a view of the store, so the reads that have no Client see the same run of the round.
func roundRunOf(client storeView, base string) (run, error) {
	item := model.KeyItem(base)

	last, err := newestOf(client, item)
	if err != nil {
		return run{}, err
	}

	rows, err := client.List(dbos.WithFilterWorkflowIDPrefix(passPrefix+base+attemptMarker), dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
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

// startPlan is the plan of a start of the item. A start that continues a run joins that run and reads no other. For a round item it also reads the run of the round as round close and round restart do, so a start joins the open pass of this build.
// A plan that starts a new run of a round is refused when no cap limits the round.
func (c *Client) startPlan(last run, found bool, in ItemInput, resumed bool) (attemptPlan, error) {
	if in.Continues != "" {
		return c.continuedPlan(in)
	}

	plan, err := planOf(last, found, in, c.version, resumed)
	if err != nil {
		return plan, err
	}

	plan, err = c.passPlan(in.Item, plan)
	if err != nil || plan.Join != "" {
		return plan, err
	}

	return plan, refuseUncappedRound(c.uncappedRound, in.Item)
}

// passPlan joins the open pass of the round when the plan starts a new attempt of a round item. An open pass of another build is refused and names round restart.
func (c *Client) passPlan(item string, plan attemptPlan) (attemptPlan, error) {
	key, isRound := model.RoundKey(item)
	if !isRound || plan.Join != "" {
		return plan, nil
	}

	open, isOpen, err := c.openPass(key)
	if err != nil || !isOpen {
		return plan, err
	}

	if err := c.refuseStrandedPass(item, open); err != nil {
		return attemptPlan{}, err
	}

	return attemptPlan{Join: open.Status.ID}, nil
}

// refuseStrandedPass refuses an open pass that the build which started it no longer serves, and names round restart. A pass never moves to another build by a start.
func (c *Client) refuseStrandedPass(item string, open run) error {
	if open.Status.ApplicationVersion == c.version {
		return nil
	}

	key, _ := model.RoundKey(item)

	return namedVersions(fmt.Errorf("%w: pass %s of %s is open under the build that started it. Run beehest round restart %s, then start again", errStranded, open.Status.ID, item, model.KeyArgs(key)), open, c.version)
}

// openPass returns the run of the round of the base when it is a pass that has not ended.
func (c *Client) openPass(base string) (run, bool, error) {
	current, err := c.roundRun(base)
	if errors.Is(err, errNoRun) {
		return run{}, false, nil
	}

	_, _, isPass := passOfRun(current.Status.ID)

	return current, err == nil && isPass && !current.terminal(), err
}

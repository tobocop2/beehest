package flow

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
)

// cancelAttribute names the attribute of a run that holds its cancel mark.
const cancelAttribute = "cancel"

// cancelIDAttribute names the attribute of a run that holds the random id of its last cancel. It stays when the cancel mark goes, so no two resumes with a cancel between them get the same token.
const cancelIDAttribute = "cancel_id"

// A cancel mark is an attribute of a run. It holds the item and the project of the run, and the claim token the run held at the cancel.
// beehest cancel sets it before it cancels the run. The mark ends when the release of the worktree and the claim ends.
// A mark that is still there at the next start shows a release that no process finished.

// cancelMark is what a cancel mark holds: the item and the project of the run, and the token of the claim that the run held at the cancel, or none.
type cancelMark struct {
	ItemInput

	Owner string `json:"owner,omitempty"`
	// Held is true when the give-back waited for an agent of the run. Its claim then goes back also after a newer run of the item started.
	Held bool `json:"held,omitempty"`
}

// attempt returns the attempt that the give-back of the mark releases: the run of the mark with the token of the mark.
func (m cancelMark) attempt(id string) *attempt {
	return &attempt{id: id, in: m.ItemInput, owner: m.Owner}
}

// ofOther reports whether the mark names a claim token other than owner. A mark with no token is of any owner.
func (m cancelMark) ofOther(owner string) bool { return m.Owner != "" && m.Owner != owner }

// cancelMarkOf decodes the cancel attribute of a row. A row with no mark, or a cleared one, returns false.
func cancelMarkOf(row dbos.WorkflowStatus) (cancelMark, bool, error) {
	var mark cancelMark

	set, err := decodeAttribute(row, cancelAttribute, &mark)
	if err != nil {
		return cancelMark{}, false, fmt.Errorf("read the cancel mark of run %s: %w", row.ID, err)
	}

	return mark, set, nil
}

// markCancel sets the cancel mark and a new cancel id of a run, and the closed mark when one is given. The attribute update is one write on the row of the run, so it works on a run that is open, canceled or ended.
func markCancel(client dbos.Client, id string, mark cancelMark, closed ...closedMark) error {
	attributes := map[string]any{cancelAttribute: mark, cancelIDAttribute: rand.Text()}
	for _, ended := range closed {
		attributes[closedAttribute] = ended
	}

	if err := dbos.SetWorkflowAttributes(client, id, attributes, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("mark the cancel of run %s: %w", id, err)
	}

	return nil
}

// clearCancel removes the cancel mark of a run and leaves its cancel id.
func clearCancel(client dbos.Client, id string) error {
	if err := dbos.SetWorkflowAttributes(client, id, map[string]any{cancelAttribute: nil}, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("clear the cancel mark of run %s: %w", id, err)
	}

	return nil
}

// readCancel reads the cancel mark of one run. A run that the store does not hold has no mark.
func readCancel(view storeView, id string) (cancelMark, bool, error) {
	rows, err := view.List(dbos.WithFilterWorkflowIDs(id))
	if err != nil {
		return cancelMark{}, false, fmt.Errorf("read run %s: %w", id, err)
	}

	if len(rows) == 0 {
		return cancelMark{}, false, nil
	}

	return cancelMarkOf(rows[0])
}

// marksOf reads the cancel mark of each row, by run id. A mark that cannot be read is logged and skipped: it must not stop the sweep of the other runs.
func marksOf(rows []dbos.WorkflowStatus, logger *slog.Logger) map[string]cancelMark {
	marks := make(map[string]cancelMark)

	for _, row := range rows {
		mark, set, err := cancelMarkOf(row)

		switch {
		case err != nil:
			logger.Warn("skipped a cancel mark", "error", err)
		case set:
			marks[row.ID] = mark
		}
	}

	return marks
}

// pendingCancels reads the cancel mark of every run that has one of the statuses, or that a cancel ended after it failed, by run id. The store cannot filter runs by attribute on SQLite, so it lists by status.
// The store holds a run that a cancel ended as failed, so one query on the run table finds the failed runs that hold a closed mark, and the read lists them by id and keeps those that read as canceled.
// On SQLite the plan of that query is a scan of the run table, so its cost grows with the runs of the store, closed or not.
func (e *Engine) pendingCancels(statuses ...dbos.WorkflowStatusType) (map[string]cancelMark, error) {
	rows, err := e.store().List(dbos.WithFilterStatus(statuses...))
	if err != nil {
		return nil, fmt.Errorf("read the cancel marks: %w", err)
	}

	closed, err := e.closedRuns()
	if err != nil {
		return nil, fmt.Errorf("read the cancel marks: %w", err)
	}

	return marksOf(withoutFailed(append(rows, closed...)), e.logger), nil
}

// closedRuns lists the failed runs that hold a closed mark, as the view reads them.
func (e *Engine) closedRuns() ([]dbos.WorkflowStatus, error) {
	ids, err := e.places.closedIDs(e.ctx)
	if err != nil {
		return nil, err
	}

	return listByIDs(e.store().List, ids, closedBatch)
}

// forgetRun removes the token file of a run that the store deleted. Its cancel mark went with the row. A missing file is not an error.
func forgetRun(dir, id string) error {
	return removeFile(ownerPath(dir, id))
}

// forgetAttempt removes what a run holds for the claim token owner: the token file when it holds owner, and the cancel mark when it names owner
// or no token. A token that a later resume saved, and the mark of a later cancel, stay.
func forgetAttempt(client dbos.Client, dir, id, owner string) error {
	return underOwners(dir, func() error {
		return errors.Join(removeOwnedToken(dir, id, owner), removeOwnedMark(viewOf(client, dir), id, owner))
	})
}

// removeOwnedMark clears the cancel mark of a run unless it names a token other than owner. The caller holds the owners lock.
func removeOwnedMark(view storeView, id, owner string) error {
	mark, set, err := readCancel(view, id)
	if err != nil || !set || mark.ofOther(owner) {
		return err
	}

	return clearCancel(view.flow, id)
}

// forget removes the files of a run and logs a failure: the run is over, so the failure stops nothing.
func (e *Engine) forget(id string) {
	e.warnOn(forgetRun(e.dir, id), id)
}

// forgetAttempt removes what a run holds for the claim token owner and logs a failure. The write outlives a stop of the engine.
func (e *Engine) forgetAttempt(id, owner string) {
	e.warnOn(forgetAttempt(dbos.WithoutCancel(e.ctx), e.dir, id, owner), id)
}

// markRunCancel sets the cancel mark of a run with the token of the claim that the run holds now. A run that recorded no claim gets a mark with no token.
// It reads the token and sets the mark under the owners lock, so a give-back that compares a mark and clears it never clears this one.
// A failed run that the cancel ends also gets its closed mark in the same write.
func markRunCancel(client dbos.Client, dir, id string, in ItemInput, closed ...closedMark) (cancelMark, error) {
	mark := cancelMark{ItemInput: in}

	err := underOwners(dir, func() error {
		owner, err := currentOwner(client, dir, id)
		if err != nil && !errors.Is(err, errNoOwner) {
			return fmt.Errorf("mark the cancel of run %s: %w", id, err)
		}

		mark.Owner = owner

		return markCancel(client, id, mark, closed...)
	})

	return mark, err
}

// warnOn logs a failure to remove what a run holds.
func (e *Engine) warnOn(err error, id string) {
	if err != nil {
		e.logger.Warn("cannot remove the files of a finished run", "run", id, "error", err)
	}
}

// sweepCancels gives back every run that beehest cancel canceled while an engine ran, when that engine stopped before its release ended.
// Launch calls it before the tick starts, so all the marks share one release timeout: a tracker that hangs delays the start once, not once for each mark.
// A mark on a run that is no longer canceled belongs to a run that was resumed or never canceled. The sweep reads the canceled runs and the open ones.
// A mark whose item has a newer run is dropped: the give-back would stop the agents of the newer run.
func (e *Engine) sweepCancels() {
	pending, err := e.pendingCancels(dbos.WorkflowStatusCancelled, dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed, dbos.WorkflowStatusSuspended)
	if err != nil {
		e.logger.Warn("cannot read the canceled runs", "error", err)

		return
	}

	ctx, cancel := ReleaseDeps{Clock: e.deps.Clock}.limit(context.WithoutCancel(e.ctx))
	defer cancel()

	for id, mark := range pending {
		e.sweepOne(ctx, mark.attempt(id), true)
	}
}

// sweepOne gives back the run of one mark, or drops the mark. A mark on a run that is not canceled belongs to a resumed run.
// At the start the mark goes. While the engine runs, it stays only for a run that is still open, because the cancel may still come.
// The mark that a was made from comes from an earlier list, so sweepOne decides from the row that it reads now. A tick calls it while cancels.begin holds the run, and a give-back clears
// its mark before it lets the run go. So a run that an earlier give-back released has no mark here, and nothing gives it back again.
func (e *Engine) sweepOne(ctx context.Context, a *attempt, atStart bool) {
	state, err := e.markState(a)

	switch {
	case err != nil:
		e.logger.WarnContext(ctx, "cannot read a canceled run", "run", a.id, "error", err)
	case state.canceled && state.marked && e.keptForAgent(ctx, a, atStart):
		// The mark stays, so the next tick looks again.
	case state.dropped(atStart):
		e.warnOn(underOwners(e.dir, func() error { return removeOwnedMark(viewOf(dbos.WithoutCancel(e.ctx), e.dir), a.id, a.owner) }), a.id)
	case !state.canceled:
		// beehest cancel sets the mark before it cancels the run, so the cancel may still come.
	case !state.marked:
		// An earlier give-back released the run, or a later cancel marked it again. The next tick reads the mark of a later cancel.
	default:
		e.giveBackSwept(ctx, a)
	}
}

// giveBackSwept gives back the canceled run of a mark.
func (e *Engine) giveBackSwept(ctx context.Context, a *attempt) {
	// The engine stopped after the cancel and before the run woke, so no live wait turned off the queued merge.
	if err := disarmCanceled(ctx, e.store().List, e.deps.Merge, a.id); err != nil {
		e.logger.WarnContext(ctx, "cannot turn off the queued merge of a canceled run", "run", a.id, "error", err)
	}

	e.giveBack(ctx, a)
}

// dropped reports whether the mark goes with no give-back. A mark whose give-back waited for an agent outlives a newer run.
func (m markRun) dropped(atStart bool) bool {
	return (m.superseded && !m.held) || (!m.canceled && (atStart || !m.open))
}

// keptForAgent reports whether an agent keeps the run of a mark from its give-back. It says so at a start, and when a tick sees it for the first time.
func (e *Engine) keptForAgent(ctx context.Context, a *attempt, atStart bool) bool {
	agent, first := e.heldForAgent(ctx, a)
	if agent == nil {
		return false
	}

	if atStart || first {
		e.sayHeld(ctx, a, agent)
	}

	return true
}

// attemptOf returns the attempt number in a run id. ok is false when the id has none.
func attemptOf(id, prefix string) (attempt int, ok bool) {
	attempt, err := strconv.Atoi(strings.TrimPrefix(id, prefix))

	return attempt, err == nil
}

// markState reads the runs of the item that the cancel mark of a names, with the passes of a round item.
func (e *Engine) markState(a *attempt) (state markRun, err error) {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDPrefix(runPrefixes(a.in.Item)...), dbos.WithFilterName(itemName))
	if err != nil {
		return markRun{}, err
	}

	newer := newerThan(a.id, a.in.Item, rows)

	for _, row := range rows {
		state.superseded = state.superseded || newer(row)

		if row.ID == a.id {
			state.readOwn(row, a.owner)
		}
	}

	return state, nil
}

// readOwn reads what the row of the run of the mark says.
func (m *markRun) readOwn(row dbos.WorkflowStatus, owner string) {
	m.canceled = row.Status == dbos.WorkflowStatusCancelled
	m.marked = holdsMark(row, owner)
	m.held = heldMark(row, owner)
	m.open = !run{Status: row}.terminal()
}

// holdsMark reports whether the row holds a cancel mark with the claim token owner. A mark that cannot be read is none.
func holdsMark(row dbos.WorkflowStatus, owner string) bool {
	mark, set, err := cancelMarkOf(row)

	return err == nil && set && mark.Owner == owner
}

// heldMark reports whether the row holds a cancel mark with the claim token owner whose give-back waited for an agent.
func heldMark(row dbos.WorkflowStatus, owner string) bool {
	mark, set, err := cancelMarkOf(row)

	return err == nil && set && mark.Owner == owner && mark.Held
}

// markedForOther reports whether the row holds a cancel mark that names a claim token other than owner. A mark that cannot be read is none.
func markedForOther(row dbos.WorkflowStatus, owner string) bool {
	mark, set, err := cancelMarkOf(row)

	return err == nil && set && mark.ofOther(owner)
}

// newerThan returns the test of a newer run of the item than the run with the id. For an attempt it is an attempt with a higher number; a name with no number counts as attempt 0.
// For a pass of a round it is an attempt of the round item or a pass of its base that started after the pass.
func newerThan(id, item string, rows []dbos.WorkflowStatus) func(dbos.WorkflowStatus) bool {
	prefix := runPrefix + item + attemptMarker
	own, _ := attemptOf(id, prefix)
	base, _ := model.RoundKey(item)
	started := startOf(rows, id)
	_, _, isPass := passOfRun(id)

	return func(row dbos.WorkflowStatus) bool {
		attempt, numbered := attemptOf(row.ID, prefix)
		if isPass {
			return (numbered || passOfBase(base, row.ID)) && row.CreatedAt.After(started)
		}

		return numbered && attempt > own
	}
}

// runPrefixes lists the prefixes of the run ids of an item: its attempts, and the passes of a round item.
func runPrefixes(item string) []string {
	prefixes := []string{runPrefix + item + attemptMarker}
	if base, isRound := model.RoundKey(item); isRound {
		prefixes = append(prefixes, passPrefix+base+attemptMarker)
	}

	return prefixes
}

// startOf returns the time that the run with the id started, or the zero time when no row has the id.
func startOf(rows []dbos.WorkflowStatus, id string) time.Time {
	for _, row := range rows {
		if row.ID == id {
			return row.CreatedAt
		}
	}

	return time.Time{}
}

// markRun is what the store says about the run of a cancel mark.
type markRun struct {
	// canceled is true when the store marks the run as canceled.
	canceled bool
	// marked is true when the run still holds the cancel mark that the give-back was made from.
	marked bool
	// held is true when that mark notes that its give-back waited for an agent.
	held bool
	// open is true when the run has not ended.
	open bool
	// superseded is true when the item has a newer run: a higher attempt, or a run of the round that started after a pass.
	superseded bool
}

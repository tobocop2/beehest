package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// resumeAttribute names the attribute of an item run that holds the note of its last resume.
	resumeAttribute = "resume"
	// openedAttribute names the attribute of a child that holds the stamp of the resume that opened it last.
	openedAttribute = "opened"
)

// resumeNote is what a resume writes on an item run before the rewind. The run reads it and opens its ended children again (see childOpener).
type resumeNote struct {
	// Run is the run that was resumed. A fork copies the attribute, and the note does not count for the new run.
	Run string `json:"run"`
	// Number counts the resumes of the run, from 1.
	Number int `json:"number"`
	// Raised and Moved hold the children that the raise of a gather or a move canceled, each with the number of the last resume that found it so.
	Raised map[string]int `json:"raised,omitempty"`
	Moved  map[string]int `json:"moved,omitempty"`
}

// openedStamp is what a resumed run writes on a child before it opens the child again: the run, the number of its resume, and the completion time in unix milliseconds of the end that it takes back.
// A child that the resumed run starts for the first time has no such end, and Ended is 0.
// Move is set when the open is a move. The stamp goes with the new pin, so a second try of the open can read it nowhere else.
type openedStamp struct {
	Run    string `json:"run"`
	Number int    `json:"number"`
	Ended  int64  `json:"ended,omitempty"`
	Move   bool   `json:"move,omitempty"`
}

// stopped reports whether the open that the run stamped on the child stopped before its rewind: the child still has the completion time of the stamp.
func (s openedStamp) stopped(id string, row dbos.WorkflowStatus) bool {
	return s.Run == id && s.Ended == row.CompletedAt.UnixMilli()
}

// openedStampOf reads the stamp of the resume that opened the child last, or an empty stamp when none did.
func openedStampOf(row dbos.WorkflowStatus) (openedStamp, error) {
	var stamp openedStamp

	if _, err := decodeAttribute(row, openedAttribute, &stamp); err != nil {
		return openedStamp{}, fmt.Errorf("read the stamp of run %s: %w", row.ID, err)
	}

	return stamp, nil
}

// resumeNoteOf reads the note of the last resume of the run, or an empty note when no resume wrote one.
func resumeNoteOf(row dbos.WorkflowStatus) (resumeNote, error) {
	var note resumeNote

	if _, err := decodeAttribute(row, resumeAttribute, &note); err != nil {
		return resumeNote{}, fmt.Errorf("read the note of the last resume of run %s: %w", row.ID, err)
	}

	if note.Run != row.ID {
		return resumeNote{}, nil
	}

	return note, nil
}

// next returns the note of the next resume of the run. It keeps the children of the last note, because a refused resume drops the record of the raise.
func (n resumeNote) next(run string, raised, moved []string) resumeNote {
	next := resumeNote{Run: run, Number: n.Number + 1, Raised: map[string]int{}, Moved: map[string]int{}}

	maps.Copy(next.Raised, n.Raised)
	maps.Copy(next.Moved, n.Moved)

	for _, id := range raised {
		next.Raised[id] = next.Number
	}

	for _, id := range moved {
		next.Moved[id] = next.Number
	}

	return next
}

// noteResume writes the note of a resume on an item run. last holds the last run of each item that the run started, and a move also notes each of them that is canceled.
func (c *Client) noteResume(id string, steps []dbos.StepInfo, last map[string]string, move bool) error {
	row, err := c.row(id)
	if err != nil || row.Name != itemName {
		return err
	}

	note, err := c.nextNote(row, slices.Collect(maps.Keys(raised(steps))), last, move)
	if err != nil {
		return err
	}

	if err := dbos.SetWorkflowAttributes(c.flow, id, map[string]any{resumeAttribute: note}, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("note the resume of run %s: %w", id, err)
	}

	return nil
}

// nextNote returns the note of the next resume of the run in row. raised holds the children that the raise of a gather canceled.
func (c *Client) nextNote(row dbos.WorkflowStatus, raised []string, last map[string]string, move bool) (resumeNote, error) {
	note, err := resumeNoteOf(row)
	if err != nil || !move {
		return note.next(row.ID, raised, nil), err
	}

	// The move cancels the children of the fork line too, also one that the run holds no record of yet. Its mark names them.
	line, err := c.childrenOfLine(row.ID, c.store().Exact)
	if err != nil {
		return resumeNote{}, err
	}

	ids := slices.Collect(maps.Values(last))
	for _, child := range line {
		if _, marked := moveMarkOf(child); marked {
			ids = append(ids, child.ID)
		}
	}

	moved, err := c.canceledOf(ids)

	return note.next(row.ID, raised, moved), err
}

// canceledOf returns the runs with these ids that are canceled.
func (c *Client) canceledOf(ids []string) ([]string, error) {
	var canceled []string

	for _, id := range ids {
		row, err := c.row(id)
		if err != nil {
			return nil, err
		}

		if stateOf(row.Status) == runCancelled {
			canceled = append(canceled, id)
		}
	}

	return canceled, nil
}

// childOpener opens the children of a resumed run again: where the run starts them, and where it reads their ends. So the run takes a failure of a child only from after its last resume, and on its own files.
// A run that no resume opened has a note with the number 0, and its opener opens nothing.
type childOpener struct {
	client *Client
	clock  clock
	note   resumeNote
	files  []workflow.PinnedFile
	// started holds the children that the run started in this walk. A run that round_pass adopted is not in it, and it stays as it ended.
	started map[string]bool
}

// idle reports whether no resume opened the run, so the run takes back the end of no child.
func (o *childOpener) idle() bool { return o == nil || o.note.Number == 0 }

// stamp is the stamp of the resume on a child whose end is ended. move says that the open is a move.
func (o *childOpener) stamp(ended int64, move bool) map[string]any {
	return map[string]any{openedAttribute: openedStamp{Run: o.note.Run, Number: o.note.Number, Ended: ended, Move: move}}
}

// startOptions returns the start option that stamps a child of a resumed run. The store ignores it for a child that it holds already.
func (o *childOpener) startOptions() []dbos.WorkflowOption {
	if o.idle() {
		return nil
	}

	return []dbos.WorkflowOption{dbos.WithWorkflowAttributes(o.stamp(0, false))}
}

// canceledIn returns the number of the last resume that found the child canceled by a raise or by a move, or 0.
func (n resumeNote) canceledIn(id string) int { return max(n.Raised[id], n.Moved[id]) }

// takesBack reports whether the resumed run opens the child again: the child failed, or a raise or a move canceled it, and this resume did not open it yet.
// A stamped end that the child still has is an open that stopped before its rewind, in this resume or in an earlier one, and the run does that open again.
func (o *childOpener) takesBack(row dbos.WorkflowStatus) (bool, error) {
	state := stateOf(row.Status)
	if o.idle() || (state != runFailed && state != runCancelled) {
		return false, nil
	}

	stamp, err := openedStampOf(row)
	if err != nil || (!stamp.stopped(o.note.Run, row) && !o.isDue(state, row.ID, stamp)) {
		return false, err
	}

	replaced, err := o.replaced(row)

	return !replaced && err == nil, err
}

// isDue reports whether the end of the child is from before this resume, and is a failure or the cancel of a raise or of a move that no resume took back.
func (o *childOpener) isDue(state RunState, id string, stamp openedStamp) bool {
	opened := 0
	if stamp.Run == o.note.Run {
		opened = stamp.Number
	}

	if opened == o.note.Number {
		return false
	}

	return state != runCancelled || o.note.canceledIn(id) > opened
}

// replaced reports whether this run, or a run that it was forked from, started a later attempt of the item.
func (o *childOpener) replaced(row dbos.WorkflowStatus) (bool, error) {
	item, _ := itemOfRun(row.ID)
	own, _ := attemptOf(row.ID, runPrefix+item+attemptMarker)

	attempts, err := attemptsOf(o.client.store(), item)
	if err != nil {
		return false, fmt.Errorf("list the runs of item %s: %w", item, err)
	}

	line, err := forkLine(o.client.store(), o.note.Run)

	return slices.ContainsFunc(attempts, func(one run) bool {
		return one.Attempt > own && slices.Contains(line, one.Status.ParentWorkflowID)
	}), err
}

// open opens the child again when the resumed run takes its end back, and reports whether it did. It waits while another run holds the claim of the item, without probe.lock:
// a canceled run gives its claim back at a tick, and the claim of an engine that died ends with its lease.
func (o *childOpener) open(ctx context.Context, id string) (bool, error) {
	if o.idle() {
		return false, nil
	}

	wait, cancel := context.WithTimeout(ctx, cmp.Or(o.clock.Release, model.ClaimLease+releaseTimeout))
	defer cancel()

	for {
		opened, err := o.try(ctx, id)
		if !claimHeld(err) {
			return opened, err
		}

		if proc.Sleep(wait, cmp.Or(o.clock.Poll, tickInterval)) != nil {
			return false, cmp.Or(stopError(ctx), err)
		}
	}
}

// claimHeld reports whether err is the refusal of a claim that another run holds.
func claimHeld(err error) bool {
	var refused *claim.Error

	return errors.As(err, &refused) && refused.Code == claim.CodeHeld
}

// errRunOver stops an open for a run that has ended itself.
var errRunOver = errors.New("the run that opens the child has ended")

// try is one try of open. The first look needs no lock, so a wait that reads a child that stays ended does not hold probe.lock.
func (o *childOpener) try(ctx context.Context, id string) (opened bool, err error) {
	if _, takes, err := o.look(id); err != nil || !takes {
		return false, err
	}

	err = o.client.underProbe(func() error {
		opened, err = o.openHeld(ctx, id)

		return err
	})
	if errors.Is(err, errRunOver) {
		<-ctx.Done()

		return false, stopError(ctx)
	}

	return opened && err == nil, err
}

// look reads the child, and reports whether the resumed run opens it again.
func (o *childOpener) look(id string) (dbos.WorkflowStatus, bool, error) {
	row, err := o.client.row(id)
	if err != nil {
		return row, false, err
	}

	takes, err := o.takesBack(row)

	return row, takes, err
}

// openHeld opens the child again while probe.lock is held. The lock keeps a cancel of the tree out, so no child opens under a canceled run.
// The stamp comes first: a stop after it leaves the completion time of the child, and the replay goes on from there.
func (o *childOpener) openHeld(ctx context.Context, id string) (bool, error) {
	if err := o.requireOpenRun(); err != nil {
		return false, err
	}

	row, takes, err := o.look(id)
	if err != nil || !takes {
		return false, err
	}

	if err := o.dropDead(ctx, row); err != nil {
		return false, err
	}

	opts, err := o.write(row)
	if err != nil {
		return false, err
	}

	return true, o.client.reopenClaimed(ctx, row, opts...)
}

// requireOpenRun returns errRunOver when the resumed run has ended.
func (o *childOpener) requireOpenRun() error {
	self, err := o.client.row(o.note.Run)
	if err == nil && (run{Status: self}).terminal() {
		return errRunOver
	}

	return err
}

// dropDead gives back the claim that an open of this run took before the engine stopped. The child did not start, so nothing else gives it back.
func (o *childOpener) dropDead(ctx context.Context, row dbos.WorkflowStatus) error {
	stamp, err := openedStampOf(row)
	if err != nil || !stamp.stopped(o.note.Run, row) {
		return err
	}

	saved, err := savedOwner(o.client.dir, row.ID)
	if err != nil {
		return err
	}

	in, err := run{Status: row}.input()
	if err != nil {
		return err
	}

	return o.client.dropClaim(ctx, in.Project, in.Item, row.ID, saved)
}

// filesOf reads the files that the child is pinned to.
func filesOf(row dbos.WorkflowStatus) ([]workflow.PinnedFile, error) {
	in, err := run{Status: row}.input()
	if err != nil {
		return nil, err
	}

	return pinOf(row, in)
}

// write puts the stamp, and the files of the run when the child has others, on the child. It returns the options of the rewind.
func (o *childOpener) write(row dbos.WorkflowStatus) ([]dbos.RewindWorkflowOption, error) {
	repin, move, err := o.moves(row)
	if err != nil {
		return nil, err
	}

	attributes := o.stamp(row.CompletedAt.UnixMilli(), move)
	if repin {
		attributes[pinAttribute] = o.files
	}

	if err := dbos.SetWorkflowAttributes(o.client.flow, row.ID, attributes, dbos.WithMergeAttributes()); err != nil {
		return nil, fmt.Errorf("stamp the run %s: %w", row.ID, err)
	}

	return o.restamp(move), nil
}

// moves reports whether the child gets other files, and whether the open is a move: it gets other files or this build, a move canceled it, or its stamp is the one of a move that stopped before its rewind.
func (o *childOpener) moves(row dbos.WorkflowStatus) (repin, move bool, err error) {
	have, err := filesOf(row)
	last, stampErr := openedStampOf(row)

	if err := errors.Join(err, stampErr); err != nil {
		return false, false, err
	}

	repin = !slices.Equal(have, o.files)
	canceled := stateOf(row.Status) == runCancelled && o.note.Moved[row.ID] > 0
	again := last.Move && last.stopped(o.note.Run, row)

	return repin, repin || canceled || again || row.ApplicationVersion != o.client.version, nil
}

// restamp returns the option that puts a child that moves on this build.
func (o *childOpener) restamp(move bool) []dbos.RewindWorkflowOption {
	if !move {
		return nil
	}

	return []dbos.RewindWorkflowOption{dbos.WithRewindApplicationVersion(o.client.version)}
}

// openEnded opens each run of looks again that ended and that the resumed run takes back, and marks it as open.
func (o *childOpener) openEnded(ctx context.Context, looks []look) error {
	if o.idle() {
		return nil
	}

	for i, one := range looks {
		if one.open || one.out.OK || !o.started[one.ref.Run] {
			continue
		}

		opened, err := o.open(ctx, one.ref.Run)
		if err != nil {
			return fmt.Errorf("open the run of item %s again: %w", one.ref.Item, err)
		}

		if opened {
			looks[i].open, looks[i].canceled = true, false
		}
	}

	return nil
}

// owns reports whether the run, or a run that it was forked from, started the child.
func (e *Engine) owns(id string, child dbos.WorkflowStatus) (bool, error) {
	line, err := forkLine(e.store(), id)

	return slices.Contains(line, child.ParentWorkflowID), err
}

// forkLine lists the run and each run that it was forked from, the newest first. It ends at a run that the store does not hold.
func forkLine(store storeView, id string) ([]string, error) {
	var line []string

	for id != "" {
		rows, err := store.List(dbos.WithFilterWorkflowIDs(id))
		if err != nil {
			return nil, fmt.Errorf("read the run %s: %w", id, err)
		}

		line, id = append(line, id), ""
		if len(rows) > 0 {
			id = rows[0].ForkedFrom
		}
	}

	return line, nil
}

// addClaimWait names the item whose claim an open run waits for. The run stamped the ended child in this resume, so only the claim keeps the child from its rewind.
func (c *Client) addClaimWait(row dbos.WorkflowStatus, progress *RunProgress) error {
	if (run{Status: row}).terminal() {
		return nil
	}

	note, err := resumeNoteOf(row)
	if err != nil || note.Number == 0 {
		return err
	}

	children, err := c.childrenOfLine(row.ID, c.store().List)
	if err != nil {
		return err
	}

	progress.ClaimWait, err = note.waitsFor(children)

	return err
}

// childrenOfLine reads with read the item runs that the run, or a run that it was forked from, started.
func (c *Client) childrenOfLine(id string, read func(...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error)) ([]dbos.WorkflowStatus, error) {
	line, err := forkLine(c.store(), id)
	if err != nil {
		return nil, err
	}

	children, err := read(dbos.WithFilterParentWorkflowID(line...), dbos.WithFilterName(itemName))
	if err != nil {
		return nil, fmt.Errorf("read the children of %s: %w", id, err)
	}

	return children, nil
}

// waitsFor returns the item of the ended child that this resume stamped and did not open yet, or "" when there is none.
func (n resumeNote) waitsFor(children []dbos.WorkflowStatus) (string, error) {
	for _, child := range children {
		stamp, err := openedStampOf(child)
		if err != nil {
			return "", err
		}

		if stamp.Number == n.Number && stamp.stopped(n.Run, child) && (run{Status: child}).terminal() {
			item, _ := itemOfRun(child.ID)

			return item, nil
		}
	}

	return "", nil
}

// readAndOpen reads the runs, and opens each ended child again that the resumed run takes back.
func (e *Engine) readAndOpen(ctx context.Context, children *childOpener, refs []spawnedRun) ([]look, error) {
	looks, err := e.readRuns(refs)
	if err != nil {
		return nil, err
	}

	return looks, children.openEnded(ctx, looks)
}

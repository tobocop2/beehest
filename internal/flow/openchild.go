package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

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
type openedStamp struct {
	Run    string `json:"run"`
	Number int    `json:"number"`
	Ended  int64  `json:"ended,omitempty"`
}

// stopped reports whether the open that the run stamped on the child stopped before its rewind: the child still has the completion time of the stamp.
func (s openedStamp) stopped(id string, row dbos.WorkflowStatus) bool {
	return s.Run == id && s.Ended == row.CompletedAt.UnixMilli()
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

	note, err := resumeNoteOf(row)
	if err != nil {
		return err
	}

	var moved []string
	if move {
		moved, err = c.canceledOf(slices.Sorted(maps.Values(last)))
	}

	if err != nil {
		return err
	}

	note = note.next(id, slices.Collect(maps.Keys(raised(steps))), moved)
	if err := dbos.SetWorkflowAttributes(c.flow, id, map[string]any{resumeAttribute: note}, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("note the resume of run %s: %w", id, err)
	}

	return nil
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

// stamp is the stamp of the resume on a child whose end is ended.
func (o *childOpener) stamp(ended int64) map[string]any {
	return map[string]any{openedAttribute: openedStamp{Run: o.note.Run, Number: o.note.Number, Ended: ended}}
}

// startOptions returns the start option that stamps a child of a resumed run. The store ignores it for a child that it holds already.
func (o *childOpener) startOptions() []dbos.WorkflowOption {
	if o.note.Number == 0 {
		return nil
	}

	return []dbos.WorkflowOption{dbos.WithWorkflowAttributes(o.stamp(0))}
}

// canceledIn returns the number of the last resume that found the child canceled by a raise or by a move, or 0.
func (n resumeNote) canceledIn(id string) int { return max(n.Raised[id], n.Moved[id]) }

// takesBack reports whether the resumed run opens the child again: the child failed, or a raise or a move canceled it, and this resume did not open it yet.
// A stamped end that the child still has is an open that stopped before its rewind, in this resume or in an earlier one, and the run does that open again.
func (o *childOpener) takesBack(row dbos.WorkflowStatus) (bool, error) {
	state := stateOf(row.Status)
	if o == nil || o.note.Number == 0 || (state != runFailed && state != runCancelled) {
		return false, nil
	}

	var stamp openedStamp
	if _, err := decodeAttribute(row, openedAttribute, &stamp); err != nil {
		return false, fmt.Errorf("read the stamp of run %s: %w", row.ID, err)
	}

	if !stamp.stopped(o.note.Run, row) && !o.isDue(state, row.ID, stamp) {
		return false, nil
	}

	replaced, err := o.replaced(row)

	return !replaced, err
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

// replaced reports whether a gather of this run, or of the run that started the child, started a later attempt of the item.
func (o *childOpener) replaced(row dbos.WorkflowStatus) (bool, error) {
	item, _ := itemOfRun(row.ID)
	own, _ := attemptOf(row.ID, runPrefix+item+attemptMarker)

	attempts, err := attemptsOf(o.client.store(), item)
	if err != nil {
		return false, fmt.Errorf("list the runs of item %s: %w", item, err)
	}

	return slices.ContainsFunc(attempts, func(one run) bool {
		return one.Attempt > own && (one.Status.ParentWorkflowID == row.ParentWorkflowID || one.Status.ParentWorkflowID == o.note.Run)
	}), nil
}

// open opens the child again when the resumed run takes its end back, and reports whether it did. It waits while another run holds the claim of the item, without probe.lock:
// a canceled run gives its claim back at a tick, and the claim of an engine that died ends with its lease.
func (o *childOpener) open(ctx context.Context, id string) (bool, error) {
	if o == nil || o.note.Number == 0 {
		return false, nil
	}

	limit := time.NewTimer(cmp.Or(o.clock.Release, model.ClaimLease+releaseTimeout))
	defer limit.Stop()

	for {
		opened, err := o.try(ctx, id)

		var held *claim.Error
		if err == nil || !errors.As(err, &held) || held.Code != claim.CodeHeld {
			return opened, err
		}

		select {
		case <-limit.C:
			return false, err
		default:
		}

		if err := proc.Sleep(ctx, cmp.Or(o.clock.Poll, tickInterval)); err != nil {
			return false, err
		}
	}
}

// try is one try of open. The first look needs no lock, so a wait that reads a child that stays ended does not hold probe.lock.
func (o *childOpener) try(ctx context.Context, id string) (opened bool, err error) {
	row, err := o.client.row(id)
	if err != nil {
		return false, err
	}

	if opened, err = o.takesBack(row); err != nil || !opened {
		return false, err
	}

	canceled := false

	// probe.lock keeps a cancel of the tree out, so no child opens under a canceled run.
	err = o.client.underProbe(func() error {
		self, selfErr := o.client.row(o.note.Run)
		if canceled = selfErr == nil && (run{Status: self}).terminal(); canceled || selfErr != nil {
			return selfErr
		}

		opened, err = o.openHeld(id)

		return err
	})
	if canceled {
		<-ctx.Done()

		return false, stopError(ctx)
	}

	return opened && err == nil, err
}

// openHeld opens the child again while probe.lock is held. The stamp comes first: a stop after it leaves the completion time of the child, and the replay goes on from there.
func (o *childOpener) openHeld(id string) (bool, error) {
	row, err := o.client.row(id)
	if err != nil {
		return false, err
	}

	takes, err := o.takesBack(row)
	if err != nil || !takes {
		return false, err
	}

	if err := o.dropDead(row); err != nil {
		return false, err
	}

	moved, err := o.write(row)
	if err != nil {
		return false, err
	}

	var opts []dbos.RewindWorkflowOption
	if moved {
		opts = append(opts, dbos.WithRewindApplicationVersion(o.client.version))
	}

	return true, o.client.reopenClaimed(row, opts...)
}

// dropDead gives back the claim that an open of this run took before the engine stopped. The child did not start, so nothing else gives it back.
func (o *childOpener) dropDead(row dbos.WorkflowStatus) error {
	var stamp openedStamp
	if _, err := decodeAttribute(row, openedAttribute, &stamp); err != nil || !stamp.stopped(o.note.Run, row) {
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

	return o.client.dropClaim(in.Project, in.Item, row.ID, saved)
}

// write puts the stamp, and the files of the run when the child has others, on the child. It reports whether the child moves: to other files, to this build, or after a move canceled it.
func (o *childOpener) write(row dbos.WorkflowStatus) (moved bool, err error) {
	in, err := run{Status: row}.input()
	if err != nil {
		return false, err
	}

	have, err := pinOf(row, in)
	if err != nil {
		return false, err
	}

	attributes, repin := o.stamp(row.CompletedAt.UnixMilli()), !slices.Equal(have, o.files)
	if repin {
		attributes[pinAttribute] = o.files
	}

	if err := dbos.SetWorkflowAttributes(o.client.flow, row.ID, attributes, dbos.WithMergeAttributes()); err != nil {
		return false, fmt.Errorf("stamp the run %s: %w", row.ID, err)
	}

	return repin || row.ApplicationVersion != o.client.version || (stateOf(row.Status) == runCancelled && o.note.Moved[row.ID] > 0), nil
}

// openEnded opens each run of looks again that ended and that the resumed run takes back, and marks it as open.
func (o *childOpener) openEnded(ctx context.Context, looks []look) error {
	if o == nil {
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
	for id != "" {
		if child.ParentWorkflowID == id {
			return true, nil
		}

		origin, err := e.originOf(id)
		if err != nil {
			return false, err
		}

		id = origin
	}

	return false, nil
}

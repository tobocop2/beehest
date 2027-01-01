package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	trackerstore "github.com/tobocop2/beehest/internal/store"
)

// reopen puts a failed run back in the queue at its first failed step, or at its release when no step failed. The steps before it keep their results.
// A phase that ended with no result stays as it ended: the run starts its call again as a new phase.
func (c *Client) reopen(id string, opts ...dbos.RewindWorkflowOption) error {
	steps, err := dbos.GetWorkflowSteps(c.flow, id, dbos.WithStepsLoadOutput(true)) // the output of the gather step names the runs that its raise canceled
	if err != nil {
		return fmt.Errorf("read the steps of %s: %w", id, err)
	}

	last, err := c.lastAttempts(id, steps)
	if err != nil {
		return err
	}

	from, err := c.firstStep(id, steps, last, opts...)
	if err != nil {
		return err
	}

	if err := c.reopenCutGates(steps, opts...); err != nil {
		return err
	}

	return c.noteAndRewind(id, steps, last, min(from, gateCut(steps, len(steps))), opts...)
}

// firstStep returns the step that the resumed run starts again at, ahead of the cut of its gates.
func (c *Client) firstStep(id string, steps []dbos.StepInfo, last map[string]string, opts ...dbos.RewindWorkflowOption) (int, error) {
	from, err := c.failedStep(id, steps, last, raised(steps), opts...)
	if err != nil {
		return 0, err
	}

	return c.keepAgents(id, steps, min(from, openStart(steps), firstGap(steps), releaseStart(steps, len(steps))))
}

// noteAndRewind writes the note of the resume on the run and rewinds the run to the step from. The note comes first, so a run that starts again always reads it.
func (c *Client) noteAndRewind(id string, steps []dbos.StepInfo, last map[string]string, from int, opts ...dbos.RewindWorkflowOption) error {
	if err := c.noteResume(id, steps, last, len(opts) > 0); err != nil {
		return err
	}

	return c.rewind(id, from, opts...)
}

// releaseStart returns the step that removes the worktree, the first step of the release of an item, or limit when there is none.
// A resume takes a claim of its own. A replay of the recorded release would free only the claim of the attempt before it, and a changed file could make no new step after it.
// When the undos and finish recorded no step, the mark of the failed main right before that place is the start: a changed file whose main no longer fails makes no such mark.
func releaseStart(steps []dbos.StepInfo, limit int) int {
	at := releaseIndex(steps)
	if at < 0 {
		at = len(steps)
	}

	switch {
	case at > 0 && steps[at-1].StepName == mainFailedStep:
		return steps[at-1].StepID
	case at == len(steps):
		return limit
	}

	return steps[at].StepID
}

// releaseIndex returns the place in steps of the step that removes the worktree, or -1 when the run began no release. A place is not a step id: a refused step leaves ids with no record.
func releaseIndex(steps []dbos.StepInfo) int {
	return slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == treeStepName })
}

// idsOfRefusedStep is the number of step ids in a row with no record that a refused step leaves: its own record and its failure record.
const idsOfRefusedStep = 2

// firstGap returns the first id of the first idsOfRefusedStep or more step ids in a row with no record, else the length of the history.
func firstGap(steps []dbos.StepInfo) int {
	next := 0

	for _, step := range steps {
		if step.StepID-next >= idsOfRefusedStep {
			return next
		}

		next = step.StepID + 1
	}

	return len(steps)
}

// openStart returns the first look at the caps or start mark after the last agent step, or the length of the history when there is none.
func openStart(steps []dbos.StepInfo) int {
	open := len(steps)

	for _, step := range steps {
		switch {
		case step.StepName == agentStepName:
			open = len(steps)
		case step.StepName == capLookStepName || startNumber(step.StepName) == 1:
			open = min(open, step.StepID)
		}
	}

	return open
}

// raised returns the ids of the runs that a gather step of the run canceled when its raise fired. It reads the record before the rewind drops the step.
// The store keeps the output of a step as JSON text; a step that failed or that holds no record adds nothing, and so do the deadline step and the
// deadline cancel step of a gather.
func raised(steps []dbos.StepInfo) map[string]bool {
	ids := map[string]bool{}

	for _, step := range steps {
		text, ok := step.Output.(string)
		if !ok || step.Error != nil || !isGatherStep(step.StepName) {
			continue
		}

		var done gathered
		if json.Unmarshal([]byte(text), &done) != nil {
			continue
		}

		for _, id := range done.Canceled {
			ids[id] = true
		}
	}

	return ids
}

// isGatherStep reports whether a step is a wait step of a gather call: gather:<label>#<n>, or the wait gather:<label>#<n>.<k> after a retry. The deadline step
// and the deadline cancel step recorded beside it are no wait.
func isGatherStep(name string) bool {
	kind, _ := kindOfStep(name)

	return kind == gatherKind && !strings.HasSuffix(name, deadlineSuffix) && !strings.HasSuffix(name, cancelSuffix)
}

// lastAttempts returns the last run of each item that the run started, by item. A resume reopens no attempt that gather replaced with a later one, so none runs beside it.
// The rows of the store name each child: a rewind drops steps and no rows. The steps add an item run that another run started first.
func (c *Client) lastAttempts(id string, steps []dbos.StepInfo) (map[string]string, error) {
	rows, err := c.store().Exact(dbos.WithFilterParentWorkflowID(id), dbos.WithFilterName(itemName))
	if err != nil {
		return nil, fmt.Errorf("read the children of %s: %w", id, err)
	}

	last := map[string]string{}

	for _, row := range rows {
		keepLast(last, row.ID)
	}

	for _, step := range steps {
		keepLast(last, step.ChildWorkflowID)
	}

	return last, nil
}

// keepLast puts an item run in last when its attempt is later than the one that last holds for the item. Any other id changes nothing.
func keepLast(last map[string]string, id string) {
	item, ok := itemOfRun(id)
	if !ok {
		return
	}

	prefix := runPrefix + item + attemptMarker
	attempt, _ := attemptOf(id, prefix)

	if kept, found := attemptOf(last[item], prefix); !found || attempt > kept {
		last[item] = id
	}
}

// failedStep returns the first step that failed, that took no message before its time ended, or that started a child that ended without success or that has another end than the run recorded (see movedOn).
// The steps of a job or of an empty wait that the run is past count for none of these (see pastSteps), and neither does a failed item run whose end the run never took (see wentOnWithout).
// A run with no such step replays from the end of its history. Any other take that ended with no message runs again, so a resumed wait can get its answer.
// It reopens every such child that is no item run. The run opens its item runs again itself, where it starts them (see childOpener).
// last holds the last run of each item (lastAttempts). A refusal names the run and the step of the child. The children of earlier steps are already reopened when a later child refuses.
func (c *Client) failedStep(id string, steps []dbos.StepInfo, last map[string]string, canceled map[string]bool, opts ...dbos.RewindWorkflowOption) (int, error) {
	first, past := len(steps), pastSteps(steps)

	for i, step := range steps {
		if past[step.StepID] {
			continue
		}

		child, err := c.childFailed(steps[i:], last, canceled, opts...)
		if err != nil {
			return 0, fmt.Errorf("reopen step %d (%s) of %s: %w", step.StepID, step.StepName, id, err)
		}

		if !child && step.Error == nil && !tookNothing(step) {
			continue
		}

		first = min(first, resumePoint(steps, i, child))
	}

	return first, nil
}

// childFailed reopens the child that the first of steps started, and reports whether the run has to start again at that step for it (see failedStep).
func (c *Client) childFailed(steps []dbos.StepInfo, last map[string]string, canceled map[string]bool, opts ...dbos.RewindWorkflowOption) (bool, error) {
	later := steps[1:]

	failed, err := c.reopenChild(reopenable(steps[0], last, later), steps, canceled, opts...)
	if item, isItem := itemOfRun(steps[0].ChildWorkflowID); isItem && wentOnWithout(workOf(later), item) {
		return false, err
	}

	return failed, err
}

// reopenable returns the child of the step that a resume may reopen. An attempt that a later attempt of its item replaced gives none.
// A holder of a take that timed out gives none: its cancel was the end of the wait, and the run took no lease. later holds the steps after the step.
func reopenable(step dbos.StepInfo, last map[string]string, later []dbos.StepInfo) string {
	item, isItem := itemOfRun(step.ChildWorkflowID)
	if (isItem && last[item] != step.ChildWorkflowID) || (step.ChildWorkflowID != "" && leaseDropped(later)) {
		return ""
	}

	return step.ChildWorkflowID
}

// itemOfRun returns the item of an item run id. ok is false for an id that runID did not make, such as the id of a phase.
func itemOfRun(id string) (item string, ok bool) {
	rest, found := strings.CutPrefix(id, runPrefix)
	at := strings.LastIndex(rest, attemptMarker)

	if !found || at < 0 {
		return "", false
	}

	_, ok = attemptOf(rest[at:], attemptMarker)

	return rest[:at], ok
}

// rewindPoint returns the step that a rewind goes back to: the deadline step of the wait
// of a take from the inbox that failed or took nothing, or of a failed read of comments, else the begin step of the failed step when it has one (rerunpark.go), else the failed step.
func rewindPoint(steps []dbos.StepInfo, failed dbos.StepInfo) int {
	switch failed.StepName {
	case takeStep:
		return waitStart(steps, failed.StepID)
	case waitPollStep:
		return pollStart(steps, failed.StepID)
	default:
		return beginOf(steps, failed)
	}
}

// tookNothing reports whether a step is a take from the inbox that ended with no message.
func tookNothing(step dbos.StepInfo) bool {
	text, isText := step.Output.(string)

	var taken takenMessage

	return isText && step.StepName == takeStep && json.Unmarshal([]byte(text), &taken) == nil && taken.TimedOut
}

// waitStart returns the deadline step of the wait that the take at step failed belongs to, so a resumed wait records a fresh deadline.
// Only takes may lie between the two; else the take keeps its own step.
func waitStart(steps []dbos.StepInfo, failed int) int {
	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepID == failed }) - 1
	for at >= 0 && steps[at].StepName == takeStep {
		at--
	}

	if at >= 0 && steps[at].StepName == deadlineStep {
		return steps[at].StepID
	}

	return failed
}

// setEventStep is the name that DBOS gives to the recorded write of an event.
const setEventStep = "DBOS.setEvent"

// pollStart returns the deadline step of the wait that reads comments, when the read that failed at step belongs to a wait that counted nothing and sent no reminder.
// Only reads and their sleeps may lie between the two, and the ask event that follows the deadline: a later event shows a counted comment or a reminder, and keeps its reads.
// Else the read keeps its own step.
func pollStart(steps []dbos.StepInfo, failed int) int {
	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepID == failed }) - 1
	for at >= 0 && (steps[at].StepName == waitPollStep || steps[at].StepName == sleepStep) {
		at--
	}

	if at >= 1 && steps[at].StepName == setEventStep && steps[at-1].StepName == deadlineStep {
		at--
	}

	if at >= 0 && steps[at].StepName == deadlineStep {
		return steps[at].StepID
	}

	return failed
}

// reopenChild reopens the child workflow of a step when it failed, or when it is an item run that the raise of a gather canceled, and reports whether the run goes back to the step.
// The run also goes back for a child that it left as it is, when since, the steps from the start of the child on, holds an old end of it.
// It leaves a phase as it ended, and the run goes back to the step of a phase with no result to start a new one.
// An empty id is a step with no child.
func (c *Client) reopenChild(id string, since []dbos.StepInfo, canceled map[string]bool, opts ...dbos.RewindWorkflowOption) (bool, error) {
	if id == "" {
		return false, nil
	}

	row, err := c.row(id)
	if err != nil {
		return false, err
	}

	if row.Name == phaseName {
		return phaseOver(row), nil
	}

	reopens, err := c.reopenRow(row, canceled, opts...)

	return reopens || (err == nil && c.movedOn(row, since)), err
}

// movedOn reports whether the run recorded an end of the child that is no longer its end. A resume writes the children first and the run last, so a resume that stopped between two writes leaves such a record.
// A child that is open again counts only on this build: no engine runs it on another one, and the run would wait for it for ever.
func (c *Client) movedOn(row dbos.WorkflowStatus, since []dbos.StepInfo) bool {
	child := run{Status: row}
	if !child.terminal() && row.ApplicationVersion != c.version {
		return false
	}

	return queuedHolder(row) || slices.ContainsFunc(since, func(step dbos.StepInfo) bool { return holdsOldEnd(step, row) })
}

// queuedHolder reports whether the row is the holder of a lease that waits in the queue, so the run that took the lease no longer holds it.
func queuedHolder(row dbos.WorkflowStatus) bool {
	return row.Name == leaseHoldName && row.Status == dbos.WorkflowStatusEnqueued
}

// holdsOldEnd reports whether the step recorded a refusal or a failure of the child that is not how the child is now. The caller found that the child holds no failure and no refusal.
func holdsOldEnd(step dbos.StepInfo, row dbos.WorkflowStatus) bool {
	if step.ChildWorkflowID == row.ID {
		row.Output = step.Output

		return endedOnRefusal(row)
	}

	item, isItem := itemOfRun(row.ID)

	return isItem && slices.ContainsFunc(outcomesOf(step), func(one childOutcome) bool { return one.Item == item && isOldFailure(one, row) })
}

// isOldFailure reports whether the outcome is a failure that the run of the item no longer has. A wait that gave up on an open run recorded no end.
// A canceled run keeps the failure that it had before the cancel, and a wait that canceled the run at its deadline recorded the deadline.
func isOldFailure(one childOutcome, row dbos.WorkflowStatus) bool {
	if one.OK || one.Open {
		return false
	}

	return stateOf(row.Status) != runCancelled || (!hasClosedMark(row) && one.Error != deadlineError && one.Error != endedAs+string(row.Status))
}

// reopenRow reopens a child that is no phase, and reports whether it did. An item run stays as it ended, and the report says whether the run opens it again.
// A parent that raised after a gather canceled its open children, so a resumed parent opens them again with the failed one.
// A child that a user canceled by hand is not in canceled and stays canceled.
// In a move to this build (opts holds the restamp) every canceled item run counts: the cancel of the move reached it.
// A merge and a command job that was refused goes back through leaveForRun, so it holds no place before its run does.
func (c *Client) reopenRow(row dbos.WorkflowStatus, canceled map[string]bool, opts ...dbos.RewindWorkflowOption) (reopens bool, err error) {
	reopens = reopensOnResume(row, canceled, len(opts) > 0)
	if !reopens && waitsForItsRun(row) && stateOf(row.Status) != runCancelled {
		return c.leaveForRun(row, opts...)
	}

	if !reopens {
		reopens, err = c.refusedRun(row)
	}

	if !reopens || err != nil || row.Name == itemName {
		return reopens && err == nil, err
	}

	return true, c.reopen(row.ID, opts...)
}

// refusedRun reports whether the row is an exclusive run or a host job that ended with a refusal that a person can repair (see endedOnRefusal), so a resume runs it again.
// A gate that gave a verdict holds no failure and keeps its result.
func (c *Client) refusedRun(row dbos.WorkflowStatus) (bool, error) {
	if (row.Name != exclusiveName && row.Name != hostJobName) || stateOf(row.Status) != runDone {
		return false, nil
	}

	rows, err := c.store().Exact(dbos.WithFilterWorkflowIDs(row.ID), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return false, fmt.Errorf("read the result of %s: %w", row.ID, err)
	}

	return slices.ContainsFunc(rows, endedOnRefusal), nil
}

// endedOnRefusal reports whether the recorded failure of the row is one of three refusals: a job that did not run because the program of a canceled job still ran,
// a merge or a command job that did not run because its run had lost the claim, or a gate whose folder was not the commit to judge and that dropped no red result.
// A row whose record cannot be read holds none.
func endedOnRefusal(row dbos.WorkflowStatus) bool {
	var out ExclusiveOutput

	if json.Unmarshal([]byte(fmt.Sprint(row.Output)), &out) != nil {
		return false
	}

	failure := out.Failure.err(productionKnown())
	_, judges := gateInputOf(row.Input)

	return errors.Is(failure, errProgramRuns) || errors.Is(failure, errClaimLost) || judges && droppedNoRed(failure)
}

// reopensOnResume reports whether a resume of the parent reopens the child: a failed child, a holder of a lease that a cancel ended, and an item run that a gather raise or a move canceled.
func reopensOnResume(row dbos.WorkflowStatus, canceled map[string]bool, move bool) bool {
	switch state := stateOf(row.Status); {
	case state == runFailed:
		return true
	case state != runCancelled:
		return false
	case row.Name == leaseHoldName, row.Name == laneStartName:
		return true
	}

	return row.Name == itemName && (canceled[row.ID] || move)
}

// leaseCut reports whether the run lost a lease that it still needs: the holder of one of its takes ended in error, was canceled or waits in the queue again, and the take had not timed out.
// A resume of a canceled run then goes back to the take, as a resume of a failed run does, so the run waits for the lease again before its next step.
func (c *Client) leaseCut(id string) (bool, error) {
	steps, err := dbos.GetWorkflowSteps(c.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return false, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	for i, step := range steps {
		if lost, err := c.holderLost(step, steps[i+1:]); lost || err != nil {
			return lost, err
		}
	}

	return false, nil
}

// holderLost reports whether the child of the step is a holder that ended in error, was canceled or waits in the queue again, for a take that did not time out. later holds the steps after the step.
func (c *Client) holderLost(step dbos.StepInfo, later []dbos.StepInfo) (bool, error) {
	if step.ChildWorkflowID == "" || leaseDropped(later) {
		return false, nil
	}

	row, err := c.row(step.ChildWorkflowID)
	if err != nil {
		return false, err
	}

	state := stateOf(row.Status)

	return row.Name == leaseHoldName && (state == runFailed || state == runCancelled || c.movedOn(row, nil)), nil
}

// leaseDropped reports whether the take that queued its holder just before the given steps timed out. A take records its deadline step and then its wait step
// right after the holder, both named for the take step, and a wait that recorded false is a timeout. A take that is still waiting has no wait step yet.
func leaseDropped(after []dbos.StepInfo) bool {
	const deadlineAt, waitAt = 0, 1

	if len(after) <= waitAt {
		return false
	}

	take, marked := strings.CutSuffix(after[deadlineAt].StepName, leaseDeadlineMark)
	if kind, _ := kindOfStep(take); !marked || kind != leaseTakeKind {
		return false
	}

	wait := after[waitAt]

	return wait.StepName == take+leaseWaitMark && fmt.Sprint(wait.Output) == "false"
}

// reopenClaimed reopens a failed or canceled child with a fresh claim, as Resume does for the run it reopens: the child replays its recorded claim step, whose claim was released.
// The claim goes back when the child does not reopen.
func (c *Client) reopenClaimed(ctx context.Context, row dbos.WorkflowStatus, opts ...dbos.RewindWorkflowOption) error {
	child := run{Status: row}

	in, err := child.input()
	if err != nil {
		return err
	}

	// Every run that a step started is a child, at depth 1 or more. A child that an older build started records no depth and ran at depth 1.
	return c.underClaim(ctx, in.Item, child, func() error { return c.reopenAgain(row, itemsQueueOf(max(in.Depth, 1)), opts...) })
}

// reopenAgain puts one item run back to work. DBOS resumes a canceled run, on queue, the items queue of its depth, so that the parent can start it again by the same id, and rewinds a failed one.
// A move to this build (opts holds the restamp) rewinds a canceled run too, because only a rewind restamps a run.
// A canceled run that was given up before its cancel then rewinds like a failed one: only a rewind reopens its failed jobs.
func (c *Client) reopenAgain(row dbos.WorkflowStatus, queue string, opts ...dbos.RewindWorkflowOption) error {
	if row.Status != dbos.WorkflowStatusCancelled {
		return c.reopen(row.ID, opts...)
	}

	if err := c.reopenCanceledPhases(row.ID, opts...); err != nil {
		return err
	}

	if len(opts) > 0 {
		// A row canceled by an older library holds no queue name, so the rewind names the items queue itself.
		return c.reopen(row.ID, append([]dbos.RewindWorkflowOption{dbos.WithRewindQueue(queue)}, opts...)...)
	}

	if (run{Status: row}).pastRecoveries() {
		return c.reopen(row.ID)
	}

	return c.resumeCanceled(row.ID, queue)
}

// resumeCanceled resumes a canceled run on queue. When queue is empty, the run goes back to the queue of its row, or to the internal queue of DBOS when the row holds none. A run that lost a lease goes back to its take by a rewind instead: a plain resume would run its next step with no lease.
func (c *Client) resumeCanceled(id, queue string) error {
	cut, err := c.leaseCut(id)
	if err != nil {
		return err
	}

	if cut {
		return c.reopen(id)
	}

	at, found, err := c.canceledPhaseStep(id)
	if err != nil {
		return err
	}

	if found {
		return c.rewindOnQueue(id, queue, at)
	}

	return c.replayCanceled(id, queue)
}

// replayCanceled puts a canceled run that waited for no phase back to work on queue: it replays its recorded steps and goes on after the last one.
func (c *Client) replayCanceled(id, queue string) error {
	closed, err := c.holdsClosedMark(id)
	if err != nil {
		return err
	}

	if closed {
		return c.replayClosed(id, queue)
	}

	return c.resumeOnQueue(id, queue)
}

// canceledPhaseStep returns the first step of the run whose phase was canceled, that canceled the gates of the run for a lost claim, or that recorded the
// refusal of a job that the run is not past (see pastSteps). A plain resume would read that record as the result, or end the run as lost again, so the run goes back to the step.
func (c *Client) canceledPhaseStep(id string) (at int, found bool, err error) {
	steps, err := dbos.GetWorkflowSteps(c.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return 0, false, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	past := pastSteps(steps)

	for _, step := range steps {
		if past[step.StepID] {
			continue
		}

		if canceled, err := c.canceledStep(step); err != nil || canceled {
			return step.StepID, err == nil, err
		}
	}

	return 0, false, nil
}

// canceledStep reports whether the step is a phase that was canceled, the cancel of the gates of the run, a failed wait for the earlier program of a job, or a
// recorded refusal of a child. The resume made the refused job ready again (reopenCanceledPhase), so the run reads the result of its job again.
func (c *Client) canceledStep(step dbos.StepInfo) (bool, error) {
	switch {
	case step.StepName == gateCutStepName, step.StepName == jobStopStepName && step.Error != nil:
		return true, nil
	case step.ChildWorkflowID == "":
		return false, nil
	}

	row, err := c.row(step.ChildWorkflowID)
	if err != nil || row.Name == phaseName {
		return err == nil && stateOf(row.Status) == runCancelled, err
	}

	return holdsOldEnd(step, row), nil
}

// resumeOnQueue resumes a canceled run on queue. When queue is empty, the run goes back to the queue of its row, or to the internal queue of DBOS when the row holds none.
func (c *Client) resumeOnQueue(id, queue string) error {
	var opts []dbos.ResumeWorkflowOption
	if queue != "" {
		opts = append(opts, dbos.WithResumeQueue(queue))
	}

	_, err := dbos.ResumeWorkflow[ItemResult](c.flow, id, opts...)

	return err
}

// holdsClosedMark reports whether the run holds the closed mark that its cancel wrote.
func (c *Client) holdsClosedMark(id string) (bool, error) {
	row, err := c.row(id)
	if err != nil {
		return false, err
	}

	return hasClosedMark(row), nil
}

// replayClosed puts a closed run back to work. The store holds it as failed and DBOS resumes only a canceled run, so it is rewound to its release, or past its last recorded step when it began none: it replays its work as the resume of a canceled run does, and releases the claim of the resume.
// The run goes to queue. When queue is empty, it goes where that resume sends it: the queue of its row, or the internal queue of DBOS. The rewind names no queue of the kind of the run.
func (c *Client) replayClosed(id, queue string) error {
	steps, err := dbos.GetWorkflowSteps(c.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return fmt.Errorf("read the steps of %s: %w", id, err)
	}

	from, err := c.keepAgents(id, steps, releaseStart(steps, stepsEnd(steps)))
	if err != nil {
		return err
	}

	return c.rewindOnQueue(id, queue, from)
}

// stepsEnd is the place after the last recorded step of a run.
func stepsEnd(steps []dbos.StepInfo) int {
	end := 0
	for _, step := range steps {
		end = max(end, step.StepID+1)
	}

	return end
}

// rewindOnQueue rewinds the run to the step from and puts it on queue. When queue is empty, the run goes back to the queue of its row, or to the internal queue of DBOS when the row holds none.
func (c *Client) rewindOnQueue(id, queue string, from int) error {
	row, err := c.row(id)
	if err != nil {
		return err
	}

	opts := []dbos.RewindWorkflowOption{dbos.WithRewindStartStep(uint(from))}
	if queue != "" {
		opts = append(opts, dbos.WithRewindQueue(queue))
	}

	return c.rewindRow(row, opts...)
}

// rewindTries is the number of times that a rewind runs when other writes of the run undo it.
const rewindTries = 10

// rewindRow rewinds the run in the store. Postgres undoes a rewind when another connection writes the row of the run meanwhile.
// A rewind that was undone runs again while the run is still as was, the row that the caller decided on. A rewind that fails because another process resumed the run says so.
func (c *Client) rewindRow(was dbos.WorkflowStatus, opts ...dbos.RewindWorkflowOption) error {
	var undone error

	for range rewindTries {
		if _, undone = dbos.RewindWorkflow[any](c.flow, was.ID, opts...); undone == nil {
			return nil
		}

		if err := c.endsRewind(was, undone); err != nil {
			return err
		}
	}

	return fmt.Errorf("another process keeps writing the run %s, so it did not resume. Wait until the other beehest command on the run ends, then resume the run again: %w", was.ID, undone)
}

// endsRewind is the error that ends the tries of a rewind that failed with err. It is nil when another write undid the rewind and the run is still as was.
func (c *Client) endsRewind(was dbos.WorkflowStatus, err error) error {
	changed := c.requireSameEnd(was)
	if errors.Is(changed, ErrWrongState) || trackerstore.IsConflict(err) {
		return changed
	}

	return err
}

// requireSameEnd refuses a run that is open, and one that another process resumed, finished, closed or ended again since was was read. DBOS writes the completion time only at the end of a run and clears it when the run goes on.
func (c *Client) requireSameEnd(was dbos.WorkflowStatus) error {
	_, err := c.sameEnd(was)

	return err
}

// sameEnd is requireSameEnd, and returns the run as the store holds it now.
func (c *Client) sameEnd(was dbos.WorkflowStatus) (dbos.WorkflowStatus, error) {
	if err := c.flow.Err(); err != nil {
		return was, fmt.Errorf("resume the run %s: %w", was.ID, err)
	}

	now, err := c.row(was.ID)
	if err != nil {
		return was, err
	}

	state := stateOf(now.Status)
	if state == runQueued || state == runRunning || now.Status != was.Status || !now.CompletedAt.Equal(was.CompletedAt) {
		return now, c.changedRun(now)
	}

	return now, nil
}

// changedRun is the refusal of a resume whose run another process changed. It names the state now and the command that works on it.
func (c *Client) changedRun(row dbos.WorkflowStatus) error {
	full, err := c.store().reread(row)
	if err != nil {
		return fmt.Errorf("read the run %s: %w", row.ID, err)
	}

	now := run{Status: closedRead(full)}

	// A run that another run started goes on with that run, so the command is the one for the run at the top.
	top, err := c.topRun(now)

	return errors.Join(fmt.Errorf("%w: another process changed %s during the resume, and it is now %s. %s", ErrWrongState, row.ID, settledState(now), changedStep(top, c.version)), err)
}

// topRun is the run that no other run started, above r. It is r itself for such a run, and an empty run when a row above r is not read.
func (c *Client) topRun(r run) (run, error) {
	var err error

	for r.Status.ParentWorkflowID != "" && err == nil {
		r.Status, err = c.row(r.Status.ParentWorkflowID)
	}

	return r, err
}

// reopenCanceledPhases puts back to work each gate, merge and build job of a canceled item that the cancel reached or that was refused, except a job that the item is past (see pastSteps).
// The item replays its steps, and a child that stays canceled would fail it again.
// A canceled phase stays as it is, because the item starts a new one.
// A refusal names the run and the step. The children of earlier steps are already reopened when a later child refuses.
func (c *Client) reopenCanceledPhases(id string, opts ...dbos.RewindWorkflowOption) error {
	steps, err := dbos.GetWorkflowSteps(c.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return fmt.Errorf("read the steps of %s: %w", id, err)
	}

	past := pastSteps(steps)

	for _, step := range steps {
		if step.ChildWorkflowID == "" || past[step.StepID] {
			continue
		}

		if err := c.reopenCanceledPhase(step.ChildWorkflowID, opts...); err != nil {
			return fmt.Errorf("reopen step %d (%s) of %s: %w", step.StepID, step.StepName, id, err)
		}
	}

	return nil
}

// reopenCanceledPhase puts one child back to work when it is a gate, a merge or a build job that was canceled or refused.
// A merge and a command job go back for their run, not to their queue, see leaveForRun.
func (c *Client) reopenCanceledPhase(id string, opts ...dbos.RewindWorkflowOption) error {
	child, err := c.row(id)
	if err != nil || (child.Name != exclusiveName && child.Name != hostJobName) {
		return err
	}

	if waitsForItsRun(child) {
		_, err := c.leaveForRun(child, opts...)

		return err
	}

	if again, err := c.cutOrRefused(child); err != nil || !again {
		return err
	}

	if err := c.reopenBuildJob(child, opts...); err != nil {
		return err
	}

	return c.reopen(id, opts...)
}

// cutOrRefused reports whether the row was canceled or ended on a refusal (see endedOnRefusal).
func (c *Client) cutOrRefused(row dbos.WorkflowStatus) (bool, error) {
	if stateOf(row.Status) == runCancelled {
		return true, nil
	}

	return c.refusedRun(row)
}

// reopenBuildJob puts the build job of a canceled gate back to work. A gate that runs on a build host waits for that job, so the job goes back first and the
// gate that replays finds it queued. A gate that a person held keeps its job canceled: the release of the gate reopens it.
func (c *Client) reopenBuildJob(phase dbos.WorkflowStatus, opts ...dbos.RewindWorkflowOption) error {
	if phase.Name != exclusiveName || gateStillHeld(phase) {
		return nil
	}

	return c.reopenCanceledPhases(phase.ID, opts...)
}

// waitsForItsRun reports whether the row is a merge or a command job. Its call waits for the claim of the run that queued it.
func waitsForItsRun(row dbos.WorkflowStatus) bool {
	var in ExclusiveInput

	text, ok := row.Input.(string)

	return ok && json.Unmarshal([]byte(text), &in) == nil && (in.Kind == kindMerge || in.Kind == kindCommand)
}

// leaveForRun makes a merge or command job that was canceled or refused (see endedOnRefusal) ready to run again and leaves it canceled, so it holds no place
// in a queue, and reports whether it did. It leaves any other job as it is. The run of the job reopens it
// when it waits for it (awaitHeld), and the run then has its item place and its claim. A job that took its place first would wait for a run that may wait for that place.
// The rewind drops the steps that the cancel failed. It queues the job on the queue that no engine serves, and the cancel follows. A resume that stopped
// between those two writes left the job queued there on the build of that resume, and its run would wait for it for ever: the next resume, or the next
// move to another build, cancels it and writes it again.
func (c *Client) leaveForRun(job dbos.WorkflowStatus, opts ...dbos.RewindWorkflowOption) (bool, error) {
	switch {
	case stateOf(job.Status) == runCancelled:
	case job.QueueName == heldQueueName && job.Status == dbos.WorkflowStatusEnqueued:
		if err := dbos.CancelWorkflow(c.flow, job.ID); err != nil {
			return false, err //nolint:wrapcheck // the caller names the step
		}
	default:
		if refused, err := c.refusedRun(job); err != nil || !refused {
			return false, err
		}
	}

	if err := c.reopen(job.ID, append(slices.Clone(opts), dbos.WithRewindQueue(heldQueueName))...); err != nil {
		return false, err
	}

	return true, dbos.CancelWorkflow(c.flow, job.ID) //nolint:wrapcheck // the caller names the step
}

// rewind drops the history of the run from one step on and queues the run again. A phase goes back to the queue of its kind, in the partition of its login.
// The rewind does not touch the inbox: a message whose take it drops is unread again, and an unread message stays.
func (c *Client) rewind(id string, from int, opts ...dbos.RewindWorkflowOption) error {
	row, err := c.row(id)
	if err != nil {
		return err
	}

	queued, err := rewindQueue(row)
	if err != nil {
		return err
	}

	// A rewind keeps the application version of the run. Only the caller that passed the pin check adds the option that restamps the run.
	return c.rewindRow(row, append(append(queued, dbos.WithRewindStartStep(uint(from))), opts...)...)
}

// rewindQueue names the queue that a rewound run goes back to. A phase goes to the queue of its kind, in the partition of its login.
// A run that spawn started goes back to the items queue it ran on, the queue of its depth: the parent starts it again by the same id.
func rewindQueue(row dbos.WorkflowStatus) ([]dbos.RewindWorkflowOption, error) {
	itemQueue, err := itemRewindQueue(row)
	if err != nil {
		return nil, err
	}

	if itemQueue != "" {
		return []dbos.RewindWorkflowOption{dbos.WithRewindQueue(itemQueue)}, nil
	}

	target := rewindTargetOf(row.Name)
	if target == nil {
		return nil, nil
	}

	queue, partition, err := target(row)
	if err != nil {
		return nil, err
	}

	return []dbos.RewindWorkflowOption{dbos.WithRewindQueue(queue), dbos.WithRewindQueuePartitionKey(partition)}, nil
}

// itemRewindQueue returns the items queue that a rewound item run goes back to, or "" for a row that is not an item run with a queue.
// A row canceled by an older library holds no queue name: the run goes back to the items queue of its depth.
func itemRewindQueue(row dbos.WorkflowStatus) (string, error) {
	switch {
	case row.Name != itemName:
		return "", nil
	case row.QueueName != "":
		return row.QueueName, nil
	case row.Status != dbos.WorkflowStatusCancelled:
		return "", nil
	}

	in, err := run{Status: row}.input()

	return itemsQueueOf(in.Depth), err
}

// rewindTargetOf returns the function that reads the queue and the partition of a rewound run of the named workflow, or nil for a workflow that has no queue of its own to go back to.
func rewindTargetOf(name string) func(dbos.WorkflowStatus) (string, string, error) {
	switch name {
	case phaseName:
		return phaseRewindTarget
	case exclusiveName, hostJobName:
		return gateRewindTarget
	case leaseHoldName:
		return leaseRewindTarget
	}

	return nil
}

// gateRewindTarget returns the queue and the partition that a rewound gate, merge or build job goes back to. A gate or a merge goes to the exclusive queue,
// in the partition of its project. A gate job goes to the slot queue of the class gate, in the partition that it recorded in its input.
// The host job of a command call with a slot class goes to the queue of its class and its count, in the same partition. A job whose input holds no count
// was queued before the count was recorded: it has no queue to go back to, and the rewind refuses it.
func gateRewindTarget(row dbos.WorkflowStatus) (queue, partition string, err error) {
	var in ExclusiveInput
	if err := json.Unmarshal([]byte(fmt.Sprint(row.Input)), &in); err != nil {
		return "", "", fmt.Errorf("read the input of %s: %w", row.ID, err)
	}

	if row.Name == hostJobName {
		class := cmp.Or(in.Request.SlotClass, model.GateClass)

		if in.SlotCount < 1 {
			return "", "", fmt.Errorf("the job %s of the slot class %q was queued before slot counts were recorded and cannot go back to a queue. Run the item again from its start", row.ID, class)
		}

		return slotQueueName(class, in.SlotCount), in.HostKey, nil
	}

	if gateStillHeld(row) {
		return heldQueueName, in.Project, nil
	}

	return exclusiveQueueName, in.Project, nil
}

// gateStillHeld reports whether the row is a gate that a person held: it is on the queue that no engine serves, and a cancel keeps the queue of a row.
// A merge that waits for its run is on that queue too (leaveForRun), and it is no held gate.
func gateStillHeld(row dbos.WorkflowStatus) bool {
	_, gate := gateInputOf(row.Input)

	return gate && row.QueueName == heldQueueName
}

// phaseRewindTarget returns the queue and the partition key that a rewound phase goes back to: the queue of its step and the partition of its login.
func phaseRewindTarget(row dbos.WorkflowStatus) (queue, partition string, err error) {
	var in PhaseInput
	if err := json.Unmarshal([]byte(fmt.Sprint(row.Input)), &in); err != nil {
		return "", "", fmt.Errorf("read the input of %s: %w", row.ID, err)
	}

	return agentQueueName(in.NoEdits), in.Login, nil
}

// errNoRow is returned when a workflow the store listed is gone.
var errNoRow = errors.New("the workflow is not in the store")

// row reads one workflow with its input, as the store holds it, except that a failed run that a cancel ended reads as canceled: a reopen needs the true state of the run, whether a mover marked it or not.
func (c *Client) row(id string) (dbos.WorkflowStatus, error) {
	rows, err := c.store().Exact(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterLoadInput(true))
	if err != nil {
		return dbos.WorkflowStatus{}, fmt.Errorf("read workflow %s: %w", id, err)
	}

	if len(rows) == 0 {
		return dbos.WorkflowStatus{}, fmt.Errorf("%w: %s", errNoRow, id)
	}

	return closedRead(rows[0]), nil
}

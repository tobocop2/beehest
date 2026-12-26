package merge

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// Stage is how far the wait for the checks of a ready pull request has come.
type Stage uint8

// The closed set of stages.
const (
	// StageStart is the time in which CI can still start on the ready pull request.
	StageStart Stage = iota
	// StageRun is the time after it: only a check that runs keeps the wait open.
	StageRun
	// StageLast is the last read of the wait.
	StageLast
)

// fromDraft is true when the pull request is a draft, or was one when the intent was written.
func (a *attempt) fromDraft() bool {
	return *a.view.IsDraft || a.markedBefore()
}

// markedBefore is true when the intent read a draft and the pull request is open and ready now: an earlier run of this step marked it ready.
func (a *attempt) markedBefore() bool {
	return a.req.Intent != nil && a.req.Intent.Draft && !*a.view.IsDraft && !a.replayed()
}

// readied marks the draft ready, if it still is one, and ends the run: the checks that it read are the checks of a draft.
func (a *attempt) readied() *refusal {
	for _, step := range []func() *refusal{a.changedLate, a.ready} {
		if stop := step(); stop != nil {
			return stop
		}
	}

	return a.waiting()
}

// waiting is the end of a run that has no verdict on the checks of the ready pull request yet.
func (a *attempt) waiting() *refusal {
	return &refusal{stop: Refused, reason: Readied, lines: []string{fmt.Sprintf("#%d is ready for review at %s, and its checks are not judged yet", a.req.PR, a.req.Gated)}}
}

// changedLate reads the checks again right before the ready mark. It defers a draft that the intent did not read as one, and a draft with a check that is newer than
// the intent: the wait could not tell a check of the draft from one of the ready pull request.
func (a *attempt) changedLate() *refusal {
	if a.req.Intent == nil || !*a.view.IsDraft {
		return nil
	}

	rows, stop := a.counted()
	if stop != nil {
		return stop
	}

	if a.req.Intent.Draft && !slices.ContainsFunc(rows, a.isNew) {
		return nil
	}

	return transient(fmt.Sprintf("REFUSE: the checks of the draft #%d changed while preparing. Run the merge again.", a.req.PR))
}

// isNew says whether the check is newer than the intent: the intent holds the link of each check that the draft had.
func (a *attempt) isNew(check model.Check) bool {
	return !slices.Contains(a.req.Intent.Checks, check.Link)
}

// workflowOf names the workflow of a check. Forgejo gives none, and writes it in the name of the check, before the job.
func workflowOf(check model.Check) string {
	name, _, _ := strings.Cut(check.Name, " / ")

	return cmp.Or(check.Workflow, name)
}

// stayed lists the checks that were skipped on the draft and whose workflow has no new check: nothing shows that their jobs ran, or were skipped again, on the ready pull request.
func (a *attempt) stayed(rows []model.Check) []model.Check {
	return slices.DeleteFunc(a.mustRun(rows), func(old model.Check) bool {
		return old.Bucket != model.CheckSkipping ||
			slices.ContainsFunc(rows, func(check model.Check) bool { return a.isNew(check) && workflowOf(check) == workflowOf(old) })
	})
}

// needsNoCI is true for a lane of ci_once, and for a project that needs no check when its draft had none.
func (a *attempt) needsNoCI() bool {
	return a.req.LaneOfCIOnce || a.req.AllowNoChecks && len(a.req.Intent.Checks) == 0
}

// Await reads the checks of a pull request that Run marked ready, once, and judges them. It writes nothing. The intent of the request is the one that Run got.
// The result is Readied while the checks have no verdict: read again later. Done means that the pull request can go to Run again, with a new intent.
func Await(ctx context.Context, forge Forge, req Request, stage Stage) Result {
	run := &attempt{ctx: ctx, forge: forge, req: req}

	return run.result(run.await(stage))
}

// await reads the pull request and its checks. A read that fails keeps the wait open until the last read.
func (a *attempt) await(stage Stage) *refusal {
	again, draft, err := a.readAgain()
	if err != nil {
		return a.until(stage, transient(fmt.Sprintf("REFUSE: cannot read #%d while its checks run", a.req.PR)).detailed(err.Error()))
	}

	if stop := a.unchanged(again, draft); stop != nil {
		return stop
	}

	rows, stop := a.counted()
	if stop != nil {
		return a.until(stage, stop)
	}

	return a.rechecked(stage, rows)
}

// until keeps the wait open, and gives the refusal at the last read.
func (a *attempt) until(stage Stage, last *refusal) *refusal {
	if stage == StageLast {
		return last
	}

	return a.waiting()
}

// rechecked judges the checks of the ready pull request. No pass is an answer while CI has time to start, because the forge does not say which checks are still to come.
// After it, the old passes count, because the head is the same, but a check that stayed skipped refuses. The forge keeps the skipped check of a draft when no new check
// has its name, such as the one of a matrix job that did not expand, so the new checks of its workflow answer for it.
func (a *attempt) rechecked(stage Stage, rows []model.Check) *refusal {
	found := model.TallyChecks(rows, nil)

	switch verdict := found.Verdict(); {
	case verdict == model.ChecksFailed:
		return a.judged(rows)
	case verdict == model.ChecksPending:
		return a.until(stage, transient(fmt.Sprintf("REFUSE: checks of #%d still run after the wait: %d. Run the merge again when they end.", a.req.PR, len(found.Pending))))
	case a.needsNoCI():
		return nil
	case stage == StageStart:
		return a.waiting()
	case a.req.AllowNoChecks:
		return nil
	case found.Passed == 0:
		return a.notStarted(found.Total())
	}

	return a.stillSkipped(namesOf(a.stayed(rows)))
}

// stillSkipped is the refusal of a ready pull request with checks that stayed skipped. No name is no refusal. The names go to the detail, because another account can write them.
func (a *attempt) stillSkipped(names []string) *refusal {
	if len(names) == 0 {
		return nil
	}

	return refuse(
		fmt.Sprintf("REFUSE: CI skipped checks on the draft #%d and did not start their workflow when it was marked ready: %d. The run record names them.", a.req.PR, len(names)),
		maySkipHint,
		startHint,
	).detailed("checks that stayed skipped: " + strings.Join(names, ","))
}

// maySkipHint tells the owner how a project lets a check stay skipped.
const maySkipHint = "        If they may stay skipped, list their names in `" + model.AllowNoChecksVar + "` in the `vars` of the project."

// startHint tells the owner how CI runs on a ready pull request. Forgejo and Gitea know no type ready_for_review.
const startHint = "        If they must run, start their workflow when a draft is marked ready. If the forge has the type ready_for_review for a pull_request event, add it. If it has not, run the jobs on drafts. " +
	"Then run the merge again."

// notStarted is the refusal of a ready pull request on which CI did not run in the time it had to start.
func (a *attempt) notStarted(reported int) *refusal {
	return refuse(
		fmt.Sprintf("REFUSE: CI did not run on #%d after it was marked ready: no check passed (%d reported).", a.req.PR, reported),
		"        A conflict with the base can stop CI.",
		startHint,
		noChecksHint,
	)
}

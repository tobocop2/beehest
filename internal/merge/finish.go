package merge

import (
	"errors"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// conclude reads the head and the base tip once more, then merges pinned to the gated head and shows the tip. A draft the owner allowed is marked ready and not merged.
// The head and the tip are read again because a push can land between the guards and the merge. The merge call pins the head on the forge side.
// A pull request that the intent shows merged by an earlier run of this step skips all of that and goes to the tree proof.
// A pull request in a native stack is queued on the forge and returns Queued: Poll reads it after the forge has merged it.
func (a *attempt) conclude() *refusal {
	if a.replayed() {
		return a.landed(a.merged())
	}

	if a.fromDraft() {
		return a.readied()
	}

	for _, step := range []func() *refusal{a.unmoved, a.nativeStack, a.post, a.mergeNow} {
		if stop := step(); stop != nil {
			return stop
		}
	}

	return a.landed(a.merged())
}

// post posts the commit statuses of the pull request. A post that fails stops the run before the merge call; the cause can pass, so the caller defers.
// A post that was skipped says why and the merge goes on.
func (a *attempt) post() *refusal {
	if a.req.Post == nil {
		return nil
	}

	skipped, err := a.req.Post.Post(a.ctx, a.approval)
	if err != nil {
		return transient(fmt.Sprintf("REFUSE: the commit statuses of #%d could not be posted", a.req.PR)).detailed(err.Error())
	}

	if skipped != "" {
		a.say("WARN: " + skipped)
	}

	return nil
}

// mergeNow queues the merge of a pull request in a native stack and returns Queued, which ends the run. Any other pull request merges directly.
// A queued merge cannot delete the head branch, so a child outside the stack refuses it: the forge would not move that child.
func (a *attempt) mergeNow() *refusal {
	if a.queue == nil {
		return a.mergeCall()
	}

	if len(a.kids) > 0 {
		return refuse(fmt.Sprintf("REFUSE: #%d is in a native stack and is the base of %s, which is not in the stack. A queued merge does not move them. Put each child into the stack, or rebase it onto %s, then run the merge again.",
			a.req.PR, strings.Join(hashed(a.kids), " "), a.req.Base))
	}

	return a.queued()
}

// mergeCall merges the pull request directly, pinned to the gated head. A pull request with open children outside a native stack merges with the delete of its head branch.
func (a *attempt) mergeCall() *refusal {
	if len(a.kids) > 0 {
		return a.mergeAndDelete()
	}

	if err := a.forge.MergePR(a.ctx, a.req.PR, a.req.Gated); err != nil {
		return transient(fmt.Sprintf("REFUSE: the merge call for #%d failed", a.req.PR)).detailed(err.Error())
	}

	return nil
}

// mergeAndDelete merges and deletes the head branch, so the forge moves each child onto the base. The forge can merge and then fail to delete the branch,
// so an error is judged by reading the state again: a merged pull request goes on to the proofs, and any other state is the transient refusal of the plain merge call.
func (a *attempt) mergeAndDelete() *refusal {
	err := a.forge.MergeAndDeleteBranch(a.ctx, a.req.PR, a.req.Gated)
	if err == nil {
		return nil
	}

	if now, readErr := pins(a.ctx, a.forge, a.req.PR); readErr == nil && now.State == stateMerged {
		a.say(fmt.Sprintf("WARN: the merge call for #%d returned an error after the merge landed; the children are read again", a.req.PR))

		return nil
	}

	return transient(fmt.Sprintf("REFUSE: the merge call for #%d failed", a.req.PR)).detailed(err.Error())
}

// landed proves the merge. The merged head must be an ancestor of the base, then the tree proof runs, then no child may be left on the deleted branch.
// The merge already happened, so a stop here leaves the lines of the merge in front of it.
func (a *attempt) landed(tip string) *refusal {
	if stop := a.ancestor(); stop != nil {
		return stop
	}

	if stop := a.tipTree(tip); stop != nil {
		return stop
	}

	return a.leftover()
}

// provable refuses, before any write, a forge that cannot compare commits. The merge cannot be undone, so the landing must be provable first.
func (a *attempt) provable() *refusal {
	history, ok := a.forge.(Ancestry)
	if !ok {
		return refuse(fmt.Sprintf("REFUSE: the forge cannot compare commits, so it cannot prove that the merge of #%d landed on %s. Nothing was changed.", a.req.PR, a.req.Base))
	}

	a.history = history

	return nil
}

// ancestor stops when the merged head is not in the history of the base, or when that cannot be told.
func (a *attempt) ancestor() *refusal {
	got, err := a.history.Compare(a.ctx, a.req.Gated, a.req.Base)
	if err != nil {
		return stopped(fmt.Sprintf("cannot tell whether %s is in the history of %s", a.req.Gated, a.req.Base)).detailed(err.Error())
	}

	if !got.Contains() {
		return stopped(fmt.Sprintf("the merged head %s is not on %s (the forge compares it: %s), so #%d did not land.", a.req.Gated, a.req.Base, got, a.req.PR))
	}

	return nil
}

// unmoved refuses a pull request that is no longer open, or is a draft, or whose head moved since the gate, and a base whose tip moved since the start of the run.
// It reads the pull request again right before the merge call.
func (a *attempt) unmoved() *refusal {
	again, draft, err := a.readAgain()
	if err != nil {
		return transient(fmt.Sprintf("REFUSE: cannot read the head of #%d again", a.req.PR))
	}

	if stop := a.unchanged(again, draft); stop != nil {
		return stop
	}

	tip, stop := a.baseTip()
	if stop != nil {
		return stop
	}

	if tip != a.tip {
		return transient(fmt.Sprintf("REFUSE: %s moved from %s to %s while preparing. Merge the new tip into the branch and gate it again.", a.req.Base, a.tip, tip))
	}

	return nil
}

// readAgain makes the typed read of the state and the head, and the view of the draft flag, right before the merge call.
func (a *attempt) readAgain() (model.PullFacts, model.PullRequest, error) {
	again, err := pins(a.ctx, a.forge, a.req.PR)
	if err != nil {
		return again, model.PullRequest{}, err
	}

	draft, err := a.forge.PRView(a.ctx, a.req.PR, "isDraft")

	return again, draft, err
}

// unchanged refuses a read whose head is not the gated head, whose state is not open, or which is a draft.
func (a *attempt) unchanged(again model.PullFacts, draft model.PullRequest) *refusal {
	if again.Head != a.req.Gated {
		return refuse(fmt.Sprintf("REFUSE: head moved to %s while preparing. Re-gate.", again.Head))
	}

	if stop := a.stillOpen(again.State); stop != nil {
		return stop
	}

	if draft.IsDraft != nil && *draft.IsDraft {
		return refuse(fmt.Sprintf("REFUSE: #%d turned into a draft while preparing.", a.req.PR))
	}

	return nil
}

// stillOpen refuses a read whose state is not OPEN. A state the read does not hold counts as not open: an unknown state is not a passing one.
func (a *attempt) stillOpen(state string) *refusal {
	if state != stateOpen {
		return refuse(fmt.Sprintf("REFUSE: #%d is %s now, so nothing more is done to it.", a.req.PR, state))
	}

	return nil
}

// start reads the tip of the base. The run compares it with the tip right before the merge call.
func (a *attempt) start() *refusal {
	tip, stop := a.baseTip()
	a.tip = tip

	return stop
}

// baseTip reads the tip of the base. A base that cannot be read refuses: an unreadable guard is not a passing one.
func (a *attempt) baseTip() (string, *refusal) {
	tip, found, err := a.forge.BranchRef(a.ctx, a.req.Base)
	if err != nil || !found {
		return "", transient(fmt.Sprintf("REFUSE: cannot read the tip of %s, so a move of the base cannot be ruled out", a.req.Base))
	}

	return tip, nil
}

// nativeStack decides how a pull request in a native stack merges. The forge merges it asynchronously, so the run queues the merge on the forge
// when the request allows it and the forge can queue a merge. Otherwise the pull request is refused.
func (a *attempt) nativeStack() *refusal {
	stack, err := a.forge.StackID(a.ctx, a.req.PR)
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: cannot read which stack #%d is in", a.req.PR)).failedRead(err)
	}

	if stack == "" {
		return nil
	}

	if queue, ok := a.forge.(Queuer); ok && a.req.Queue {
		a.queue = queue

		return nil
	}

	return refuse(fmt.Sprintf("REFUSE: #%d is in stack %s. A pull request in a native stack merges through the asynchronous merge of the forge. This run does not queue merges, or the forge cannot queue a merge.", a.req.PR, stack))
}

// ready marks a draft ready and reads it again. A pull request that stays a draft refuses. A pull request that is not a draft needs nothing.
func (a *attempt) ready() *refusal {
	pr := a.req.PR
	if !*a.view.IsDraft {
		return nil
	}

	if stop := a.openBeforeReady(); stop != nil {
		return stop
	}

	if err := a.forge.SetDraft(a.ctx, pr, false); err != nil {
		return unmarked(pr, err)
	}

	return a.readyNow()
}

// unmarked is the refusal of a failed ready mark. A missing permission stays until the owner grants it, so that refusal is plain. Any other failure can pass later.
func unmarked(number int, err error) *refusal {
	if errors.Is(err, model.ErrNoPermission) {
		return refuse(
			fmt.Sprintf("REFUSE: cannot mark #%d ready: the account that writes for beehest has no permission to change the pull request.", number),
			"        Give the account write access to pull requests in the forge, then run the item again.",
		).detailed(err.Error())
	}

	return refuse(fmt.Sprintf("REFUSE: cannot mark #%d ready", number)).failedRead(err).detailed(err.Error())
}

// readyNow reads the pull request after it was marked ready. A pull request that stays a draft refuses.
func (a *attempt) readyNow() *refusal {
	now, err := a.forge.PRView(a.ctx, a.req.PR, "isDraft")
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: cannot read #%d after it was marked ready", a.req.PR)).failedRead(err)
	}

	if now.IsDraft == nil || *now.IsDraft {
		return refuse(fmt.Sprintf("REFUSE: #%d is still a draft after it was marked ready", a.req.PR))
	}

	return nil
}

// openBeforeReady reads the state and the head of the pull request again right before it is marked ready. The mark has no pin, so a head that no guard judged refuses here.
func (a *attempt) openBeforeReady() *refusal {
	before, err := pins(a.ctx, a.forge, a.req.PR)
	if err != nil {
		return transient(fmt.Sprintf("REFUSE: cannot read the state of #%d before it is marked ready", a.req.PR))
	}

	if before.Head != a.req.Gated {
		return refuse(fmt.Sprintf("REFUSE: head moved to %s before #%d was marked ready. Re-gate.", before.Head, a.req.PR))
	}

	return a.stillOpen(before.State)
}

// merged says the merge and the tip of the base after it, and returns the tip. A tip that cannot be read does not undo the merge: the result is empty.
func (a *attempt) merged() string {
	base := a.req.Base

	tip, found, err := a.forge.BranchRef(a.ctx, base)
	shown := tip

	if err != nil || !found {
		tip, shown = "", "unreadable"
	}

	a.say(fmt.Sprintf("MERGED #%d at %s; %s tip is now %s", a.req.PR, a.req.Gated, base, shown))

	return tip
}

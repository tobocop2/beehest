package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/review"
	"github.com/tobocop2/beehest/internal/workflow"
)

// watchEvery is the time between two reads of the ready pull requests of a hand-off. A day of waiting costs 24 reads and 24 sleeps in the durable history.
const watchEvery = time.Hour

// mergeOwner is the value of the merge event while a hand-off waits for the owner to merge.
const mergeOwner = "owner_merge"

// draftTimeout bounds the reads and the draft calls that put pull requests back to draft after a cancel. They run on a context that the cancel does not reach.
const draftTimeout = 30 * time.Second

// handState says how one read of a member of a hand-off ended. Only handWaiting keeps the member in the watch.
type handState string

const (
	handWaiting  handState = "waiting"
	handMerged   handState = "merged"
	handClosed   handState = "closed"
	handMoved    handState = "moved"
	handHeld     handState = "held"
	handDeferred handState = "deferred"
)

// handRead is the record of one read of a member. Head is the head that a handMoved read found, and Reason says why a member left the watch without a merge.
// Note is what the owner must know before the merge of a member that was marked ready.
type handRead struct {
	State  handState `json:"state"`
	Head   string    `json:"head,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Note   string    `json:"note,omitempty"`
}

// handMember is one member of a hand-off, with the settings that its guards read and the write handle of the run.
type handMember struct {
	workflow.PullRequest

	project  string
	settings MergeSettings
	writes   runWrites
}

// handResult collects how the members of a hand-off ended, and the notes of the members that were marked ready.
type handResult struct {
	merged   []string
	rejected []landing.Outcome
	deferred []landing.Outcome
	moved    []workflow.PullRequest
	notes    []string
}

// handOff marks each member ready through the guards of the merge, tells the owner once, and reads the members until each one is merged, closed or drafted again.
// A member that a guard refuses is rejected, and a member whose cause can pass is deferred. Both are drafts after the call, and the other members go on.
// A member is drafted again when its head moves, or when a change request or a conflict stands. The wait between two reads is a durable sleep, so a restart resumes the watch.
// A call that ends for good, by a cancel or by an error, puts each member that is still ready back to draft: nothing watches it any more.
func (s *script) handOff(call batchCall) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var out handResult

	err := s.handRun(call, &out)
	if err != nil && endsTheMerge(s.ctx) {
		err = errors.Join(err, s.handUnwatch(call, out))
	}

	return handResultValue(out), errors.Join(err, show(s.ctx, s.in.Item, mergeKey, "", "that the wait for the owner is over"))
}

// handRun is the round of the ready mark, the notice to the owner and the watch.
func (s *script) handRun(call batchCall, out *handResult) error {
	pending, err := s.handLook(call, call.members, 0, out)
	if err != nil || len(pending) == 0 {
		return err
	}

	s.handAsk(out.notes)

	return s.handWatch(call, pending, out)
}

// handUnwatch puts each member that has not ended back to draft. Each member gets a context of its own that the cancel does not reach, with its own limit,
// so a member that is slow takes no time from the next one. It reads the pull request first, so a merged or closed one, and a draft, get no call.
// A read or a draft call that fails tells the owner to convert the pull request by hand, on a context and a limit of its own for the notice.
func (s *script) handUnwatch(call batchCall, out handResult) error {
	var failed []error

	for _, m := range out.open(call.members) {
		failed = append(failed, s.draftMember(call.settings.Repo, m.Item))
	}

	err := errors.Join(failed...)
	if err != nil {
		// A cancel ends the call with the error of the cancel, so the owner reads this one in the notice.
		ctx, cancel := s.draftContext()
		defer cancel()

		s.e.tell(ctx, s.in.Project, s.in.Item, err.Error())
	}

	return err
}

// draftContext is a context that the cancel does not reach, with the limit for one member or for the notice.
func (s *script) draftContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(s.ctx), cmp.Or(s.e.deps.Clock.Draft, draftTimeout))
}

// draftMember puts one member back to draft within the limit of that member.
func (s *script) draftMember(repo, item string) error {
	ctx, cancel := s.draftContext()
	defer cancel()

	_, err := s.e.draftOpen(ctx, s.in.Project, repo, item)

	return err
}

// draftOpen puts the pull request of an item back to draft when it is open and ready for review. It returns the read that it acted on.
func (e *Engine) draftOpen(ctx context.Context, project, repo, item string) (review.Standing, error) {
	standing, err := e.deps.Batch.Pull(ctx, project, item, repo, "")
	if err == nil && standing.Head == "" && !standing.Merged && !standing.Closed {
		err = errors.New("the forge gave no head, so the pull request was not read")
	}

	if err != nil {
		return standing, fmt.Errorf("cannot read the pull request of item %s to make it a draft again. If it is open and ready for review, convert it to a draft by hand: %w", item, err)
	}

	if standing.Merged || standing.Closed || standing.Draft {
		return standing, nil
	}

	if err := e.deps.Batch.Draft(ctx, project, item, repo); err != nil {
		return standing, fmt.Errorf("cannot make the pull request of item %s a draft again. If it is open and ready for review, convert it to a draft by hand: %w", item, err)
	}

	return standing, nil
}

// handWatch reads the members that wait, round by round, until none waits. A durable sleep separates two rounds.
func (s *script) handWatch(call batchCall, pending []workflow.PullRequest, out *handResult) error {
	for round := 1; ; round++ {
		var err error
		if pending, err = s.handLook(call, pending, round, out); err != nil || len(pending) == 0 {
			return err
		}

		if _, err = s.e.sleep(s.ctx, cmp.Or(s.e.deps.Clock.Watch, watchEvery)); err != nil {
			return fmt.Errorf("merge %q waits for the owner of item %s: %w", call.name, s.in.Item, err)
		}
	}
}

// handAsk shows that the run waits for the owner and runs the notify command of the project once. The notice holds the notes, because the owner needs them before the merge.
// A cancel makes the event write fail, and the next read step of the watch reports the same cancel, so the write error is not returned here.
func (s *script) handAsk(notes []string) {
	_ = show(s.ctx, s.in.Item, mergeKey, mergeOwner, "that it waits for the owner to merge") //nolint:errcheck // the next step of the watch reports a cancel

	text := fmt.Sprintf("The pull request of item %s is ready. Merge it, or send it back.", s.in.Item)

	s.e.announce(s.ctx, s.in.Project, s.in.Item, strings.Join(append([]string{text}, notes...), "\n"))
}

// handLook reads each pending member as one recorded step and returns the members that still wait. Round 0 is the read that marks the member ready.
func (s *script) handLook(call batchCall, pending []workflow.PullRequest, round int, out *handResult) ([]workflow.PullRequest, error) {
	var waiting []workflow.PullRequest

	for _, m := range pending {
		member := handMember{PullRequest: m, project: s.in.Project, settings: call.memberSettings(m), writes: s.writes()}

		read, err := runStep(s.e, s.ctx, handStepName(call.name, m.Item, round), func(c context.Context) (handRead, error) {
			return s.e.handRead(c, member, round == 0)
		}, dbos.WithStepMaxRetries(stepRetries))
		if err != nil {
			return nil, fmt.Errorf("merge %q: %w", call.name, err)
		}

		if out.add(m, read) {
			waiting = append(waiting, m)
		}
	}

	return waiting, nil
}

// handStepName is the name of the read of a member in a round. Round 0 is the read that marks the member ready.
func handStepName(call, item string, round int) string {
	if round == 0 {
		return fmt.Sprintf("batch:%s.ready#%s", call, item)
	}

	return fmt.Sprintf("batch:%s.watch#%s@%d", call, item, round)
}

// open lists the members that have not ended: they are in no list of the result.
func (r *handResult) open(members []workflow.PullRequest) []workflow.PullRequest {
	return slices.DeleteFunc(slices.Clone(members), func(m workflow.PullRequest) bool {
		named := func(o landing.Outcome) bool { return o.Item == m.Item }

		return slices.Contains(r.merged, m.Item) || slices.ContainsFunc(r.rejected, named) || slices.ContainsFunc(r.deferred, named)
	})
}

// add keeps the end of a member in the result. It reports whether the member still waits.
func (r *handResult) add(m workflow.PullRequest, read handRead) bool {
	switch read.State {
	case handMerged:
		r.merged = append(r.merged, m.Item)
	case handClosed, handHeld:
		r.rejected = append(r.rejected, landing.Outcome{Item: m.Item, Reason: read.Reason})
	case handMoved:
		r.rejected = append(r.rejected, landing.Outcome{Item: m.Item, Reason: read.Reason})
		r.moved = append(r.moved, workflow.PullRequest{Item: m.Item, Head: read.Head})
	case handDeferred:
		r.deferred = append(r.deferred, landing.Outcome{Item: m.Item, Reason: read.Reason})
	case handWaiting:
		if read.Note != "" {
			r.notes = append(r.notes, fmt.Sprintf("item %s: %s", m.Item, read.Note))
		}
	}

	return read.State == handWaiting
}

// handRead reads the pull request of a member once, through the standing review. A merged pull request ends the member. A pull request that is closed ends it with a reason.
// A head that is not the head of the member, and has another tree, puts the pull request back to draft. A head with the same tree is a rewrite and no move.
// The head from before the push of the head of the member is no move: the forge can be late, so the read waits for it.
// With ready set, a pull request at the head of the member goes through the guards of the merge, which mark a draft ready.
func (e *Engine) handRead(ctx context.Context, m handMember, ready bool) (handRead, error) {
	want := pushedHead{project: m.project, item: m.Item, head: m.Head}

	got, late, err := settledRead(ctx, e, want, func(c context.Context) (headRead[review.Standing], error) { return e.handPull(c, m) })
	if err != nil {
		return handRead{}, err
	}

	if ended, over := handEnded(got.Value); over {
		return ended, nil
	}

	switch {
	case late:
		return e.handLate(ctx, m, got.Value)
	case got.Other != "":
		return e.handMoved(ctx, m, got.Value)
	}

	return e.handStanding(ctx, m, got.Value, ready)
}

// handPull reads the pull request of a member. An open pull request that is not read whole is an error.
func (e *Engine) handPull(ctx context.Context, m handMember) (got headRead[review.Standing], err error) {
	got.Value, err = e.deps.Batch.Pull(ctx, m.project, m.Item, m.settings.Repo, m.Head)
	if err != nil {
		return got, fmt.Errorf("read the pull request of item %s: %w", m.Item, err)
	}

	standing := got.Value
	if _, over := handEnded(standing); over {
		return got, nil
	}

	if len(standing.Unread) > 0 || standing.Head == "" {
		return got, fmt.Errorf("read the pull request of item %s: %s", m.Item, unreadText(standing, m.Head))
	}

	if standing.Head != m.Head && standing.Rewritten != m.Head {
		got.Other = standing.Head
	}

	return got, nil
}

// unreadText says why the standing of a pull request is not whole: the reads that failed, or the head that the forge did not give.
func unreadText(standing review.Standing, reviewed string) string {
	if reasons := standing.Reasons(reviewed); len(standing.Unread) > 0 {
		return strings.Join(reasons[:len(standing.Unread)], ", ")
	}

	return "the forge gave no head"
}

// handEnded reads a pull request that is merged, or closed, as the end of the member. over is false for an open one.
func handEnded(standing review.Standing) (read handRead, over bool) {
	switch {
	case standing.Merged:
		return handRead{State: handMerged}, true
	case standing.Closed:
		return handRead{State: handClosed, Reason: "the pull request is closed"}, true
	}

	return handRead{}, false
}

// handStanding acts on a pull request at the head of the member. A draft about to be marked ready, and a ready pull request,
// are held back by a change request or a conflict: the draft stays a draft and the ready one goes back to draft. An unresolved thread holds back the ready mark only.
// A pull request that is a draft during the watch ends the member, whatever made it a draft, and the result says why.
// With ready set and no such reason, the guards of the merge judge the pull request, a draft or not.
func (e *Engine) handStanding(ctx context.Context, m handMember, standing review.Standing, ready bool) (handRead, error) {
	marking := ready && standing.Draft
	if !marking {
		standing.UnresolvedThreads = 0
	}

	reasons := strings.Join(standing.Reasons(m.Head), ", ")

	switch {
	case standing.Draft && !marking:
		return handRead{State: handHeld, Reason: cmp.Or(reasons, "it is a draft")}, nil
	case reasons != "":
		return e.handHold(ctx, m, standing, reasons)
	case ready:
		return e.handOver(ctx, m, standing.Head)
	}

	return handRead{State: handWaiting}, nil
}

// handOver marks the pull request ready at head through the guards of the merge. A pull request that a guard stops ends the member and is a draft after the call,
// because nothing watches it any more. The read after the stop finds a pull request that was merged or closed in the meantime.
func (e *Engine) handOver(ctx context.Context, m handMember, head string) (handRead, error) {
	got, err := e.markReady(ctx, m, head)
	if err != nil {
		return handRead{}, fmt.Errorf("mark the pull request of item %s ready: %w", m.Item, err)
	}

	if got.Stop == merge.Done {
		return handRead{State: handWaiting, Note: strings.Join(got.Notes, "\n")}, nil
	}

	standing, err := e.draftOpen(ctx, m.project, m.settings.Repo, m.Item)
	if err != nil {
		return handRead{}, err
	}

	if ended, over := handEnded(standing); over {
		return ended, nil
	}

	return handStopped(got), nil
}

// markReady runs the guards of the merge, which mark the pull request ready at head. It waits for a forge that gives the guards the head from before the push of head.
func (e *Engine) markReady(ctx context.Context, m handMember, head string) (merge.Result, error) {
	return settledMerge(ctx, e, pushedHead{project: m.project, item: m.Item, head: head}, func(c context.Context) (merge.Result, error) {
		return m.writes.HandOver(c, m.project, m.Item, head, m.settings)
	})
}

// handStopped is the end of a member that a guard stopped, with every line of the refusal as the reason. A cause that can pass defers the member, and any other rejects it.
func handStopped(got merge.Result) handRead {
	read := handRead{State: handHeld, Reason: strings.Join(got.Refusal, "\n")}

	switch got.Reason {
	case merge.Transient, merge.Unsettled:
		read.State = handDeferred
	case merge.Plain, merge.TreeProof, merge.Queued, merge.Readied:
	}

	return read
}

// handHold ends the member because of a reason to wait. A draft that was about to be marked ready stays a draft. A ready pull request goes back to draft.
func (e *Engine) handHold(ctx context.Context, m handMember, standing review.Standing, reasons string) (handRead, error) {
	if standing.Draft {
		return handRead{State: handHeld, Reason: "not marked ready: " + reasons}, nil
	}

	why := fmt.Sprintf("the pull request of item %s has a reason to wait: %s", m.Item, reasons)

	return e.draftAgain(ctx, m, standing, why, handRead{State: handHeld, Reason: "drafted again: " + reasons})
}

// handMoved puts a pull request whose head moved back to draft, unless it is a draft already, and returns the new head.
func (e *Engine) handMoved(ctx context.Context, m handMember, standing review.Standing) (handRead, error) {
	why := fmt.Sprintf("the head of item %s moved to %s", m.Item, standing.Head)
	read := handRead{State: handMoved, Head: standing.Head, Reason: fmt.Sprintf("the head moved to %s after the head %s was marked ready", standing.Head, m.Head)}

	return e.draftAgain(ctx, m, standing, why, read)
}

// handLate puts a pull request whose head is still the one from before the push back to draft, unless it is a draft already, and defers the member.
func (e *Engine) handLate(ctx context.Context, m handMember, standing review.Standing) (handRead, error) {
	why := lateText(m.Head, standing.Head)

	return e.draftAgain(ctx, m, standing, fmt.Sprintf("item %s: %s", m.Item, why), handRead{State: handDeferred, Reason: why})
}

// draftAgain puts a pull request back to draft, unless it is a draft already, and returns read. A draft call that fails tells the owner to convert it by hand.
func (e *Engine) draftAgain(ctx context.Context, m handMember, standing review.Standing, why string, read handRead) (handRead, error) {
	if !standing.Draft {
		if err := e.deps.Batch.Draft(ctx, m.project, m.Item, m.settings.Repo); err != nil {
			return handRead{}, fmt.Errorf("%s. Cannot make its pull request a draft again. If it is open and ready for review, convert it to a draft by hand: %w", why, err)
		}
	}

	return read, nil
}

// handResultValue builds the result of a hand-off: the fields of the result of a landing, with no landing in them.
func handResultValue(out handResult) starlark.Value { //nolint:ireturn // the builtin contract of starlark-go
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		mergedField: textList(out.merged), rejectedField: outcomes(out.rejected), deferredField: outcomes(out.deferred), tipField: starlark.String(""), treeName: starlark.String(""),
		"gates": starlark.MakeInt(0), "findings": textList(nil), noteField: starlark.String(strings.Join(out.notes, "\n")), unprovenField: outcomes(nil), movedField: movedList(out.moved),
		hostLossKey: starlark.NewList(nil), hostLossesKey: starlark.MakeInt(0),
	})
}

// movedList turns the members whose head moved into a Starlark list of struct(item, head).
func movedList(moved []workflow.PullRequest) *starlark.List {
	out := make([]starlark.Value, len(moved))
	for i, m := range moved {
		out[i] = starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{itemName: starlark.String(m.Item), headKeyword: starlark.String(m.Head)})
	}

	return starlark.NewList(out)
}

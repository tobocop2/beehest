package flow

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
)

// remoteBranches is a preflight reader over the branches on the remote: the head of each branch, and no entry for a branch that is gone.
// It gives the stops that the real check gives for a branch that is gone and for a head that is not the head the call expects.
type remoteBranches struct {
	noReads

	mu    sync.Mutex
	heads map[string]string
	asked []string
	// drafts is the number of the pull request of each item whose pull request is a draft. A read for such an item gives that draft, and claim_stop stops at it unless the call names that number as its own draft.
	drafts map[string]int
	// assigned is the logins that hold the pull request of each item. A read for such an item gives an open pull request that they hold, and the merge itself checks no assignee.
	assigned map[string][]string

	// before runs at the start of each call, with no lock held. The round rig holds the turn of a member here: the preflight holds no queue slot.
	before func(ctx context.Context, item string)
}

// ReadPull gives the draft of the item, written by the owner of the round, or no pull request.
func (r *remoteBranches) ReadPull(_ context.Context, _, item string, _ bool) (model.PullFacts, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if holders := r.assigned[item]; len(holders) > 0 {
		return model.PullFacts{Number: testPull, State: "OPEN", Author: shipOwner, Assignees: holders}, nil
	}

	if r.drafts[item] == 0 {
		return model.PullFacts{}, nil
	}

	return model.PullFacts{Number: r.drafts[item], State: "OPEN", Draft: true, Author: shipOwner}, nil
}

func (r *remoteBranches) Preflight(ctx context.Context, _, item string, req preflight.Request, _ bool) (preflight.Result, error) {
	if r.before != nil {
		r.before(ctx, item)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.asked = append(r.asked, item)

	head, present := r.heads[item]

	switch {
	case !present:
		return preflight.Result{Stop: preflight.BranchGone, Lines: []string{"STOP: the head branch of item " + item + " no longer exists"}}, nil
	case req.ExpectHead != "" && req.ExpectHead != head:
		return preflight.Result{Stop: preflight.HeadMoved, Lines: []string{"STOP: head moved to " + head}}, nil
	}

	return preflight.Result{Stop: preflight.Unchanged}, nil
}

// heldOf returns the items that the run put on hold.
func heldOf(w *fakeWriter) []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	var held []string

	for _, status := range w.statuses {
		if strings.HasSuffix(status, "|hold") {
			held = append(held, status)
		}
	}

	return held
}

// notesWithKey returns the comments of the run that carry the key.
func notesWithKey(w *fakeWriter, key string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	var notes []string

	for _, note := range w.notes {
		// The key of a comment is scoped to the run, so the text tells a merge record from a rejection.
		if strings.Contains(note, "Merged into") == (key == "merged") {
			notes = append(notes, note)
		}
	}

	return notes
}

// gitLines returns the git commands that the run made, in order.
func gitLines(rig *roundRig) []string {
	var lines []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, "git fetch") || strings.HasPrefix(line, "git diff") {
			lines = append(lines, line)
		}
	}

	return lines
}

func TestExampleBatch_AnApprovedItemLandsWhileItsPullRequestIsStillTheDraftItsRunOpened(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.h.forge.onCreate = func(item string) {
		rig.remote.mu.Lock()
		defer rig.remote.mu.Unlock()

		rig.remote.drafts = map[string]int{item: rig.h.forge.state.Number}
	}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the batch intake accepts the draft that the run opened")
	assert.Empty(t, heldOf(rig.writer), "the item does not stop at its own draft one stage after the loop")
}

func TestExampleBatch_ItemsThatAreDoneAtOneQueueReadLandAsOneBatchAndTheSplitHoldsTheRedOne(t *testing.T) {
	t.Parallel()

	// Item 2 ends alone in pass 1 and is red at the gate. Items 1 and 3 end while the round reads the queue of pass 2, which shows all three as done: one batch.
	rig := newRoundRig(t, "1 2 3")
	rig.h.opts.MaxConcurrent = 3 // all three children start in pass 1
	rig.endTogether("1", "3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1", "3"}, rig.merger.landed())
	assert.Len(t, rig.gate.ran(), 5, "one gate run on the union of the three items, the gate runs of the split of the red union, and the confirm run of the red member")
	assert.Equal(t, []string{testProject + "|2|hold"}, heldOf(rig.writer))
	assert.Equal(t, []int{1, 3}, rig.q.issueAsked, "one read of each item after the one batch that landed both items; the batch that landed nothing makes no read")
	assert.Equal(t, "README\none.txt\nthree.txt", rig.mainFiles(t))

	joined := strings.Join(stepNames(t, rig.last), " ")
	assert.Contains(t, joined, "gate:round-land-2.gate#", "the pass 2 lands items 1 and 3 in one batch")
	assert.NotContains(t, joined, "gate:round-land-3.gate#", "no third batch")
	landedAt, bodyAt := strings.Index(joined, "gate:round-land-2.gate#"), strings.Index(joined, "integration_pull:round-integration-land-2#")
	require.GreaterOrEqual(t, bodyAt, 0, "the round makes the body of the integration pull request again after a landing")
	assert.Greater(t, bodyAt, landedAt, "and it does so after the batch that landed")

	for _, given := range rig.merger.given {
		assert.Equal(t, "hold", given.Hold, "the guards of the merge of one item apply")
		assert.Equal(t, []string{shipOwner}, given.Logins)
		assert.Equal(t, []string{shipMail}, given.Emails)
		assert.Len(t, given.ForbidText, 5)
		assert.Empty(t, given.Answered, "the example lists no approvers, so no member carries an answer of a person")
	}
}

func TestExampleBatch_AnItemThatAGuardRefusesIsHeldAndTheOtherItemLands(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.merger.script["1"] = []merge.Result{{Stop: merge.Refused, Lines: []string{"REFUSE: has the label hold"}, Refusal: []string{"REFUSE: has the label hold"}}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, "README\nthree.txt", rig.mainFiles(t), "item 3 lands and item 1 does not")
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "REFUSE: has the label hold")
}

func TestExampleBatch_AClosingIssueThatIsNewSinceTheFirstReviewMakesTheRoundAskTheOwnerAndAKeepLineLandsTheItem(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.h.forge.closing = [][]int{{12}, {12, 13}}
	rig.scopeAnswer = "keep #13"

	_, err := rig.run(t)

	require.NoError(t, err)
	asked := slices.IndexFunc(rig.questions, func(question string) bool {
		return strings.Contains(question, "closes #13 now, and did not at its first review")
	})
	assert.GreaterOrEqual(t, asked, 0, "the scope check of the round asks the owner about the new issue: %v", rig.questions)
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the kept issue lets the item land")
	assert.Empty(t, heldOf(rig.writer))
}

func TestExampleBatch_AnOwnerAnswerThatIsNotAKeepLineHoldsTheItemWithTheReasonAndLandsNothing(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.h.forge.closing = [][]int{{12}, {12, 13}}
	rig.scopeAnswer = "no"

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.merger.landed(), "the rejected member does not land")
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "is new since its first review")
}

func TestExampleBatch_APushAfterTheReviewRefusesOnlyThatItem(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.pushAfterReviews("1", strings.Repeat("e", 40)) // somebody pushed to the branch of item 1 after the review approved it

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed(), "the pushed item never reaches the merge")
	assert.Equal(t, "README\nthree.txt", rig.mainFiles(t))
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "head moved")
}

func TestExampleBatch_EachMemberMergesAtThePinOfItsChild(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{rig.heads["1"], rig.heads["3"]}, rig.merger.pinned(), "each member merges at its pin")
}

// When the intake stops every approved item, no merge call runs. The stops hold the items, which changes their rows, so the next pass reads the queue before the round waits.
func TestExampleBatch_APassThatStopsEveryItemAtTheIntakeReadsTheQueueAgainBeforeTheRoundWaits(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.pushAfterReviews("1", strings.Repeat("e", 40))

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.merger.landed(), "no item reaches the merge")
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))

	reads := 0
	for _, name := range stepNames(t, rig.last) {
		if strings.HasPrefix(name, "item_list:round-queue-") && strings.Contains(name, "-items#") {
			reads++
		}
	}

	assert.Equal(t, 3, reads, "the pass that held the item is followed by a pass that reads the queue, and then the round waits")
}

func TestExampleBatch_AMissingBranchIsReportedAndTheOtherItemLands(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.pushAfterReviews("1", "") // the branch of item 1 is deleted after the review approved it

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed())
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "no longer exists")
}

func TestExampleBatch_AnItemWithNoChangelogEntryIsHeldWhenTheProjectDeclaresOneAndTheOtherItemLands(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["changelog"] = "CHANGELOG.md"

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[1] == "diff" && rig.landing("1") && strings.HasSuffix(request.Run[len(request.Run)-1], rig.heads["1"]) {
			return CommandOutput{Stdout: "one.txt\x00"}, nil
		}

		if request.Run[1] == "diff" {
			return CommandOutput{Stdout: "three.txt\x00CHANGELOG.md\x00"}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed(), "the item with no entry never reaches the merge")
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "the project declares the changelog CHANGELOG.md")

	for _, item := range []string{"1", "3"} {
		head := rig.heads[item]
		own := slices.DeleteFunc(gitLines(rig), func(line string) bool { return !strings.HasSuffix(line, head) })
		require.GreaterOrEqual(t, len(own), 2, "item %s", item)
		assert.Equal(t, []string{"git fetch origin " + head, "git diff --name-only -z origin/main..." + head}, own[len(own)-2:], "after the check of its child, the member is fetched, then read from the base to its own head")
	}
}

func TestExampleBatch_TheChangelogChecksOfTwoItemsRecordTheirOwnSteps(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["changelog"] = "CHANGELOG.md"

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "git" && (request.Run[1] == "fetch" || request.Run[1] == "diff") {
			return CommandOutput{Stdout: "CHANGELOG.md\x00"}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)
	require.NoError(t, err)

	joined := strings.Join(stepNames(t, rig.last), " ")
	for _, id := range []string{"1", "3"} {
		assert.Contains(t, joined, "changelog-fetch-"+id+"#")
		assert.Contains(t, joined, "changed-paths-"+id+"#")
	}
}

func TestExampleBatch_AnItemWhoseHeadCannotBeFetchedIsHeldWithTheReasonAndTheOtherItemLands(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["changelog"] = "CHANGELOG.md"

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[1] == "fetch" && request.Run[len(request.Run)-1] == rig.heads["1"] {
			return CommandOutput{RC: 1, Stderr: "fatal: no such ref\n"}, nil
		}

		if request.Run[0] == "git" && (request.Run[1] == "fetch" || request.Run[1] == "diff") {
			return CommandOutput{Stdout: "CHANGELOG.md\x00"}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.NoError(t, err, "a code of 1 is a result, not a stop of the run")
	assert.Equal(t, []string{"3"}, rig.merger.landed(), "the item that cannot be checked never reaches the merge")
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "could not be fetched")
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "fatal: no such ref")
	diff := "git diff --name-only -z origin/main..." + rig.heads["1"]
	diffs := slices.DeleteFunc(gitLines(rig), func(line string) bool { return line != diff })
	assert.Len(t, diffs, 1, "the one diff of item 1 is the check of its child, before the batch: no diff runs after the failed fetch")
}

func TestExampleBatch_AnItemWhoseChangedPathsCannotBeReadIsHeldWithTheReasonAndTheOtherItemLands(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["changelog"] = "CHANGELOG.md"

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if rig.landing("1") && request.Run[1] == "diff" && strings.HasSuffix(request.Run[len(request.Run)-1], rig.heads["1"]) {
			return CommandOutput{RC: 1, Stderr: "fatal: bad revision\n"}, nil
		}

		if request.Run[0] == "git" && (request.Run[1] == "fetch" || request.Run[1] == "diff") {
			return CommandOutput{Stdout: "CHANGELOG.md\x00"}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.NoError(t, err, "a code of 1 is a result, not a stop of the run")
	assert.Equal(t, []string{"3"}, rig.merger.landed(), "the item that cannot be checked never reaches the merge")
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "changed paths of item 1 could not be read")
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "fatal: bad revision")
}

func TestExampleBatch_EveryItemGetsTheStopsOfOneItemBeforeTheBatch(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Len(t, rig.remote.asked, 2*readsToLanding, "each member is read four times: at its intake, before its scoped review, before its full review and once more before its own batch")

	for _, item := range []string{"1", "3"} {
		assert.Equal(t, readsToLanding, strings.Count(strings.Join(rig.remote.asked, " "), item), "item %s", item)
	}
}

func TestExampleBatch_AMergeSettingThatIsOffLandsNothing(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("merge", false)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.merger.asked, "no member reaches the merge")
	assert.Empty(t, rig.gate.ran(), "no gate runs")
	assert.Len(t, rig.remote.asked, 2*readsBeforeReview, "only the intake and the review loop of the two children read a branch; the batch reads none")
	assert.Empty(t, heldOf(rig.writer))
	assert.Equal(t, "README", rig.mainFiles(t))
}

func TestExampleBatch_AHandOffRoundMarksTheApprovedPullRequestsReadyAndHoldsTheItemWhoseHeadMoved(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: rig.heads["1"]}, {State: "MERGED", Head: rig.heads["1"]}},
		"3": {{State: "OPEN", Draft: true, Head: rig.heads["3"]}, {State: "OPEN", Head: "beef"}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.merger.asked, "the owner merges: the round lands nothing itself")
	assert.Len(t, rig.gate.ran(), 2, "a hand-off gates each batch before its members are marked ready: the two items end in two passes")
	assert.ElementsMatch(t, []string{"1:false", "3:false", "3:true"}, rig.host.pr.marked(), "both are marked ready, and the one whose head moved is a draft again")
	assert.Equal(t, []string{testProject + "|1|closed"}, closedOf(rig.writer), "the item that the owner merged is recorded as merged")
	assert.Equal(t, []string{testProject + "|3|hold"}, heldOf(rig.writer), "the item whose head moved holds")
	assert.Contains(t, strings.Join(rig.writer.notes, "\n"), "the head moved to beef after the head "+rig.heads["3"]+" was marked ready", "the item gets the reason as a comment")
}

func TestExampleBatch_AHandOffRoundGatesTheUnionBeforeAnyPullRequestIsReady(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: rig.heads["1"]}, {State: "MERGED", Head: rig.heads["1"]}},
		"3": {{State: "OPEN", Draft: true, Head: rig.heads["3"]}, {State: "OPEN", Head: rig.heads["3"]}, {State: "MERGED", Head: rig.heads["3"]}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)

	gated := rig.gate.ran()
	require.Len(t, gated, 2, "one gate run for the batch of each of the two items, which end in two passes")
	assert.NotContains(t, gated, rig.mainTree(t), "each gate ran on a union with a member, and the base holds neither member")
	assert.Empty(t, rig.merger.landed(), "the gate of a hand-off round lands nothing")
	assert.ElementsMatch(t, []string{"1:false", "3:false"}, rig.host.pr.marked(), "both members are marked ready after the gate")
	assert.Equal(t, "README", rig.mainFiles(t))
}

func TestExampleBatch_AHandOffRoundHoldsTheRedMemberAndMarksTheGreenOnesReady(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 2 3")
	rig.h.opts.MaxConcurrent = 3
	rig.endTogether("1", "3")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: rig.heads["1"]}, {State: "MERGED", Head: rig.heads["1"]}},
		"3": {{State: "OPEN", Draft: true, Head: rig.heads["3"]}, {State: "OPEN", Head: rig.heads["3"]}, {State: "MERGED", Head: rig.heads["3"]}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)
	gated := rig.gate.ran()
	require.GreaterOrEqual(t, len(gated), 5, "the union, its first half, member 1, the confirm run of member 2, then member 3 on top")
	assert.Equal(t, gated[1], gated[3], "the confirm run gates the tree of the red member again")
	assert.Empty(t, rig.merger.landed(), "the round lands nothing itself")
	assert.ElementsMatch(t, []string{"1:false", "3:false"}, rig.host.pr.marked(), "only the members that the gate passed are marked ready")
	assert.Equal(t, []string{testProject + "|2|hold"}, heldOf(rig.writer), "the red member holds")
	assert.Contains(t, strings.Join(rig.writer.notes, "\n"), ":rejected|red", "the red member gets the reason as a comment")
}

func TestExampleBatch_AHandOffRoundAsksNoScopeQuestionWhenAPullRequestClosesANewIssue(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.setRound("hand_off", true)
	rig.h.forge.closingOf = map[string][][]int{"1": {{1}, {1, 2}}}
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: rig.heads["1"]}, {State: "MERGED", Head: rig.heads["1"]}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)

	for _, question := range rig.questions {
		assert.NotContains(t, question, "at its first review", "the owner merges a hand-off round, so the round asks no scope question")
	}

	assert.Equal(t, []string{testProject + "|1|closed"}, closedOf(rig.writer), "the pull request that closes a new issue is marked ready and the owner merges it")
	assert.Empty(t, heldOf(rig.writer))
}

func TestExampleBatch_OneApprovedItemLandsAsABatchOfOne(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed())
}

func TestExampleBatch_TheIntegrationPullRequestOfTheRoundReachesTheReadAfterTheBatch(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("integration_pr", json.Number("7"))

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []int{1, 3}, rig.q.issueAsked, "the issue of each landed item is read")
	assert.Equal(t, []int{7, 7}, rig.q.closingAsked, "the members end in turn, so each lands in its own batch and each audit reads pull request 7")
}

func TestExampleBatch_ARoundWithNoIntegrationPullRequestReadsNoClosingList(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []int{1, 3}, rig.q.issueAsked)
	assert.Empty(t, rig.q.closingAsked)
}

func TestExampleBatch_AFindingStopsTheRunWithARefuseForTheOwner(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.q.issueStates[1] = issueOpen

	_, err := rig.run(t)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "REFUSE")
	assert.Contains(t, err.Error(), `issue #1 of item 1 is not closed after the batch landed (the forge says "OPEN")`)
	assert.Contains(t, err.Error(), "by hand")
}

func TestExampleBatch_AnUnprovenMemberStopsTheRunWithARefuseThatNamesTheItemAndTheReason(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.host.unproven = []landing.Outcome{{Item: "3", Reason: "its branch holds another commit now"}}

	_, err := rig.run(t)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "REFUSE")
	assert.Contains(t, err.Error(), "item 3: its branch holds another commit now")
}

func TestExampleBatch_ANoteIsPrintedAsAnIssueCheckThatDidNotRun(t *testing.T) {
	t.Parallel()

	// Item 2 is red at the gate, so its batch lands nothing and the issue check does not run.
	rig := newRoundRig(t, "2")

	_, err := rig.run(t)

	require.NoError(t, err, "the note of a batch that landed nothing does not stop the round")
	assert.Empty(t, rig.merger.landed())
	assert.Empty(t, rig.q.issueAsked)
	assert.Equal(t, []string{testProject + "|2|hold"}, heldOf(rig.writer), "the round has no item issue for the note, so it prints it in the run record")
}

func TestExampleBatch_AReportWithNoFindingAndNoNoteSaysNothing(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, notesWithKey(rig.writer, "rejected"))
}

func TestExampleBatch_EachMergedItemIsRecordedAsMergedAndClosed(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{testProject + "|1|closed", testProject + "|3|closed"}, closedOf(rig.writer))
	assert.Len(t, notesWithKey(rig.writer, "merged"), 2)
}

// closedOf returns the items that the run closed.
func closedOf(w *fakeWriter) []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	var closed []string

	for _, status := range w.statuses {
		if strings.HasSuffix(status, "|closed") {
			closed = append(closed, status)
		}
	}

	return closed
}

func TestExampleSwarm_TheLandCallPassesTheIntegrationAndActsOnFindingsAndNote(t *testing.T) {
	t.Parallel()

	text := string(mustRead(t, filepath.Join("..", "..", "examples", "swarm", "workflow.star")))

	assert.Contains(t, text, `base = env("BASE")`)
	assert.Contains(t, text, `repo = env("REPO")`)
	assert.Contains(t, text, "out.merged")
	assert.Contains(t, text, "out.rejected")
	assert.Contains(t, text, "out.deferred")
	assert.Contains(t, text, `"Not landed: " + rejected.reason`)
	assert.Contains(t, text, "the forge could not settle")
}

// setHold sets or removes the hold of the item in the tracker.
func setHold(q *fakeQueue, item string, hold bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	for i := range q.items {
		if q.items[i].ID == item {
			q.items[i].Hold = hold
		}
	}
}

// swarmRig runs examples/swarm/workflow.star with a backlog of one task, the item n-1. No task leaves a branch, so the swarm lands nothing.
func swarmRig(t *testing.T) *loopRig {
	t.Helper()

	folder := t.TempDir()
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "..", "examples", "swarm"))))

	r := newLoopRig(t, queueItem("n-1", model.SeverityP2))
	r.file = filepath.Join(folder, "workflow.star")
	r.h.opts.Env = map[string]string{"SWARM": "s1", "REPO": "o/r", "BASE": "integration", "OWNER_LOGIN": "owner", "OWNER_EMAIL": "owner@example.com"}
	r.h.items = &fakeItems{
		fields: map[string]string{"id": testItem, "title": "the swarm", "body": "P0\tone"},
		byItem: map[string]map[string]string{"n-1": {"id": "n-1", "title": "one", "body": ""}},
	}

	return r
}

func TestExampleSwarm_ATaskWhoseHoldIsRemovedStartsAgainAndCountsOnce(t *testing.T) {
	t.Parallel()

	r := swarmRig(t)

	// A person puts the task on hold after the swarm read the queue, so the run of the task stops at its start. The person removes the hold after the swarm parked the task.
	r.q.afterFirstRead = func(q *fakeQueue) { setHold(q, "n-1", true) }
	parked := 0
	r.w.onStatus = func(status string) {
		if status == "hold" {
			parked++
			setHold(r.q, "n-1", parked > 1)
		}
	}

	engine := r.engine(t)
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	ended := startFile(engine, testItem, testProject, r.file)

	waitOn(t, condition(func() bool { return r.agents.callsOf("n-1") == 1 }))
	require.NoError(t, receive(t, ended).err)

	require.NotEmpty(t, r.w.notes)
	assert.Contains(t, r.w.notes[len(r.w.notes)-1], "0 landed, 1 need a person, 0 not started.", "the task is off the list when it starts again, so it counts once")
}

func TestExampleSwarm_ATaskThatStaysOnHoldDoesNotStart(t *testing.T) {
	t.Parallel()

	r := swarmRig(t)
	r.q.afterFirstRead = func(q *fakeQueue) { setHold(q, "n-1", true) }

	require.NoError(t, r.run(t))
	assert.Zero(t, r.agents.callsOf("n-1"))
	assert.Contains(t, r.w.notes[len(r.w.notes)-1], "0 landed, 1 need a person, 0 not started.")
}

// The task read its branch before the first run of its agent. A resume replays that read, so commits that the branch got since then stop nothing.
func TestExampleSwarm_AResumedTaskDoesNotReadItsBranchAgain(t *testing.T) {
	t.Parallel()

	r := swarmRig(t)
	r.agents.setAct(func(ctx context.Context, _ string) error {
		<-ctx.Done()

		return ctx.Err()
	})

	first, stop := r.crashEngine(t)
	startFile(first, testItem, testProject, r.file)
	waitOn(t, condition(func() bool { return r.agents.callsOf("n-1") == 1 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(r.h)

	// The agent pushed before the engine stopped: the branch now holds commits.
	r.h.trees.heads = headsTip + "\trefs/heads/n-1\n"
	r.agents.setAct(nil)
	require.NoError(t, r.h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := r.engine(t)
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	require.NoError(t, acc933Last(t, engine, run.terminal).Status.Error)
	assert.Equal(t, 2, r.agents.callsOf("n-1"), "the agent runs again")
	assert.NotContains(t, strings.Join(r.w.notes, "\n"), "holds commits")
}

func TestExampleBatch_AHandOffRoundWithEveryMemberRedMarksNoPullRequestReadyAndHoldsEachMember(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "2")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.host.pr.marked(), "no member passed the gate, so no pull request is marked ready")
	assert.Equal(t, []string{testProject + "|2|hold"}, heldOf(rig.writer), "the red member holds")
	assert.Empty(t, rig.merger.landed())
}

func TestExampleBatch_AHandOffRoundHoldsTheMemberTheGateRejectedAndTheMemberTheOwnerHandsBackAlike(t *testing.T) {
	t.Parallel()

	// Item 2 ends alone in pass 1 and is red at the gate. Items 1 and 3 end in pass 2; the head of item 1 moves after the gate, so the hand-off rejects it.
	rig := newRoundRig(t, "1 2 3")
	rig.h.opts.MaxConcurrent = 3
	rig.endTogether("1", "3")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: "beef"}},
		"3": {{State: "OPEN", Draft: true, Head: rig.heads["3"]}, {State: "OPEN", Head: rig.heads["3"]}, {State: "MERGED", Head: rig.heads["3"]}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"1:false", "1:true", "3:false"}, rig.host.pr.marked(), "the green members are marked ready, and member 1 is a draft again after its head moved")
	assert.ElementsMatch(t, []string{testProject + "|1|hold", testProject + "|2|hold"}, heldOf(rig.writer), "the member that the gate rejected and the member that the hand-off rejected both hold")
}

func TestExampleBatch_AHandOffRoundOfOneGateRejectionAndOneOwnerRejectionHoldsBothMembers(t *testing.T) {
	t.Parallel()

	// Item 3 ends alone in pass 1 and is green. Items 1 and 2 end in pass 2 and are gated together: item 2 is red, and the head of item 1 moves after the gate, so the hand-off rejects it.
	rig := newRoundRig(t, "1 2 3")
	rig.h.opts.MaxConcurrent = 3
	rig.endTogether("1", "2")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: "beef"}},
		"3": {{State: "OPEN", Draft: true, Head: rig.heads["3"]}, {State: "OPEN", Head: rig.heads["3"]}, {State: "MERGED", Head: rig.heads["3"]}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)
	gated := rig.gate.ran()
	require.GreaterOrEqual(t, len(gated), 4, "the gate of item 3, then the union gate of items 1 and 2 and the runs that isolate the red one")
	// One round posts the gate rejection and then the hand-off rejection. Without the gate rejection in the round's list, item 2 still reads as done in the next pass, is gated alone there and holds after item 1.
	assert.Equal(t, []string{testProject + "|2|hold", testProject + "|1|hold"}, heldOf(rig.writer), "the gate rejection and the hand-off rejection of one round both hold, the gate rejection first")
}

// runLogged runs the round of the rig to the end of its chain and returns what the round printed. The gate of each child in lose loses its first runs, and the host proves each loss.
func runLogged(t *testing.T, rig *roundRig, lose map[string]int) string {
	t.Helper()

	rig.h.hosts = provingHosts{rig.hosts}

	engine := rig.engineWith(t, func(deps *Deps) { deps.Gate = &lossGate{gate: deps.Gate, lose: lose} })
	rig.last = engine

	var out lockedBuffer

	engine.logger = slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))

	_, err := rig.runOn(t, engine)
	require.NoError(t, err)

	return out.String()
}

func TestExampleBatch_AHandOffRoundPrintsTheFlakyStepOfAMemberThatPassedItsConfirmRun(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: rig.heads["1"]}, {State: "MERGED", Head: rig.heads["1"]}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}
	rig.gate.flakyAt = []int{1}

	printed := runLogged(t, rig, nil)

	assert.Equal(t, 1, strings.Count(printed, "member 1: the gate failed at command once on its tree and passed on the confirm run"), "the round prints the flaky step of the gate of the union once: %s", printed)
	assert.Equal(t, []string{"1:false"}, rig.host.pr.marked(), "the member that passed its confirm run is marked ready")
	assert.Empty(t, heldOf(rig.writer), "a flaky step holds no member")
}

func TestExampleBatch_AHandOffRoundWithEveryMemberRedPrintsNoFlakyLineAndCountsTheHostLossesOfItsGate(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "2")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{}, reads: map[string]int{}, draftErr: map[bool]error{}}
	rig.gate.loseAt = []int{1}

	// Four losses of the child gate and one of the gate of the union: the fifth is the limit, and only the count of the gate of the union can reach it.
	printed := runLogged(t, rig, map[string]int{"2": 4})

	require.Len(t, rig.questions, 1, "the round ends waiting once")
	assert.Contains(t, rig.questions[0], holdQuestion+"5 host losses", "the loss of the gate of an all-red hand-off reaches the round")
	assert.Empty(t, rig.host.pr.marked(), "no member passed the gate, so no pull request is marked ready")
	assert.Equal(t, []string{testProject + "|2|hold"}, heldOf(rig.writer), "the red member holds")
	assert.NotContains(t, printed, "passed on the confirm run", "no member passed a confirm run")
}

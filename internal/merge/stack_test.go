package merge_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func kids(t *testing.T, base string, numbers ...int) []model.PullRequest {
	t.Helper()

	found := make([]model.PullRequest, len(numbers))
	for i, number := range numbers {
		found[i] = pullJSON(t, map[string]any{"number": number, "baseRefName": base})
	}

	return found
}

// otherKid is an open pull request on the base whose head is in another repository.
func otherKid(t *testing.T, base string, number int) model.PullRequest {
	t.Helper()

	return pullJSON(t, map[string]any{"number": number, "baseRefName": base, "isCrossRepository": true})
}

const otherKidNote = "note: open pull requests of other repositories on the branch of #5: #9. The merge does not wait for them."

func TestStack_AQueuedMergeGoesOnWithAPullRequestOfAnotherRepositoryOnItsBranchAndNamesIt(t *testing.T) {
	t.Parallel()

	q := queued(t, "OPEN")
	q.children = []model.PullRequest{otherKid(t, "feat", 9)}
	result := q.run(queuing())

	assert.Equal(t, merge.Queued, result.Reason, "lines: %v", result.Lines)
	assert.Contains(t, result.Lines, otherKidNote)
}

func TestStack_AQueuedMergeStillRefusesForAChildOfThisRepositoryBesideOneOfAnother(t *testing.T) {
	t.Parallel()

	q := queued(t, "OPEN")
	q.children = append(kids(t, "feat", 7), otherKid(t, "feat", 9))
	result := q.run(queuing())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "is the base of #7, which is not in the stack")
	assert.Empty(t, q.writes, "no queued merge and no merge call")
}

func TestStack_ADirectMergeLeavesAPullRequestOfAnotherRepositoryOnItsBaseAndEndsDone(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = []model.PullRequest{otherKid(t, "feat", 9)}
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, []string{"MergePR 5 " + sha}, w.writes, "no child, so the plain merge call")
	assert.Contains(t, result.Lines, otherKidNote)

	both := newWorld(t)
	both.children = append(kids(t, "feat", 7), otherKid(t, "feat", 9))
	req := request()
	req.Pause = func(context.Context, time.Duration) error {
		base := "main"
		both.children[0].BaseRefName = &base

		return nil
	}
	result = both.run(req)

	assert.Equal(t, merge.Done, result.Stop, "the child moved, and the other one does not hold the merge: %v", result.Lines)
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, both.writes)
}

func TestStack_AnAnswerThatDoesNotSayWhereTheHeadOfAChildIsRefusesBeforeTheMerge(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = []model.PullRequest{pullJSON(t, map[string]any{"number": 7, "baseRefName": "feat", "isCrossRepository": nil})}
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, all(result), "REFUSE: cannot read the open pull requests to check for stacked children")
	assert.Contains(t, all(result), "pull request 7")
	assert.Empty(t, w.writes)
}

func stackCalls(w *world) int {
	count := 0

	for _, call := range w.calls {
		if strings.HasPrefix(call, "StackID") {
			count++
		}
	}

	return count
}

func TestStack_AnOpenChildMakesTheMergeCallDeleteTheBranch(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.retargets = true
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, w.writes, "the only write is the merge call that deletes the branch")
	assert.Equal(t, []string{"--state", "open", "--base", "feat", "--json", "number,baseRefName,isCrossRepository"}, w.listed)
}

// A batch posts the Refusal of a stopped member as its reason, so the stop for a child that the forge left must name the child, the branch and the fix.
func TestStack_AChildThatTheForgeLeavesOnTheBranchStopsTheRunAfterTheMerge(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = append(kids(t, "feat", 7), kids(t, "main", 8)...)
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason, "the merge happened, so a caller must not defer it and merge again")
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, w.writes, "the engine moves nothing itself")
	assert.Contains(t, all(result), "MERGED #5 at "+sha, "the lines of the merge stay in front of the stop")
	assert.Equal(t, []string{
		"STOP: #7 still on the merged branch after the merge of #5. The forge did not move them onto main.",
		"        Retarget each one onto main.",
	}, result.Refusal)
	assert.Equal(t, result.Refusal, result.Lines[len(result.Lines)-len(result.Refusal):], "the lines end with the stop")
}

func TestStack_EveryChildThatTheForgeLeavesIsNamedInOneStop(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7, 8)
	result := w.run(request())

	assert.Equal(t, "STOP: #7 #8 still on the merged branch after the merge of #5. The forge did not move them onto main.", firstOf(result.Refusal))
}

func TestStack_AReplayOfAMergedParentWithAChildLeftOnTheBranchStopsWithTheSameRefusal(t *testing.T) {
	t.Parallel()

	w := mergedWorld(t, intentTime.Add(time.Minute), nil)
	w.children = kids(t, "feat", 7)
	result := w.run(replay())

	assert.Equal(t, merge.Refused, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, merge.TreeProof, result.Reason, "the merge happened, so a caller must not defer it and merge again")
	assert.Equal(t, []string{
		"STOP: #7 still on the merged branch after the merge of #5. The forge did not move them onto main.",
		"        Retarget each one onto main.",
	}, result.Refusal)
	assert.Empty(t, w.writes, "a replay writes nothing")
}

func TestStack_AReplayOfAMergedParentWithNoChildLeftIsDone(t *testing.T) {
	t.Parallel()

	w := mergedWorld(t, intentTime.Add(time.Minute), nil)
	w.children = kids(t, "other", 7)
	result := w.run(replay())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Contains(t, w.calls, "PRList", "the replay reads the children after the merge")
	assert.Empty(t, w.writes)
}

// movedAfter returns a pause that moves each child of the world onto main at its nth call, as a forge that is slow to retarget does. It counts the calls in *calls.
func movedAfter(w *world, nth int, calls *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error {
		*calls = append(*calls, d)

		if len(*calls) == nth {
			base := "main"

			for i := range w.children {
				w.children[i].BaseRefName = &base
			}
		}

		return nil
	}
}

func TestStack_AForgeThatMovesTheChildrenAfterTheMergeCallReturnsEndsDoneWithinTheWait(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)

	var pauses []time.Duration

	req := request()
	req.Pause = movedAfter(w, 2, &pauses)
	result := w.run(req)

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, []time.Duration{2 * time.Second, 2 * time.Second}, pauses, "two waits of two seconds, then the third read finds no child")
	assert.Equal(t, 4, listCalls(w), "the guard read, then three reads after the merge")
}

func TestStack_AForgeThatNeverMovesTheChildrenIsReadThreeTimesThenStops(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)

	var pauses []time.Duration

	req := request()
	req.Pause = movedAfter(w, 99, &pauses)
	result := w.run(req)

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason)
	assert.Len(t, pauses, 2, "the wait is bounded: three reads, two waits")
	assert.Equal(t, 4, listCalls(w))
}

func TestStack_AWaitThatTheContextEndsStopsTheReadOfTheChildren(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)

	req := request()
	req.Pause = func(context.Context, time.Duration) error { return context.Canceled }
	result := w.run(req)

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "STOP: cannot read the open pull requests after the merge of #5, so the move of its children onto main is not proven", firstOf(result.Refusal))
}

func listCalls(w *world) int {
	count := 0

	for _, call := range w.calls {
		if strings.HasPrefix(call, "PRList") {
			count++
		}
	}

	return count
}

// lateList is a forge whose list of pull requests fails from the second read on: the read after the merge.
type lateList struct {
	*world
	reads int
}

func (l *lateList) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	l.reads++
	if l.reads > 1 {
		return nil, errDown
	}

	return l.world.PRList(ctx, limit, args...)
}

func TestStack_AListThatCannotBeReadAfterTheMergeStopsTheRun(t *testing.T) {
	t.Parallel()

	l := &lateList{world: newWorld(t)}
	l.children = kids(t, "feat", 7)
	result := merge.Run(context.Background(), l, request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason)
	assert.Equal(t, "STOP: cannot read the open pull requests after the merge of #5, so the move of its children onto main is not proven", firstOf(result.Refusal))
	assert.Contains(t, all(result), "down", "the error of the forge is in the lines")
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, l.writes)
}

func TestStack_ARunWithNoChildReadsNoListAfterTheMerge(t *testing.T) {
	t.Parallel()

	l := &lateList{world: newWorld(t)}
	result := merge.Run(context.Background(), l, request())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, 1, l.reads, "the list of the guard is the only read")
}

func TestStack_AChildOutsideTheStackOfAQueuedMergeRefusesBeforeTheQueueCall(t *testing.T) {
	t.Parallel()

	q := queued(t, "OPEN")
	q.children = kids(t, "feat", 7, 8)
	q.stacks[8] = "S1"
	result := q.run(queuing())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.NotEqual(t, merge.Queued, result.Reason)
	assert.Equal(t, "REFUSE: #5 is in a native stack and is the base of #7, which is not in the stack. A queued merge does not move them. Put each child into the stack, or rebase it onto main, then run the merge again.", last(result))
	assert.Empty(t, q.writes, "no queued merge and no merge call")
}

func TestStack_ADeleteMergeThatFailsAfterTheMergeLandedGoesOnToTheChildCheck(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.retargets, w.landsAfterError = true, true
	w.fails["MergeAndDeleteBranch"] = true
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Contains(t, result.Lines, "WARN: the merge call for #5 returned an error after the merge landed; the children are read again")
	assert.Equal(t, "main", model.Deref(w.children[0].BaseRefName))
}

func TestStack_ADeleteMergeThatFailsAfterTheMergeLandedStopsOnAChildThatIsLeft(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.landsAfterError = true
	w.fails["MergeAndDeleteBranch"] = true
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason)
	assert.Contains(t, firstOf(result.Refusal), "#7 still on the merged branch")
}

func TestStack_ADeleteMergeThatFailsWithThePullRequestOpenIsATransientRefusal(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.fails["MergeAndDeleteBranch"] = true
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.Transient, result.Reason)
	assert.Equal(t, []string{"REFUSE: the merge call for #5 failed"}, result.Refusal)
	assert.Contains(t, all(result), "down")
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, w.writes)
}

// unreadAfterMerge is a forge whose typed read fails once the merge call ran.
type unreadAfterMerge struct {
	*world
	written bool
}

func (u *unreadAfterMerge) MergeAndDeleteBranch(ctx context.Context, number int, pin string) error {
	u.written = true

	return u.world.MergeAndDeleteBranch(ctx, number, pin)
}

func (u *unreadAfterMerge) PullRead(ctx context.Context, number int) (model.PullFacts, error) {
	if u.written {
		return model.PullFacts{}, errDown
	}

	return u.world.PullRead(ctx, number)
}

func TestStack_ADeleteMergeThatFailsWithTheStateUnreadableIsATransientRefusal(t *testing.T) {
	t.Parallel()

	u := &unreadAfterMerge{world: newWorld(t)}
	u.children = kids(t, "feat", 7)
	u.landsAfterError = true
	u.fails["MergeAndDeleteBranch"] = true
	result := merge.Run(context.Background(), u, request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.Transient, result.Reason, "a state that cannot be read is not MERGED")
	assert.Equal(t, []string{"REFUSE: the merge call for #5 failed"}, result.Refusal)
}

func TestStack_NoChildMeansNoChildStackRead(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	assert.Equal(t, merge.Done, w.run(request()).Stop)
	assert.Equal(t, 1, stackCalls(w), "only the native stack guard of the pull request itself")
}

func TestStack_ARowOnAnotherBaseIsNotAChild(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "other", 7)

	assert.Equal(t, merge.Done, w.run(request()).Stop)
}

func TestStack_AChildInTheSameStackIsNotedAndDoesNotBlock(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.stacks[5], w.stacks[7] = "S", "S"
	result := w.run(request())

	assert.Contains(t, result.Lines, "note: #7 is the next layer of stack S; the forge retargets it when #5 merges")
	assert.NotContains(t, strings.Join(result.Lines, "\n"), "is the base of")
	assert.Contains(t, last(result), "REFUSE: #5 is in stack S", "the native stack guard speaks, not the child guard")
}

func TestStack_AChildInAnotherStackIsLeftToTheDeleteOfAParentInNoStack(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.stacks[7] = "T"
	w.retargets = true
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, w.writes)
}

func TestStack_AChildInNoStackDoesNotLetAParentInAStackMergeWithNoQueue(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7)
	w.stacks[5] = "S"
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "REFUSE: #5 is in stack S", "the native stack guard speaks")
	assert.Empty(t, w.writes)
}

func TestStack_AParentInNoStackMergesOnceForEveryChild(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.children = kids(t, "feat", 7, 8)
	w.retargets = true
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, w.writes)
	assert.NotContains(t, w.calls, "StackID 7", "a parent in no stack reads no child stack")
	assert.NotContains(t, w.calls, "StackID 8", "a parent in no stack reads no child stack")
	assert.Equal(t, 2, stackCalls(w), "the child guard and the native stack guard each read the stack of the pull request itself")
}

func TestStack_AnUnreadableAnswerRefuses(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		over  map[string]any
		child bool
		fail  string
		own   string
		want  string
	}{
		"no branch name":                {over: map[string]any{"headRefName": nil}, want: "REFUSE: cannot read #5's own branch name, so its children cannot be found"},
		"an empty branch name":          {over: map[string]any{"headRefName": ""}, want: "REFUSE: cannot read #5's own branch name, so its children cannot be found"},
		"the list":                      {fail: "PRList", want: "REFUSE: cannot read the open pull requests to check for stacked children"},
		"the stack of the pull request": {child: true, fail: "StackID 5", want: "REFUSE: cannot read which stack #5 is in"},
		"the stack of a child":          {child: true, own: "S", fail: "StackID 7", want: "REFUSE: cannot read which stack #7 is in"},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t).set(t, one.over)
			if one.child {
				w.children = kids(t, "feat", 7)
			}

			w.stacks[5] = one.own
			w.fails[one.fail] = true
			result := w.run(request())

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Equal(t, one.want, last(result))
			assert.Empty(t, w.writes)
		})
	}
}

func TestStack_AFullListRefusesAsCutOff(t *testing.T) {
	t.Parallel()

	numbers := make([]int, 1000)
	for i := range numbers {
		numbers[i] = i + 10
	}

	w := newWorld(t)
	w.children = kids(t, "feat", numbers...)
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "REFUSE: cannot read the open pull requests to check for stacked children", last(result))
	assert.Len(t, result.Lines, 3, "the before line, the forge error and the refusal")
}

func TestStack_NineHundredNinetyNineRowsAreNotCutOff(t *testing.T) {
	t.Parallel()

	numbers := make([]int, 999)
	for i := range numbers {
		numbers[i] = i + 10
	}

	w := newWorld(t)
	w.children = kids(t, "feat", numbers...)
	w.retargets = true
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop, "the list is one short of the limit, so it is whole")
	assert.Equal(t, []string{"MergeAndDeleteBranch 5 " + sha}, w.writes)
}

// firstOf is the first line of a refusal, or empty for a run that did not refuse. An arm that makes a run end Done must turn the test red, not panic it.
func firstOf(lines []string) string {
	if len(lines) == 0 {
		return ""
	}

	return lines[0]
}

// afterMerge is a forge whose list of pull requests runs a step on each read from the second on: the reads after the merge call. The guard makes the first read.
type afterMerge struct {
	*world
	reads int
	step  func(*world)
}

func (f *afterMerge) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	f.reads++

	found, err := f.world.PRList(ctx, limit, args...)
	// The step changes the rows of the world in place. This read keeps the rows as they were when it asked.
	rows := slices.Clone(found)

	if f.reads > 1 {
		f.step(f.world)
	}

	return rows, err
}

func TestStack_ARunWithNoPauseWaitsOnTheClockUntilTheForgeMovesTheChildren(t *testing.T) {
	t.Parallel()

	f := &afterMerge{world: newWorld(t), step: func(w *world) {
		base := "main"

		for i := range w.children {
			w.children[i].BaseRefName = &base
		}
	}}
	f.children = kids(t, "feat", 7)

	req := request()
	req.Pause = nil
	started := time.Now()
	result := merge.Run(context.Background(), f, req)

	assert.Equal(t, merge.Done, result.Stop, "lines: %v", result.Lines)
	assert.GreaterOrEqual(t, time.Since(started), 2*time.Second, "the second read came after the wait of two seconds")
	assert.Equal(t, 3, f.reads, "the guard read, the read that finds the child, and the read after the wait")
}

func TestStack_ARunWhoseContextEndsDuringTheWaitStopsWithTheErrorInTheLines(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	f := &afterMerge{world: newWorld(t), step: func(*world) { cancel() }}
	f.children = kids(t, "feat", 7)

	req := request()
	req.Pause = nil
	result := merge.Run(ctx, f, req)

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason)
	assert.Equal(t, "STOP: cannot read the open pull requests after the merge of #5, so the move of its children onto main is not proven", firstOf(result.Refusal))
	assert.Contains(t, all(result), "wait for the forge to move the children: context canceled")
}

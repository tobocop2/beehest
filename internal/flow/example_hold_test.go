package flow

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// answerMarker is a phrase of the prompt that resumes a lane with the answer to its question.
const answerMarker = "answered your question"

// holdAnswer is the first option of holdNote.
const holdAnswer = "Drop after a day"

// holdingRig is the example rig in which the lane of the kind "plan", "implement" or "fix" writes the note in its output hold. Any other kind writes none. Every review gives the verdict.
// The tracker writer of the rig records the comment and the status of the item.
// A review past the limit writes no output, so a loop that goes on after a hold fails the run at once and does not wait for the owner.
func holdingRig(t *testing.T, kind, note, verdict string, limit int) (*committingRig, *fakeWriter, string) {
	t.Helper()

	return holdingRigResolving(t, kind, note, verdict, limit, "[]")
}

// holdingRigResolving is holdingRig with the text of the output resolved that the lane writes beside its note.
func holdingRigResolving(t *testing.T, kind, note, verdict string, limit int, resolved string) (*committingRig, *fakeWriter, string) {
	t.Helper()

	return holdingRigAnswered(t, kind, note, func(int) string { return verdict }, limit, resolved, false)
}

// holdingRigAnswered is holdingRigResolving with the verdict of each review as a function, and with holdsAgain: when it is true, the lane that the answer resumes writes the note again.
func holdingRigAnswered(t *testing.T, kind, note string, verdicts func(int) string, limit int, resolved string, holdsAgain bool) (*committingRig, *fakeWriter, string) {
	t.Helper()

	base, file := exampleRigLimited(t, verdicts, func(int) string { return "[]" }, func(int) string { return "" }, "", limit)
	rig := newCommittingRig(t, base, implementMarker, fixMarker)
	writer := newFakeWriter()
	rig.h.writer = writer

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := inner(request)

		if holdsInRequest(kind, request, holdsAgain) {
			rig.putOutputs(request.OutputFile, holdOutputs(kind, note, resolved, request.Outputs))
		}

		return done
	}

	return rig, writer, file
}

// holdsInRequest says whether the lane of the kind writes its note in this request: its own request, and the request that resumes it when holdsAgain is true.
func holdsInRequest(kind string, request AgentRequest, holdsAgain bool) bool {
	isFix := strings.Contains(request.Prompt, fixMarker)
	isImplement := strings.Contains(request.Prompt, implementMarker) && !isFix
	resumes := func(call string) bool { return holdsAgain && strings.Contains(request.Call, call) }

	switch kind {
	case "plan":
		return strings.Contains(request.Prompt, planMarker) || resumes(planAnswerCall)
	case "fix":
		return isFix || resumes("fix-answer")
	case "implement":
		return isImplement || resumes("implement-answer")
	}

	return false
}

// holdOutputs is the answer of a lane that writes a note: only the outputs that the table knows. The engine takes the commit subject and body of the lane from its commit, and an empty value here would refuse them.
func holdOutputs(kind, note, resolved string, declared []string) map[string]string {
	clean := map[string]string{"report": cleanLaneReport(kind), "uncaused": "[]", "resolved": resolved, "wontfix": "[]", "hold": note, "pr_title": "", "pr_text": ""}
	answer := map[string]string{}

	for _, name := range declared {
		if value, known := clean[name]; known {
			answer[name] = value
		}
	}

	return answer
}

// answerHoldsWhileRunning runs the item and answers each hold of it with text, until the run ends. A reply that no wait takes is refused and tried again.
func answerHoldsWhileRunning(t *testing.T, h *harness, text string, run func() (ItemResult, error)) (ItemResult, error) {
	t.Helper()

	client := h.client(t, testVersion)
	done := make(chan runOutcome, 1)

	go func() {
		result, err := run()
		done <- runOutcome{result: result, err: err}
	}()

	deadline := time.Now().Add(eventTimeout)

	for {
		select {
		case outcome := <-done:
			return outcome.result, outcome.err
		default:
		}

		if err := client.Reply(testItem, Reply{Text: text}); err != nil && time.Now().After(deadline) {
			t.Fatalf("the run neither ended nor took the answers: %v", err)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func TestExample_AnImplementLaneThatHoldsIsResumedWithTheAnswer(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRigAnswered(t, "implement", holdNote, func(int) string { return "approve" }, designReviewLimit, "[]", false)
	engine := rig.h.engine(t)

	result, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

	require.NoError(t, err, "the owner answered the hold, so the run goes on")

	value := childOf(t, result)
	assert.NotEqual(t, "needs-user", value.Reason, "the run does not end at the hold")
	assert.Len(t, rig.h.forge.opened, 1, "the draft opened after the answer")
	assert.NotEqual(t, -1, agentIndex(rig.agentRig, sweepMarker), "the sweep ran after the answer")

	answered := requestsWith(rig.agentRig, answerMarker)
	require.Len(t, answered, 1, "one agent call carries the answer")
	assert.Equal(t, "sess-1", answered[0].Resume, "the call resumes the session of the implement lane")
	assert.Contains(t, answered[0].Prompt, "## The answer\n\n"+holdAnswer, "the answer, and not the note, reaches the lane as input")
	assert.Equal(t, []string{testProject + "|" + testItem + "|" + testRun + ":implement-hold-note-1|" + holdText + answerCommand(testItem)}, writer.notes, "one comment with the question, each option and the recommendation")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses, "the item is on hold while the run waits and open after the answer")
}

func TestExample_AViolationOfTheImplementCallThatHeldTheItemStillSendsTheLoopToAFix(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRigAnswered(t, "implement", holdNote, func(int) string { return "approve" }, designReviewLimit, "[]", false)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if strings.Contains(request.Prompt, implementMarker) && !strings.Contains(request.Prompt, fixMarker) {
			result.Violations = []string{"bulk-staging: git add -A"}
		}

		return result
	}

	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

	require.NoError(t, err)
	require.Len(t, requestsWith(rig.agentRig, answerMarker), 1, "the held lane was answered once, and the call that answered it broke no rule")
	assert.NotEmpty(t, requestsWith(rig.agentRig, fixMarker), "the violation of the call that held the item reaches the first fix: the resumed call does not hide it")
}

func TestExample_AViolationOfTheFixCallThatHeldTheItemStillSendsTheLoopToAnotherFix(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, "[]", false)
	inner := rig.h.agents.result

	var fixes atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if strings.Contains(request.Prompt, fixMarker) && fixes.Add(1) == 1 {
			result.Violations = []string{"bulk-staging: git add -A"}
		}

		return result
	}

	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

	require.NoError(t, err)
	assert.Len(t, requestsWith(rig.agentRig, fixMarker), 2, "the first fix broke a rule and held the item: the answered fix is not the end, a second fix answers the violation")
}

func TestExampleHold_AnImplementLaneThatWritesNoHoldRunsOnToTheSweepAndTheDraft(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRig(t, "none", "", "approve", designReviewLimit)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Empty(t, writer.notes, "an empty hold writes no comment")
	assert.Empty(t, writer.statuses, "an empty hold sets no status")
	assert.NotEqual(t, -1, agentIndex(rig.agentRig, sweepMarker), "the sweep ran")
	assert.Len(t, rig.h.forge.opened, 1, "the draft opened")
}

func TestExample_AFixLaneThatHoldsIsResumedWithTheAnswerAndTheLoopGoesOn(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, "[]", false)
	engine := rig.h.engine(t)

	result, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

	require.NoError(t, err, "the owner answered the hold of the fix, so the loop goes on")
	assert.NotEqual(t, "needs-user", childOf(t, result).Reason, "the run does not end at the hold")

	answered := requestsWith(rig.agentRig, answerMarker)
	require.Len(t, answered, 1, "one agent call carries the answer")
	assert.Equal(t, "sess-1", answered[0].Resume, "the call resumes the session of the fix lane")
	assert.Contains(t, answered[0].Prompt, "## The answer\n\n"+holdAnswer, "the answer, and not the note, reaches the lane as input")
	assert.Len(t, requestsWith(rig.agentRig, fixMarker), 1, "the wait starts no second fix: the loop counts one fix")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses, "the item is on hold while the run waits and open after the answer")
}

func TestExample_ALaneThatHoldsAgainAndAgainIsRefusedAtTheBound(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingRigAnswered(t, kind, holdNote, changesThrough(1), designReviewLimit, "[]", true)
			engine := rig.h.engine(t)

			_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

			require.Error(t, err)
			assert.Contains(t, err.Error(), "REFUSE:")
			assert.Contains(t, err.Error(), "3 times", "the refusal names the count")
			assert.Len(t, requestsWith(rig.agentRig, answerMarker), 3, "the lane was answered three times")
			require.Len(t, writer.notes, 3, "the fourth note starts no hold")

			for n, note := range writer.notes {
				assert.Contains(t, note, fmt.Sprintf("|%s:%s-hold-note-%d|", testRun, kind, n+1), "each question has its own comment")
			}
		})
	}
}

// holdAttributedNote is a note whose recommendation holds a line of the attribution that no comment of the example may carry.
const holdAttributedNote = `{"question":"Should the cache drop old entries?","options":["Drop after a day","Keep them for ever"],"recommendation":"Drop after a day.\nCo-Authored-By: Claude"}`

func TestExampleHold_ANoteWithAnAttributionLineIsRefusedAndWritesNoCommentAndNoStatus(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingRig(t, kind, holdAttributedNote, "changes", 1)

			_, err := runPipeline(rig.h.engine(t), file)

			require.Error(t, err, "the %s lane wrote an attribution line in its note, so the comment must be refused", kind)
			assert.Contains(t, err.Error(), "forbidden pattern")
			assert.Empty(t, writer.notes, "a refused comment is not written")
			assert.Empty(t, writer.statuses, "the item is not put on hold when the comment is refused")
		})
	}
}

// The loop reads the lane that lane_answers returns, not the lane that asked: the first fix names an id that the ledger lacks, and the resumed fix names none.
// The prompt of the answered call carries the note that lane_asks read.
func TestReviewFix_LaneAnswersIsCalledWithTheNoteAndItsResultReplacesTheFix(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, `["no-such-id"]`, false)
	engine := rig.h.engine(t)

	result, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

	require.NoError(t, err, "the fix that asked is replaced by the resumed fix before the ledger reads its outputs, so an id that the first fix names wrongly does not stop the item")
	assert.NotEqual(t, "needs-user", childOf(t, result).Reason)
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses)

	answered := requestsWith(rig.agentRig, answerMarker)
	require.Len(t, answered, 1)
	assert.Contains(t, answered[0].Prompt, "Should the cache drop old entries?", "the note of the fix reaches the call that resumes it")
}

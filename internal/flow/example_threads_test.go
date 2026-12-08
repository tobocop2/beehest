package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// threadsPull is the number that the fake forge gives the feedback of the pull request of the threads tests.
const threadsPull = 7

// unresolvedThreads is two open threads of one reviewer: t1 on a line and t2 on another file.
func unresolvedThreads() PullFeedback {
	return PullFeedback{Number: threadsPull, Threads: []model.Thread{
		{ID: "t1", Path: "a.go", Line: 3, Comments: []model.ThreadNote{{Author: "alice"}}},
		{ID: "t2", Path: "b.go", Line: 9, Comments: []model.ThreadNote{{Author: "alice"}}},
	}}
}

// answerThreadsQuestion runs the pipeline of the example with a forge that holds the threads, answers the wait threads-answered with `answer`, and returns the outcome.
func answerThreadsQuestion(t *testing.T, rig *agentRig, file, answer string) runOutcome {
	t.Helper()

	client := rig.h.client(t, testVersion)
	done := make(chan runOutcome, 1)
	engine := rig.h.engine(t)

	go func() {
		result, err := runPipeline(engine, file)
		done <- runOutcome{result: result, err: err}
	}()

	waitOn(t, waiting[struct{}]{what: "the run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: answer}) == nil, nil
	}})

	return receive(t, done)
}

func TestExample_AnApprovedHeadResolvesTheThreadsThatTheOwnerNamesAndNoOther(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.forge.feedback = unresolvedThreads()
	rig.h.forge.resolveChanged = true

	outcome := answerThreadsQuestion(t, rig, file, "t1")

	require.NoError(t, outcome.err)
	assert.Equal(t, []string{testProject + "|" + testItem + "|7|t1"}, rig.h.forge.resolved, "the owner named t1, so t1 is resolved and t2 stays open")
	assert.True(t, childOf(t, outcome.result).Approved, "the answer does not change the verdict that the child returns")
}

func TestExample_AnAnswerThatNamesNoThreadResolvesNone(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.forge.feedback = unresolvedThreads()
	rig.h.forge.resolveChanged = true

	outcome := answerThreadsQuestion(t, rig, file, "none")

	require.NoError(t, outcome.err)
	assert.Empty(t, rig.h.forge.resolved, "no id in the answer, so no thread is resolved")
}

func TestExample_AnApprovedHeadOfAPullRequestWithNoUnresolvedThreadAsksNothing(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "a run that asked a question would wait for an answer that nobody gives")
	assert.True(t, childOf(t, result).Approved)
	assert.Len(t, rig.h.forge.feedbackAsked, 1, "the lane read the threads once, and the library read none because the lane asked nothing")
	assert.Empty(t, rig.h.forge.resolved)
}

package flow

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// threadsPull is the number that the fake forge gives the feedback of the pull request of the threads tests.
const threadsPull = 7

// threadsCommentText is the text of the first comment of each thread. No question of the lane may hold it.
const threadsCommentText = "the-text-of-a-review-comment-7f3a91"

// unresolvedThreads is two open threads of one reviewer: t1 on a line and t2 on another file. Each first comment holds the text threadsCommentText.
func unresolvedThreads() PullFeedback {
	note := model.ThreadNote{Author: "alice", Association: model.AssociationOwner, Text: threadsCommentText} // an owner comment keeps its text in the result of pr_feedback, so only the lane keeps it out of the question

	return PullFeedback{Number: threadsPull, Threads: []model.Thread{
		{ID: "t1", Path: "a.go", Line: 3, Comments: []model.ThreadNote{note}},
		{ID: "t2", Path: "b.go", Line: 9, Comments: []model.ThreadNote{note}},
	}}
}

// lockedBuffer is a log sink that the run and the test read and write at the same time.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// openQuestion is the question that the open run of the test item asks, or an empty text when it asks nothing.
func openQuestion(t *testing.T, client *Client) string {
	t.Helper()

	infos, err := client.Status()
	require.NoError(t, err)

	for _, info := range infos {
		if info.Question != "" {
			return info.Question
		}
	}

	return ""
}

// threadsAnswered is what a run of the pipeline of the example shows after its owner answered the question about the threads.
type threadsAnswered struct {
	question string
	log      string
	outcome  runOutcome
}

// answerThreadsQuestion runs the pipeline of the example with a forge that holds the threads, reads the question that the run asks, answers it with `answer`, and returns the outcome and the log.
func answerThreadsQuestion(t *testing.T, rig *agentRig, file, answer string) threadsAnswered {
	t.Helper()

	client := rig.h.client(t, testVersion)
	done := make(chan runOutcome, 1)
	engine := rig.h.engine(t)

	var out lockedBuffer

	engine.logger = slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))

	go func() {
		result, err := runPipeline(engine, file)
		done <- runOutcome{result: result, err: err}
	}()

	var question string

	waitOn(t, waiting[struct{}]{what: "the run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		if question == "" {
			question = openQuestion(t, client)
		}

		return struct{}{}, question != "" && client.Reply(testItem, Reply{Text: answer}) == nil, nil
	}})

	outcome := receive(t, done)

	return threadsAnswered{question: question, log: out.String(), outcome: outcome}
}

// threadsRig is the rig of the example with an approving review, a forge that holds the two open threads, and a resolve that writes.
func threadsRig(t *testing.T) (*agentRig, string) {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.forge.feedback = unresolvedThreads()
	rig.h.forge.resolveChanged = true

	return rig, file
}

func TestExample_AnApprovedHeadResolvesTheThreadsThatTheOwnerNamesAndNoOther(t *testing.T) {
	t.Parallel()

	rig, file := threadsRig(t)

	got := answerThreadsQuestion(t, rig, file, "t1")

	require.NoError(t, got.outcome.err)
	assert.Equal(t, []string{testProject + "|" + testItem + "|7|t1"}, rig.h.forge.resolved, "the owner named t1, so t1 is resolved and t2 stays open")
	assert.True(t, childOf(t, got.outcome.result).Approved, "the answer does not change the verdict that the child returns")
}

func TestExample_AnAnswerThatListsEveryThreadResolvesEachOfThem(t *testing.T) {
	t.Parallel()

	rig, file := threadsRig(t)

	got := answerThreadsQuestion(t, rig, file, "t2 t1")

	require.NoError(t, got.outcome.err)
	assert.Equal(t, []string{testProject + "|" + testItem + "|7|t1", testProject + "|" + testItem + "|7|t2"}, rig.h.forge.resolved, "both named threads are resolved, in the order of the read")
}

func TestExample_TheQuestionNamesEachThreadByIdPathAndLineAndHoldsNoCommentText(t *testing.T) {
	t.Parallel()

	rig, file := threadsRig(t)

	got := answerThreadsQuestion(t, rig, file, "t1")

	require.NoError(t, got.outcome.err)
	assert.Contains(t, got.question, "t1 a.go:3", "the question names the first thread by id, path and line")
	assert.Contains(t, got.question, "t2 b.go:9", "the question names the second thread by id, path and line")
	assert.Contains(t, got.question, "ids", "the question asks for ids only")
	assert.NotContains(t, got.question, threadsCommentText, "the text of a review comment is not in the question")
}

func TestExample_AnAnswerWithAWordThatIsNoThreadIdResolvesNoThreadAndSaysSoInTheLog(t *testing.T) {
	t.Parallel()

	rig, file := threadsRig(t)

	got := answerThreadsQuestion(t, rig, file, "all but t2")

	require.NoError(t, got.outcome.err)
	assert.Empty(t, rig.h.forge.resolved, "the answer is free text, so t1 is not resolved, and t2 is not resolved either")
	assert.Contains(t, got.log, "answer_threads: the answer holds 2 words that are no thread id (all, but)", "the log says why no thread is resolved")
}

func TestExample_AnAnswerOfOnlySpacesResolvesNoThreadAndWritesNoLogLine(t *testing.T) {
	t.Parallel()

	rig, file := threadsRig(t)

	got := answerThreadsQuestion(t, rig, file, "   ")

	require.NoError(t, got.outcome.err)
	assert.Empty(t, rig.h.forge.resolved, "an answer with no word is an empty list, as the answer of a timed out wait is")
	assert.NotContains(t, got.log, "answer_threads:", "an empty list is no word that is no id")
}

func TestExample_AnApprovedHeadOfAPullRequestWithNoUnresolvedThreadAsksNothing(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	result, err := runPipelineWithin(t, rig.h.engine(t), file, stopLoopBound)

	require.NoError(t, err, "a run that asked a question would wait for an answer that nobody gives")
	assert.True(t, childOf(t, result).Approved)
	assert.Len(t, rig.h.forge.feedbackAsked, 1, "the lane read the threads once, and the library read none because the lane asked nothing")
	assert.Empty(t, rig.h.forge.resolved)
}

// holdAfterApproval is the text that stands in the file of the first start in place of the question about the threads. The run waits there, past the approval comment.
const holdAfterApproval = "        wait(name = \"hold-after-approval\", question = \"hold after the approval\")\n"

// threadsGuard is the lines of the example that the first start replaces: the guard of the patched call, and the call.
const threadsGuard = "        if patched(\"answer-threads\"):\n            answer_threads(draft.number)\n"

func TestExample_AnOpenRunThatPassedTheApprovalCommentReplaysWithoutTheQuestionAboutTheThreads(t *testing.T) {
	t.Parallel()

	rig, file := threadsRig(t)
	h := rig.h

	current, err := os.ReadFile(filepath.Clean(file))
	require.NoError(t, err)

	// Both files hold the wait after the guard point. The first start has no guard, so its run passes the point with no marker.
	old := strings.Replace(string(current), threadsGuard, holdAfterApproval, 1)
	require.NotEqual(t, string(current), old, "the example holds the guarded call")
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the example copy of this test

	resumed := strings.Replace(string(current), threadsGuard, threadsGuard+holdAfterApproval, 1)

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	in, err := pinnedInput(first.checker, testItem, testProject, file, modeOff())
	require.NoError(t, err)

	in.Entry = "pipeline"

	go func() { _, _ = first.run(in) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	client := h.client(t, testVersion)

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return openQuestion(t, client) == "hold after the approval" }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)

	require.NoError(t, os.WriteFile(file, []byte(resumed), 0o600)) //nolint:gosec // the example copy of this test

	resumer := h.client(t, testVersion)
	require.NoError(t, resumer.ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		return openQuestion(t, resumer) == "hold after the approval" && resumer.Reply(testItem, Reply{Text: "go"}) == nil
	}))

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)

	names := stepNamesOf(t, engine, testRun)

	assert.Zero(t, countPrefixed(names, "DBOS.patch-answer-threads"), "a run that passed the point records no marker: %v", names)
	assert.Zero(t, countPrefixed(names, "pr_feedback:threads-list"), "a run that passed the point reads no threads: %v", names)
	assert.Empty(t, h.forge.feedbackAsked, "the forge was asked for no threads, though it holds two open ones")
	assert.Empty(t, h.forge.resolved)
}

package flow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// interruptedAfterTheDeadlineIsRecorded runs the file until the wait has recorded its deadline, then stops the engine as a crash would.
func interruptedAfterTheDeadlineIsRecorded(t *testing.T, h *harness, file string) {
	t.Helper()

	stopCtx, stop := context.WithCancel(t.Context())
	engine, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	ended := make(chan error, 1)

	go func() {
		_, runErr := engine.RunFile(testItem, testProject, file, modeOff())
		ended <- runErr
	}()

	waitOn(t, waiting[struct{}]{what: "the wait to record its deadline", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		steps, stepsErr := dbos.GetWorkflowSteps(engine.ctx, testRun)

		return struct{}{}, stepsErr == nil && hasStep(steps, "DBOS.sleep"), nil
	}})

	stop()
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, ended), "the stopped engine ends the run")
}

// recordedWaitDeadlines reads the deadline of each wait that the run holds, in step order.
func recordedWaitDeadlines(t *testing.T, engine *Engine) []int64 {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var deadlines []int64

	for _, step := range steps {
		text, ok := step.Output.(string)
		if !ok || step.StepName != deadlineStep {
			continue
		}

		var millis int64

		require.NoError(t, json.Unmarshal([]byte(text), &millis))

		deadlines = append(deadlines, millis)
	}

	return deadlines
}

// stepOutputOf returns the recorded output of the first step of the test run with the name, or "" when the run has no such step.
func stepOutputOf(t *testing.T, engine *Engine, name string) string {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun, dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	for _, step := range steps {
		if step.StepName == name {
			return fmt.Sprint(step.Output)
		}
	}

	return ""
}

func hasStep(steps []dbos.StepInfo, name string) bool {
	for _, step := range steps {
		if step.StepName == name {
			return true
		}
	}

	return false
}

// resumedWithDeadlineAt crashes a run that waits an hour, moves the deadline that DBOS recorded to offset from now, and starts a new engine.
// A wait that took the whole hour again would fail the bound, so the outcome shows that the recorded deadline decides.
func resumedWithDeadlineAt(t *testing.T, offset time.Duration) error {
	t.Helper()

	return resumedFlowWithDeadlineAt(t, newHarness(t), formatWaitFlow("1h"), offset)
}

// resumedFlowWithDeadlineAt crashes a run of the flow on the harness after its wait or sleep has recorded a deadline, moves that deadline to offset from now, starts a new engine and returns the outcome of the resumed run.
func resumedFlowWithDeadlineAt(t *testing.T, h *harness, flow string, offset time.Duration) error {
	t.Helper()

	file := writeFlow(t, flow)
	interruptedAfterTheDeadlineIsRecorded(t, h, file)

	encoded := base64.StdEncoding.EncodeToString([]byte(strconv.FormatInt(time.Now().Add(offset).UnixMilli(), 10)))
	_, err := sqlOf(t, h).ExecContext(t.Context(), "UPDATE operation_outputs SET output = ? WHERE workflow_uuid = ? AND function_name = 'DBOS.sleep'", encoded, testRun)
	require.NoError(t, err)

	next := h.engine(t)
	done := make(chan error, 1)

	go func() {
		_, runErr := next.RunFile(testItem, testProject, file, modeOff())
		done <- runErr
	}()

	return waitOn(t, waiting[error]{what: "the resumed wait to end at the recorded deadline", run: runOfEngine(t, next), ch: done})
}

func formatWaitFlow(timeout string) string {
	return "def main(item):\n    r = wait(name = \"ask\", question = \"What now?\", timeout = \"" + timeout + "\")\n    if r.timed_out:\n        fail(\"TIMED OUT\")\n"
}

func TestWait_AResumeAfterTheDeadlineTimesOutAtOnce(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, resumedWithDeadlineAt(t, -time.Second), "TIMED OUT")
}

func TestWait_AResumeBeforeTheDeadlineWaitsOnlyForTheTimeLeft(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, resumedWithDeadlineAt(t, 5*time.Second), "TIMED OUT")
}

func TestWait_AResumeOfARunWhoseWaitTimedOutWaitsAgainUntilAFreshDeadline(t *testing.T) {
	t.Parallel()

	answeredAfterAResume(t, "", Reply{Text: "go on"})
}

func TestWait_AResumeOfARunWhoseWaitOfPeopleHeardNoVoiceWaitsAgainUntilAFreshDeadline(t *testing.T) {
	t.Parallel()

	answeredAfterAResume(t, `, to = ["ana", "bo"], via = 9, quorum = 2`, Reply{From: "ana", Text: "go on"}, Reply{From: "bo", Text: "go on"})
}

func TestWait_AResumeOfARunWhoseWaitWithChoicesGotNoAnswerWaitsAgainUntilAFreshDeadline(t *testing.T) {
	t.Parallel()

	answeredAfterAResume(t, `, choices = ["go on", "stop"]`, Reply{Text: "go on"})
}

// answeredAfterAResume runs a wait of one hour with the keywords given, moves the clock of the engine past the deadline so that the wait times out, resumes the run
// and sends the replies to the reopened wait. The run must end well: the reopened wait records a fresh deadline and does not replay the one that passed.
// The clock is the clock of the test, so no wait of the run ends on elapsed time.
func answeredAfterAResume(t *testing.T, keywords string, replies ...Reply) {
	t.Helper()

	clk := newRemindClock(time.Now())
	h := newHarness(t)
	h.oldBuild()
	h.reading = clk.now
	// The agent step comes first, so the resume does not go back to the start mark of the run.
	h.flowIs(t, "def main(item):\n    agent(name = \"work\", prompt = \"prompts/work.md\", model = \"m\")\n"+
		"    r = wait(name = \"ask\", question = \"What now?\", timeout = \"1h\""+keywords+")\n    if r.timed_out:\n        fail(\"TIMED OUT\")\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)

	done := runInBackground(engine, testItem)
	stepRecorded(t, engine, deadlineStep)

	// The receive holds the time left on the clock of the engine. An end notice makes it read the clock again, and the deadline has passed.
	clk.advance(2 * time.Hour)
	require.NoError(t, endNotice(engine.ctx, testRun, "wake-first-wait"))
	first := waitOn(t, waiting[runOutcome]{what: "the first wait to time out, as the clock passed its deadline", run: runOfEngine(t, engine), ch: done})
	require.ErrorContains(t, first.err, "TIMED OUT")

	// The resume drops the receive that timed out with its sleep. The answer goes out once the reopened wait has started its receive again.
	handle := resumeRun(t, engine, client)
	waitOn(t, inASleep(t, engine))
	waitOn(t, ownerAsks(t, h))
	assert.Equal(t, []int64{clk.at().Add(time.Hour).UnixMilli()}, recordedWaitDeadlines(t, engine), "the reopened wait recorded a fresh deadline of one hour from the clock of the test")

	for _, reply := range replies {
		require.NoError(t, client.Reply(testItem, reply), "the resumed run waits for an answer again")
	}

	_, err := resultOfWatchedHandle(t, handle, runOfEngine(t, engine))
	require.NoError(t, err, "the answer reaches the resumed wait before its fresh deadline")
	require.Len(t, h.agents.seen(), 1, "the steps before the wait keep their results")
}

func TestWait_ARecordedWaitWithoutTimedOutReplays(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, "def main(item):\n    r = wait(name = \"ask\", question = \"What now?\")\n    if r.answer != \"go on\":\n        fail(\"WRONG ANSWER\")\n")
	h.life.failing["release"] = true
	engine := h.engine(t)
	client := h.client(t, testVersion)
	run := runOfEngine(t, engine)

	done := make(chan runOutcome, 1)

	go func() {
		result, err := engine.RunFile(testItem, testProject, file, modeOff())
		done <- runOutcome{result: result, err: err}
	}()

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, client.Reply(testItem, Reply{Text: "go on"}))

	first := waitOn(t, waiting[runOutcome]{what: "the first run to end at the release that fails", run: run, ch: done})
	require.ErrorContains(t, first.err, "release")

	dropTimedOutFromTheRecord(t, h)

	h.life.mu.Lock()
	h.life.failing["release"] = false
	h.life.mu.Unlock()

	_, err := resultOfWatchedHandle(t, resumeRun(t, engine, client), run)

	require.NoError(t, err)
}

// forgeWaitFlow runs an agent step, then a wait of one hour for a comment of ana on item 7. The agent step comes first, so a resume does not go back to the start mark of the run.
const forgeWaitFlow = "def main(item):\n    agent(name = \"work\", prompt = \"prompts/work.md\", model = \"m\")\n" +
	"    r = wait(name = \"ask\", question = \"Ship it?\", to = [\"ana\"], via = 7, quorum = 1, timeout = \"1h\")\n    if r.timed_out:\n        fail(\"TIMED OUT\")\n"

// refusePollRecord makes the store refuse the record of each read of the comments of the test run, as a crash between the read and its record does.
func refusePollRecord(t *testing.T, h *harness) {
	t.Helper()

	trigger := fmt.Sprintf("CREATE TRIGGER refuse_poll BEFORE INSERT ON operation_outputs WHEN NEW.workflow_uuid = '%s' AND NEW.function_name = '%s' AND NEW.error IS NULL BEGIN SELECT RAISE(ABORT, 'the store refused the record'); END", testRun, waitPollStep)
	_, err := sqlOf(t, h).ExecContext(t.Context(), trigger)
	require.NoError(t, err)
}

// allowPollRecord removes the refusal that refusePollRecord made.
func allowPollRecord(t *testing.T, h *harness) {
	t.Helper()

	_, err := sqlOf(t, h).ExecContext(t.Context(), "DROP TRIGGER refuse_poll")
	require.NoError(t, err)
}

func TestWait_AResumeOfAWaitWhoseReadOfCommentsFailedWaitsAgainUntilAFreshDeadline(t *testing.T) {
	t.Parallel()

	start := time.Now()
	clk := newRemindClock(start)
	h := newHarness(t)
	h.flowIs(t, forgeWaitFlow)
	engine := remindEngine(t, h, clk)
	client := h.client(t, testVersion)
	run := runOfEngine(t, engine)
	refusePollRecord(t, h)

	first := waitOn(t, waiting[runOutcome]{what: "the first read of the comments to fail the run", run: run, ch: runInBackground(engine, testItem)})
	require.Error(t, first.err, "the store refused the record of the read")
	assert.Equal(t, []int64{start.Add(time.Hour).UnixMilli()}, recordedWaitDeadlines(t, engine), "the first run recorded a deadline of one hour from the clock of the test")

	allowPollRecord(t, h)
	clk.advance(30 * time.Minute)

	// The comment is written before the resume, so a resume that reads the mark of the wait again sees it at or below the mark, and counts nothing.
	// Such a run polls on, and neither ends nor parks. The wait therefore ends at once when the recorded mark of the wait changes.
	markBefore := stepOutputOf(t, engine, waitMarkStep)
	require.NotEmpty(t, markBefore, "the first run recorded the mark of the wait")

	h.forge.say(7, "ana", "go on")

	handle := resumeRun(t, engine, client)
	got := make(chan runOutcome, 1)

	go func() {
		result, resultErr := handle.GetResult(dbos.WithHandlePollingInterval(storePoll))
		got <- runOutcome{result: result, err: resultErr}
	}()

	ended := waitOn(t, waiting[runOutcome]{what: "the resumed run to end, or its mark to change", run: run, ch: got, read: func() (runOutcome, bool, error) {
		mark := stepOutputOf(t, engine, waitMarkStep)

		return runOutcome{}, mark != "" && mark != markBefore, nil
	}})

	require.Equal(t, markBefore, stepOutputOf(t, engine, waitMarkStep), "the resumed wait keeps the mark that it recorded, so the comment written after the mark counts")
	require.NoError(t, ended.err, "the comment reaches the resumed wait before its fresh deadline")
	require.Len(t, h.agents.seen(), 1, "the steps before the wait keep their results")
	assert.Equal(t, []int64{start.Add(90 * time.Minute).UnixMilli()}, recordedWaitDeadlines(t, engine), "the resumed wait recorded a fresh deadline of one hour from the clock at the resume")
}

func TestWait_AStallNamesTheDeadlineOfTheRunAndTheDeadlineThatTheWaitExpects(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    wait(name = \"ask\", question = \"What now?\", timeout = \"1h\")\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	bound := time.Now()

	var parked string

	// No run is watched: the run parks on purpose, and the stall check would fail the wait for the park that the test reads.
	waitOn(t, waiting[struct{}]{what: "the run to park in its receive window", read: func() (struct{}, bool, error) {
		parked = runOfClient(t, client).parked(bound)

		return struct{}{}, parked != "", nil
	}})

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun, dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	wake, ok := windowEnd(steps[len(steps)-1].Output)
	require.True(t, ok, "the last step of the parked run is its receive window")

	assert.Contains(t, parked, "until "+wake.Format(time.RFC3339), "the message names the deadline that the run holds")
	assert.Contains(t, parked, "the bound "+bound.Format(time.RFC3339)+" of the wait", "the message names the deadline that the wait expects")

	require.NoError(t, client.Reply(testItem, Reply{Text: "go on"}))
	require.NoError(t, waitOn(t, waiting[runOutcome]{what: "the run to end with the answer", run: runOfClient(t, client), ch: done}).err)
}

// dropTimedOutFromTheRecord rewrites the stored wait step as a build before timed_out recorded it.
func dropTimedOutFromTheRecord(t *testing.T, h *harness) {
	t.Helper()

	db := sqlOf(t, h)

	var stored string

	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT output FROM operation_outputs WHERE workflow_uuid = ? AND function_name = 'wait:ask#1'", testRun).Scan(&stored))

	raw, err := base64.StdEncoding.DecodeString(stored)
	require.NoError(t, err)

	var record struct {
		Outputs map[string]any `json:"outputs"`
	}

	require.NoError(t, json.Unmarshal(raw, &record))
	require.Contains(t, record.Outputs, "timed_out")
	delete(record.Outputs, "timed_out")

	rewritten, err := json.Marshal(record)
	require.NoError(t, err)

	_, err = db.ExecContext(t.Context(), "UPDATE operation_outputs SET output = ? WHERE workflow_uuid = ? AND function_name = 'wait:ask#1'", base64.StdEncoding.EncodeToString(rewritten), testRun)
	require.NoError(t, err)
}

package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outsideRun is a script on the context of the engine, which is no workflow. A recorded step, an event and a sleep refuse there,
// so each call below meets the failure of the store that the run would meet, and the test sees whether the wait passes that failure on.
func outsideRun(t *testing.T) (*script, *harness) {
	t.Helper()

	h := newHarness(t)
	engine := idleEngine(t, h)

	return &script{e: engine, ctx: engine.ctx, in: ItemInput{Item: testItem, Project: testProject}}, h
}

func peoplePlan() waitPlan {
	return waitPlan{question: "Ship it?", id: "w1", deadline: time.Hour, via: 7, asked: Asked{From: []string{"ana"}, Quorum: 1}}
}

func TestWaitForge_AFailureOfTheStoreEndsEachStageOfTheWaitWithThatFailure(t *testing.T) {
	t.Parallel()

	run, h := outsideRun(t)
	plan := peoplePlan()

	_, err := run.hearPeople(plan)
	require.Error(t, err, "the patch of the wait cannot be recorded")
	assert.NotContains(t, err.Error(), "before `via`", "a failed patch is the failure of the store, and not an older record that names a forge item")

	_, err = run.openMark(&plan)
	require.Error(t, err, "the id of the wait cannot be recorded")

	_, err = run.askForge(plan, 0, newTally())
	require.Error(t, err, "the ask event cannot be shown")

	_, err = run.endAsk(plan, &Asked{})
	require.Error(t, err, "the end of the deadline cannot be recorded")

	_, err = run.pollForge(plan, 0, schedule{}, &Asked{From: []string{"ana"}, Quorum: 1, Via: 7}, newTally())
	require.Error(t, err, "the sleep before a read cannot be recorded")

	assert.Zero(t, h.forge.talkRead(), "a stage that failed reads no comment")
}

func TestWaitForge_AFailureToShowACountedAnswerEndsTheRead(t *testing.T) {
	t.Parallel()

	run, _ := outsideRun(t)
	plan := peoplePlan()
	asked := plan.asked
	count := newTally()

	err := run.takeRead(forgeRead{Counted: []forgeVoice{{Name: "ana", Login: "ana", Comment: 5, Text: "yes"}}}, plan, schedule{}, &asked, count)

	require.Error(t, err, "the event that shows who answered cannot be set")
	assert.Equal(t, "yes", count.answers["ana"], "the answer is counted before it is shown")
	assert.Equal(t, 5, int(count.verified["ana"].Comment))
}

func TestWaitForge_AFailureToRecordAnOwedReminderEndsTheRead(t *testing.T) {
	t.Parallel()

	run, _ := outsideRun(t)
	end := time.Now()
	asked := Asked{From: []string{"ana"}}

	err := run.remindOwed(end.UnixMilli(), remindersOf(end, time.Hour, []float64{0.5}), &asked)

	require.Error(t, err, "the step of the reminder cannot be recorded")
	assert.Zero(t, asked.Reminded, "a reminder that was not recorded is not counted as sent")
}

package flow

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// viaRemindFlow is a wait on the forge route with a deadline and two reminders. A comment of bo ends it, and the deadline makes it fail.
const viaRemindFlow = `def main(item):
    r = wait(name = "ask", question = "Ship it?", to = ["ana", "bo"], via = 7, quorum = 1, timeout = "1h", remind = [0.5, 0.9])
    if r.timed_out:
        fail("TIMED OUT")
    if r.answers != {"bo": "yes"}:
        fail("WRONG " + str(r.answers))
`

// viaRemindExpiryFlow is the same wait, and the deadline is the end that the test expects.
const viaRemindExpiryFlow = `def main(item):
    r = wait(name = "ask", question = "Ship it?", to = ["ana", "bo"], via = 7, quorum = 1, timeout = "1h", remind = [0.5, 0.9])
    if not r.timed_out:
        fail("NOT TIMED OUT")
`

// viaRemindOpened starts the wait on the clock of the test and returns when status shows the next reminder.
func viaRemindOpened(t *testing.T, h *harness, clk *remindClock, text string) (*Engine, *Client, <-chan runOutcome) {
	t.Helper()

	h.flowIs(t, text)

	engine := remindEngine(t, h, clk)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the run to show its next reminder", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		a := askedNow(t, client)

		return struct{}{}, a != nil && !a.NextRemind.IsZero(), nil
	}})

	return engine, client, done
}

func TestWaitForge_AReminderIsSentWhenItFallsDueAndTheNextOneIsShown(t *testing.T) {
	t.Parallel()

	start := time.Now()
	clk := newRemindClock(start)
	h := newHarness(t)
	engine, client, done := viaRemindOpened(t, h, clk, viaRemindFlow)

	first := askedNow(t, client)
	assert.WithinDuration(t, start.Add(30*time.Minute), first.NextRemind, time.Second)
	assert.Equal(t, 2, first.Reminders)
	assert.Zero(t, first.Reminded)

	clk.advance(35 * time.Minute)

	waitOn(t, waiting[struct{}]{what: "the run to send one reminder", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, remindedIs(t, client, 1), nil }})
	assert.WithinDuration(t, start.Add(54*time.Minute), askedNow(t, client).NextRemind, time.Second)

	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{remindStepPrefix + "1"}, remindSteps(t, client))
}

func TestWaitForge_ALateReadSendsEachOwedReminderOnceInOrder(t *testing.T) {
	t.Parallel()

	clk := newRemindClock(time.Now())
	h := newHarness(t)
	engine, client, done := viaRemindOpened(t, h, clk, viaRemindFlow)

	clk.advance(59 * time.Minute)

	waitOn(t, waiting[struct{}]{what: "the run to send two reminders", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, remindedIs(t, client, 2), nil }})
	assert.True(t, askedNow(t, client).NextRemind.IsZero(), "no reminder is left")

	afterReads(t, h, 3)

	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{remindStepPrefix + "1", remindStepPrefix + "2"}, remindSteps(t, client), "each reminder once, and later reads repeat none")
}

func TestWaitForge_TheDeadlineActsAfterTheOwedReminders(t *testing.T) {
	t.Parallel()

	clk := newRemindClock(time.Now())
	h := newHarness(t)
	_, client, done := viaRemindOpened(t, h, clk, viaRemindExpiryFlow)

	clk.advance(2 * time.Hour)

	require.NoError(t, receive(t, done).err, "the wait times out")

	records, err := client.records(onlyRun(t, client).ID)
	require.NoError(t, err)

	var names []string

	for _, record := range records {
		names = append(names, record.StepName)
	}

	first, second, polled := slices.Index(names, remindStepPrefix+"1"), slices.Index(names, remindStepPrefix+"2"), slices.Index(names, waitPollStep)
	require.GreaterOrEqual(t, first, 0, "the late read owes both reminders")
	assert.Less(t, first, second)
	assert.Less(t, polled, first, "the read that finds them comes first")
}

func TestWaitForge_AReminderShortensTheSleepOfThePollThatWouldPassIt(t *testing.T) {
	t.Parallel()

	clk := newRemindClock(time.Now())
	engine := remindEngine(t, newHarness(t), clk)
	end := clk.now().Add(time.Hour)
	asked := Asked{End: end}

	assert.Equal(t, 30*time.Minute, engine.pollGap(time.Hour, remindersOf(end, time.Hour, []float64{0.5}), asked), "the reminder falls due before the gap ends")
	assert.Equal(t, time.Hour, engine.pollGap(time.Hour, remindersOf(end, time.Hour, nil), asked), "with no reminder the gap stands")
	assert.Equal(t, 10*time.Minute, engine.pollGap(time.Hour, remindersOf(end, time.Hour, nil), Asked{End: clk.now().Add(10 * time.Minute)}), "the end of the wait shortens it too")
	assert.Equal(t, time.Millisecond, engine.pollGap(time.Hour, remindersOf(end, time.Hour, nil), Asked{End: clk.now().Add(-time.Hour)}), "a past end leaves one millisecond")
}

func TestWaitForge_AWaitWithPeopleOnTheForgeRunsTheNotifyCommandOnce(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.facts = notifyFacts(notifyProgram)
	_, done := openedWait(t, h, "def main(item):\n    wait(name = \"ask\", question = \"Who?\", timeout = \"1h\", to = [\"alice\"], via = 7)\n")

	afterReads(t, h, 2)
	h.forge.say(7, "alice", "me")
	require.NoError(t, receive(t, done).err)

	got := notifyRequests(h)
	require.Len(t, got, 1, "the reads of the comments send no second notice")
	require.Equal(t, append(append([]string{}, notifyProgram...), testItem, "Who?"), got[0].Run)
}

func TestWaitForge_TheQuestionAndTheCommentOfAWaitOnTheForgeHoldNeitherPlantedValue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	withRunSecrets(h)
	h.facts = notifyFacts(notifyProgram)
	_, done := openedWait(t, h, `def main(item):
    heard = wait(name = "ask", question = "go with `+plantedAWS+`?", timeout = "1h", to = ["alice"], via = 7)
    command(name = "got", run = ["got", heard.answers["alice"]])
`)

	assert.Equal(t, "go with [redacted]?", questionOf(t, h, testItem), "status shows the redacted question")

	h.forge.say(7, "alice", "use "+plantedForge)
	require.NoError(t, receive(t, done).err)

	assert.Contains(t, h.commands.ranBy(testItem), "got use [redacted]", "the run reads the redacted answer")

	for _, request := range notifyRequests(h) {
		for _, argument := range request.Run {
			assertNoPlanted(t, argument, "the notify command")
		}
	}
}

func TestWaitForge_TheVoicesOfOneReadComeInTheOrderOfTheirComments(t *testing.T) {
	t.Parallel()

	engine := &Engine{}
	engine.redact = func(text string) string { return text }

	asked := Asked{From: []string{"ana", "bo"}}
	voices := engine.voicesOf([]model.Comment{commentOf(9, "ana", "yes"), commentOf(4, "bo", "yes")}, asked, 0)

	require.Len(t, voices, 2)
	assert.Equal(t, []string{"bo", "ana"}, []string{voices[0].Name, voices[1].Name}, "the lower comment id first")
}

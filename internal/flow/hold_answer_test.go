package flow

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rule of these tests: a run that put an item on hold does not end. It waits for the owner, the answer reaches the run, the status goes back to open, and the run goes on.

const (
	holdAnswerNote = `{"question":"Accept the head as it is?","options":["Accept head 9fcf5695 as it is","Ask the lane to change it"],"recommendation":"Accept head 9fcf5695 as it is: the gate is green."}`
	holdAnswerFlow = "load(\"@beehest//hold.star\", \"hold_item\")\n" + "def main(item):\n" +
		"    hold_item(name = \"h\", id = \"1\", raw = " + "'" + holdAnswerNote + "'" + ")\n" +
		"    command(name = \"after\", run = [\"after\"])\n"
)

// holdStatuses reads the statuses that the writer got, under its lock.
func holdStatuses(w *fakeWriter) []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return append([]string(nil), w.statuses...)
}

// holdNotes reads the comments that the writer got, under its lock.
func holdNotes(w *fakeWriter) []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return append([]string(nil), w.notes...)
}

// holdAnswerRig starts the run of the flow and returns the client, the writer, the channel of the end of the run and the harness.
func holdAnswerRig(t *testing.T) (*Client, *fakeWriter, <-chan runOutcome, *harness) {
	t.Helper()

	h := newHarness(t)
	w := newFakeWriter()
	h.writer = w
	engine := h.engine(t)
	client := h.client(t, testVersion)

	return client, w, startRun(t, engine, writeFlow(t, holdAnswerFlow)), h
}

// holdWaits waits until the run has set the status hold.
func holdWaits(t *testing.T, client *Client, w *fakeWriter) {
	t.Helper()

	waitOn(t, waiting[struct{}]{what: "the run to record the status hold", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, len(holdStatuses(w)) == 1, nil
	}})
}

// holdRecorded waits until the run has recorded the step of the status hold. The writer sees the status before DBOS records the step, and a cancel in between leaves no record,
// so a resume writes the status again: that is the at-least-once rule of a write, and a test of the replay starts the cancel after the record.
func holdRecorded(t *testing.T, client *Client) {
	t.Helper()

	waitOn(t, waiting[struct{}]{what: "the run to record the step of the status hold", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, slices.ContainsFunc(stepNamesIn(t, client.flow, testRun), func(name string) bool { return strings.HasPrefix(name, "item_status:h-answer-hold") }), nil
	}})
}

func TestHold_TheHeldRunTakesTheAnswerOfAnOptionAndGoesOn(t *testing.T) {
	t.Parallel()

	client, _, done, h := holdAnswerRig(t)

	waitOn(t, waiting[struct{}]{what: "the held run to take the answer of option 1", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "Accept head 9fcf5695 as it is"}) == nil, nil
	}})
	require.NoError(t, receive(t, done).err)
	assert.Equal(t, []string{"after"}, h.commands.ranBy(testItem), "the steps after the hold run once the owner answered")
}

func TestHold_TheRunIsOpenWhileItWaitsAndTheAnswerLiftsTheHold(t *testing.T) {
	t.Parallel()

	client, w, done, _ := holdAnswerRig(t)

	holdWaits(t, client, w)

	rows, err := client.Status()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NotEqual(t, runDone, rows[0].State, "a held run is open, so no command refuses its answer as the answer to an ended run")

	require.NoError(t, client.Reply(testItem, Reply{Text: "Ask the lane to change it"}))
	require.NoError(t, receive(t, done).err)
	assert.Equal(t, []string{testProject + "|1|hold", testProject + "|1|open"}, holdStatuses(w), "hold while the run waits, open after the answer")
}

func TestHold_AnAnswerThatIsNoOptionIsRefusedAndTheRunKeepsWaiting(t *testing.T) {
	t.Parallel()

	client, w, done, _ := holdAnswerRig(t)

	holdWaits(t, client, w)
	require.Error(t, client.Reply(testItem, Reply{Text: "do something else"}), "the wait offers the options as its choices")
	require.NoError(t, client.Reply(testItem, Reply{Text: "Accept head 9fcf5695 as it is"}))
	require.NoError(t, receive(t, done).err)
}

func TestStatus_AHeldRunShowsItsQuestionAndItsOptions(t *testing.T) {
	t.Parallel()

	client, w, done, _ := holdAnswerRig(t)

	holdWaits(t, client, w)

	rows, err := client.Status()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].Question, "Accept the head as it is?", "status shows the question of the note")
	require.NotNil(t, rows[0].Asked, "the wait of the hold sets choices, so status shows them")
	assert.Equal(t, []string{"Accept head 9fcf5695 as it is", "Ask the lane to change it"}, rows[0].Asked.Choices)

	require.NoError(t, client.Reply(testItem, Reply{Text: "Ask the lane to change it"}))
	require.NoError(t, receive(t, done).err)
}

// The owner reads the status hold and answers at once. The writer calls back inside the write of the status, so the test reads the run at the first moment that the item shows hold.
func TestHold_AnAnswerRightAfterTheStatusHoldIsTakenAndStatusShowsTheQuestion(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := newFakeWriter()
	h.writer = w
	engine := h.engine(t)
	client := h.client(t, testVersion)

	var (
		question  string
		choices   []string
		replyErr  error
		statusErr error
	)

	w.onStatus = func(status string) {
		if status != "hold" {
			return
		}

		rows, err := client.Status()
		statusErr = err

		if err == nil && len(rows) == 1 {
			question = rows[0].Question
			if rows[0].Asked != nil {
				choices = rows[0].Asked.Choices
			}
		}

		replyErr = client.Reply(testItem, Reply{Text: "Ask the lane to change it"})
	}

	done := startRun(t, engine, writeFlow(t, holdAnswerFlow))

	_, err := answerHoldsWhileRunning(t, h, "Ask the lane to change it", func() (ItemResult, error) {
		outcome := receive(t, done)

		return outcome.result, outcome.err
	})

	require.NoError(t, err)
	require.NoError(t, statusErr)
	assert.Contains(t, question, "Accept the head as it is?", "status shows the question when the item first reads hold")
	assert.Equal(t, []string{"Accept head 9fcf5695 as it is", "Ask the lane to change it"}, choices, "status shows the choices when the item first reads hold")
	require.NoError(t, replyErr, "the wait takes an answer when the item first reads hold")
}

func TestHold_AHeldRunThatTheOwnerCancelsLeavesTheStatusHoldAndEndsCancelled(t *testing.T) {
	t.Parallel()

	client, w, done, h := holdAnswerRig(t)

	holdWaits(t, client, w)
	holdRecorded(t, client)
	require.NoError(t, client.Cancel(testItem))
	h.tick(t) // the tick reads the cancel mark and stops the local run; without it the run ends only when a later tick comes
	require.Error(t, receive(t, done).err, "a cancel during the wait ends the run")

	assert.Equal(t, []string{testProject + "|1|hold"}, holdStatuses(w), "the item stays on hold: no status open was written")

	rows, err := client.Status()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, runCancelled, rows[0].State)
	require.NoError(t, client.Resume(testItem), "resume reopens the canceled run at the wait")

	waitOn(t, waiting[struct{}]{what: "the resumed run to take the answer at the wait", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "Accept head 9fcf5695 as it is"}) == nil, nil
	}})

	soon(t, func() bool { return len(holdStatuses(w)) == 2 }, "the answer of the resumed run sets the status open")
	assert.Equal(t, []string{testProject + "|1|hold", testProject + "|1|open"}, holdStatuses(w), "the resumed run does not hold the item a second time")
	assert.Len(t, holdNotes(w), 1, "the replay of the resumed run posts no second hold message: the comment step of the first run is read back")
}

// statusAtWait answers every wait with the first choice and keeps the statuses that the writer had when each wait asked.
type statusAtWait struct {
	writer *fakeWriter
	seen   [][]string
}

func (s *statusAtWait) Wait(string, bool) (heard, error) {
	s.seen = append(s.seen, holdStatuses(s.writer))

	return heard{answer: "a"}, nil
}

func (s *statusAtWait) Recv(string) (envelope, bool, error) { return envelope{}, true, nil }

func TestWait_HoldsSetsTheStatusHoldOnABuildWithWaits(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := newFakeWriter()
	h.writer = w
	crash := newCrash(t, h)
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "boom" {
			crash.after()
		}

		return CommandOutput{}, nil
	}

	waits := &statusAtWait{writer: w}
	deps := h.deps()
	deps.Waits = waits

	crashAndResume(t, h, deps, "wait(question = \"q\", choices = [\"a\"], holds = \"1\", name = \"hw\")\ncommand(name = \"boom\", run = [\"boom\"])\n")

	hold := testProject + "|1|hold"

	// The stub of the build with Waits is not a step: the first run asks it, and the replay asks it again before the recorded wait is read back. Each ask sees the one status hold.
	assert.Equal(t, [][]string{{hold}, {hold}}, waits.seen, "the writer got the status hold before the first ask, and the replay wrote no second one before its ask")
	assert.Equal(t, []string{hold}, holdStatuses(w), "the replay of the recorded step sets no second status")
}

func TestHold_AWaitThatCannotSetTheStatusHoldEndsTheRunWithTheError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := newFakeWriter()
	w.err = errFake
	h.writer = w
	engine := h.engine(t)

	outcome := receive(t, startRun(t, engine, writeFlow(t, "def main(item):\n    wait(question = \"q\", choices = [\"a\"], holds = \"1\")\n    command(name = \"after\", run = [\"after\"])\n")))

	require.ErrorContains(t, outcome.err, errFake.Error(), "the write of the status hold fails, so the wait does not open")
	assert.Empty(t, h.commands.ranBy(testItem), "no step after the wait runs")
}

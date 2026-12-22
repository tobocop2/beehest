package flow

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// questionIs waits until the open run shows this question. It reads with a client that is open before the run starts, so the wait does not pay for an open.
func questionIs(t *testing.T, client *Client, question string) waiting[struct{}] {
	t.Helper()

	read := newStatusRead(client)

	return waiting[struct{}]{what: "the open run to show the question " + question, run: runOfClient(t, client), last: read.last, read: func() (struct{}, bool, error) {
		infos := read.next()

		return struct{}{}, read.err == nil && len(infos) == 1 && infos[0].Question == question, nil
	}}
}

// waitClock is a clock of the engine that the test holds. It reads one moment until the test ends a wait of one hour, and then it reads the deadline of that wait.
type waitClock struct {
	began    time.Time
	ended    atomic.Bool
	readings atomic.Int64
}

// holdClock gives a waitClock to the engines that the harness makes after this call.
func holdClock(h *harness) *waitClock {
	c := &waitClock{began: time.Now()}
	h.reading = c.now

	return c
}

func (c *waitClock) now() time.Time {
	at := c.began
	if c.ended.Load() {
		at = c.began.Add(time.Hour)
	}

	c.readings.Add(1)

	return at
}

// expire waits for this count of readings and moves the clock to the deadline. A wait records its deadline with one reading and starts its receive with the next.
// After both, it times out at the first message that leaves its receive with no answer.
func (c *waitClock) expire(t *testing.T, readings int64) {
	t.Helper()

	waitOn(t, condition(func() bool { return c.readings.Load() >= readings }))
	c.ended.Store(true)
}

// sendWhenRunExists puts an envelope on the inbox of the test run as soon as the run exists.
func sendWhenRunExists(t *testing.T, h *harness, env envelope) {
	t.Helper()

	client := h.client(t, testVersion)

	soon(t, func() bool { return sendEnvelope(client.flow, testRun, env) == nil }, "the run exists to take a message")
}

const twoPlainWaitsFlow = `def main(item):
    wait(name = "one", question = "First?")
    w = wait(name = "two", question = "Second?", timeout = "1h")
    if not w.timed_out:
        fail("SECOND GOT " + w.answer)
`

func TestReply_TwoAnswersWithOneKeyAreOneMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	clock := holdClock(h)
	h.flowIs(t, twoPlainWaitsFlow)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, questionIs(t, client, "First?"))
	require.NoError(t, client.Reply(testItem, Reply{Text: "go", Key: "k1"}))
	waitOn(t, questionIs(t, client, "Second?"))
	require.NoError(t, client.Reply(testItem, Reply{Text: "go", Key: "k1"}))

	// Each of the two waits reads the clock twice. A message of another topic then wakes the second wait, after the repeat of the answer if the inbox kept it.
	clock.expire(t, 4)

	_, err := client.Send(testItem, Outgoing{Topic: "chat", Value: json.RawMessage(`"wake"`)})
	require.NoError(t, err)

	require.NoError(t, receive(t, done).err, "the second wait got no answer, so it timed out")
}

func TestReply_TwoAnswersWithNoKeyAreTwoMessages(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    wait(name = \"one\", question = \"First?\")\n    w = wait(name = \"two\", question = \"Second?\")\n    if w.answer != \"again\":\n        fail(\"SECOND GOT \" + w.answer)\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, questionIs(t, client, "First?"))
	require.NoError(t, client.Reply(testItem, Reply{Text: "again"}))
	waitOn(t, questionIs(t, client, "Second?"))
	require.NoError(t, client.Reply(testItem, Reply{Text: "again"}))

	require.NoError(t, receive(t, done).err)
}

func TestReply_ABadKeyIsRefusedBeforeTheRunIsRead(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)

	err := client.Reply(testItem, Reply{Text: "go", Key: "Bad Key"})

	require.ErrorContains(t, err, "key")
	assert.NotErrorIs(t, err, errNoRun, "the key is checked before the run is looked up")
}

func TestWait_APlainWaitDropsTheAnswerOfAWaitThatNamesPeople(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	clock := holdClock(h)
	h.flowIs(t, "def main(item):\n    w = wait(name = \"ask\", question = \"Go?\", timeout = \"1h\")\n    if not w.timed_out:\n        fail(\"TOOK \" + w.answer)\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	clock.expire(t, 2)
	require.NoError(t, sendAnswerEnvelope(client.flow, testRun, voice{Wait: "w1", From: "ana", Text: "stale"}))

	require.NoError(t, receive(t, done).err, "the plain wait kept waiting and timed out")
}

func TestWait_AnAnswerThatAnEarlierRecvReadIsTakenByTheNextWait(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	clock := holdClock(h)
	h.flowIs(t, "def main(item):\n    recv(\"go\", timeout = \"1h\", name = \"r\")\n    w = wait(name = \"ask\", question = \"Go?\", timeout = \"20s\")\n    if w.answer != \"early\":\n        fail(\"GOT \" + str(w.answer))\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	// The answer arrives while the recv receives, and then the recv times out.
	clock.expire(t, 2)
	require.NoError(t, sendAnswerEnvelope(client.flow, testRun, voice{Text: "early"}))

	require.NoError(t, receive(t, done).err, "the answer that recv put aside reached the wait")
}

func TestWait_AnAnswerWithNoTextFailsTheWait(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    wait(name = \"ask\", question = \"Go?\", timeout = \"1h\")\n")
	engine := h.engine(t)
	done := runInBackground(engine, testItem)

	sendWhenRunExists(t, h, envelope{Topic: answerTopic, ID: "bad", Sender: "cli", Value: json.RawMessage(`7`)})

	require.ErrorContains(t, receive(t, done).err, "got an answer from cli that holds no text")
}

func TestWait_AReceiveOutsideARunFails(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))

	_, _, err := waiter(engine).receiveAnswer(0)
	require.Error(t, err, "the receive needs a run")

	_, _, err = waiter(engine).receiveAnswer(time.Hour)
	require.Error(t, err, "the end of the deadline is a recorded step of a run")
}

func TestWait_AnAnswerThatHoldsASecretArrivesRedacted(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    w = wait(name = \"ask\", question = \"Token?\")\n    if \"sk-ant-\" in w.answer or w.answer != \"use [redacted] now\":\n        fail(\"GOT \" + w.answer)\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, questionIs(t, client, "Token?"))
	require.NoError(t, client.Reply(testItem, Reply{Text: "use sk-ant-abcdefgh12345678 now"}))

	require.NoError(t, receive(t, done).err, "the wait holds the redacted text")
}

func TestWait_AnAnswerFromANamedPersonThatHoldsASecretArrivesRedacted(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.oldBuild()
	h.flowIs(t, "def main(item):\n    r = wait(name = \"ask\", question = \"Token?\", to = [\"ana\"], via = 9)\n    if r.answers[\"ana\"] != \"use [redacted] now\":\n        fail(\"GOT \" + str(r.answers))\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, questionIs(t, client, "Token?"))
	require.NoError(t, client.Reply(testItem, Reply{From: "ana", Text: "use sk-ant-abcdefgh12345678 now"}))

	require.NoError(t, receive(t, done).err, "the voice of the named person holds the redacted text")
}

func TestWait_AMessageOfAnotherTopicDoesNotExtendTheDeadline(t *testing.T) {
	t.Parallel()

	// The clock is the test's. It reads the start until the message is sent, and then it reads exactly the deadline of the wait: the wait has no time left.
	// A wait that ends at its own deadline times out at once. A wait that moves the deadline later, by a new reading of the clock or by a sum, has time left and waits for it, so the run does not end.
	h := newHarness(t)
	clock := holdClock(h)
	h.flowIs(t, fmt.Sprintf(timedWaitFlow, "1h"))
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	// The record of the deadline and the start of the receive are the first two readings. The message goes after both, so the deadline is the start plus the wait.
	clock.expire(t, 2)

	_, err := client.Send(testItem, Outgoing{Topic: "chat", Value: json.RawMessage(`"hello"`)})
	require.NoError(t, err)

	require.ErrorContains(t, receive(t, done).err, "TIMED OUT", "the wait ends at its own deadline, not one after the message")
}

func TestReply_AKeyThatBeehestSendUsedStillSendsTheAnswer(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, fmt.Sprintf(timedWaitFlow, "1h"))
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, questionIs(t, client, "What now?"))

	_, err := client.Send(testItem, Outgoing{Topic: "chat", Key: "same", Value: json.RawMessage(`"hello"`)})
	require.NoError(t, err)
	require.NoError(t, client.Reply(testItem, Reply{Text: "go on", Key: "same"}))

	require.NoError(t, receive(t, done).err, "the answer was not dropped as a repeat of the message")
}

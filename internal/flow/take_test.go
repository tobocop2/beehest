package flow

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/inbox"
)

// twoChatsFlow takes two messages of the topic chat, one after the other, after an agent step.
const twoChatsFlow = `def main(item):
    agent(name = "work", prompt = "prompts/work.md", model = "m")
    a = recv("chat", timeout = "20s", name = "first")
    b = recv("chat", timeout = "20s", name = "second")
    command(name = "got", run = ["got", str(a.value), str(b.value)])
`

// longChatFlow waits an hour for one message of the topic chat.
const longChatFlow = `def main(item):
    a = recv("chat", timeout = "1h", name = "first")
    command(name = "got", run = ["got", str(a.value)])
`

// chat is a message of the topic chat with a number as its value.
func chat(id, value string) envelope {
	return envelope{Topic: "chat", Sender: "person", ID: id, Value: json.RawMessage(value)}
}

// heal makes the agents of the harness succeed from now on.
func heal(h *harness) {
	h.agents.mu.Lock()
	defer h.agents.mu.Unlock()

	h.agents.err = nil
}

// resultFrom reopens the failed test run from the step and returns the error of its new end.
func resultFrom(t *testing.T, engine *Engine, client *Client, step uint) error {
	t.Helper()

	require.NoError(t, client.reopen(testRun, dbos.WithRewindStartStep(step)))

	handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, engine.ctx, handle)

	return err
}

func TestResume_AMessageTakenAboveTheCutIsUnreadAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, `def main(item):
    a = recv("chat", timeout = "20s", name = "first")
    command(name = "got", run = ["got", str(a.value)])
    agent(name = "work", prompt = "prompts/work.md", model = "m")
`)
	h.agents.err = errFake
	engine := h.engine(t)
	client := h.client(t, testVersion)

	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("c-1", "7")))
	require.ErrorContains(t, receive(t, runInBackground(engine, testItem)).err, "fake failure", "the agent step fails after the recv took the message")

	heal(h)
	require.NoError(t, resultFrom(t, engine, client, 0))
	assert.Equal(t, []string{"got 7", "got 7"}, h.commands.ranBy(testItem), "the rewind dropped the take, so the recv takes the message again")
}

func TestResume_AnUnreadMessageStaysUnreadWhereverTheCutIs(t *testing.T) {
	t.Parallel()

	for name, cut := range map[string]uint{"at the first step": 0, "after the first step": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, unreadFlow)
			h.agents.err = errFake
			engine := h.engine(t)
			client := h.client(t, testVersion)

			require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("c-1", "7")))
			require.ErrorContains(t, receive(t, runInBackground(engine, testItem)).err, "fake failure", "the agent step fails with the message unread")

			heal(h)
			require.NoError(t, resultFrom(t, engine, client, cut))
			assert.Equal(t, []string{"got False 7"}, h.commands.ranBy(testItem))
		})
	}
}

func TestResume_TwoMessagesComeInTheOrderTheyWereSent(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, twoChatsFlow)
	h.agents.err = errFake
	engine := h.engine(t)
	client := h.client(t, testVersion)

	// The ids are in the opposite order of the sends, so an order by id fails the test.
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("z", "1")))
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("a", "2")))
	require.Error(t, receive(t, runInBackground(engine, testItem)).err)

	heal(h)
	require.NoError(t, resultFrom(t, engine, client, 0))
	assert.Equal(t, []string{"got 1 2"}, h.commands.ranBy(testItem))
}

func TestTake_ALowerNumberThatCommitsLaterIsStillTaken(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, twoChatsFlow)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("high", "1")))
	_, err := inboxSQL(t, h).ExecContext(t.Context(), "UPDATE messages SET seq = 10")
	require.NoError(t, err)

	done := runInBackground(engine, testItem)
	stepRecorded(t, engine, "recv:first#1")

	raw, err := json.Marshal(chat("low", "2"))
	require.NoError(t, err)
	_, err = inboxSQL(t, h).ExecContext(t.Context(), "INSERT INTO messages (run, key, topic, envelope, seq, sent) VALUES (?, 'low', 'chat', ?, 5, 1)", testRun, string(raw))
	require.NoError(t, err)

	require.NoError(t, receive(t, done).err)
	assert.Equal(t, []string{"got 1 2"}, h.commands.ranBy(testItem), "the second recv takes the message with the lower number")
}

func TestTake_AnEngineThatStopsDuringTheWaitRecordsNoTake(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, longChatFlow)

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	done := startRun(t, first, file)
	stepRecorded(t, first, "recv:first#1.deadline")
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	require.Error(t, receive(t, done).err, "the stopped engine ends the call")

	client := h.client(t, testVersion)
	requireNoTake(t, client)
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("c-1", "7")))

	require.NoError(t, receive(t, startRun(t, h.engine(t), file)).err)
	assert.Equal(t, []string{"got 7"}, h.commands.ranBy(testItem), "the next engine takes the message that came while no engine ran")
}

func TestTake_ACancelDuringTheWaitRecordsNoTakeAndAResumeTakesTheMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, longChatFlow)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	done := runInBackground(engine, testItem)
	stepRecorded(t, engine, "recv:first#1.deadline")
	require.NoError(t, dbos.CancelWorkflow(client.flow, testRun))
	h.tick(t) // the status tick ends the runs that another process canceled
	require.Error(t, receive(t, done).err)

	requireNoTake(t, client)
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("c-1", "7")))

	_, err := resultOfHandle(t, engine.ctx, resumeRun(t, engine, client))
	require.NoError(t, err)
	assert.Equal(t, []string{"got 7"}, h.commands.ranBy(testItem))
}

// requireNoTake fails the test when the test run recorded a take.
func requireNoTake(t *testing.T, client *Client) {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(client.flow, testRun)
	require.NoError(t, err)
	assert.False(t, hasStep(steps, takeStep), "a wait that a stop ends records no take")
}

func TestTake_AFailedReadIsTriedAgainAndTheErrorComesAfterTheLimit(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := idleEngine(t, h)
	engine.deps.Clock.Poll = time.Millisecond
	engine.inbox = brokenInbox(t)

	started := time.Now()
	_, err := engine.oldestBefore(t.Context(), inbox.Wait{Run: testRun, Topics: []string{"chat"}, Until: started.Add(time.Hour)})

	require.ErrorContains(t, err, testRun)
	assert.GreaterOrEqual(t, time.Since(started), takeFailures*time.Millisecond, "the take waits one poll after each failed read")
}

func TestSendStep_ARepeatStoresTheMessageOnceAndALaterRunWithTheSameIDIsAnotherSender(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	require.NoError(t, receive(t, runInBackground(engine, testItem)).err)
	require.NoError(t, receive(t, runInBackground(engine, "21")).err)

	env := envelope{Topic: "chat", Sender: testRun, ID: testRun + ":send:s#1", Value: json.RawMessage("7")}
	stored := func() int {
		all, err := engine.inbox.Topic(t.Context(), "item-21-r1", "chat")
		require.NoError(t, err)

		return len(all)
	}
	send := func(env envelope) {
		_, err := engine.sendStep(t.Context(), env, spawnedRun{Run: "item-21-r1"})
		require.NoError(t, err)
	}

	send(env)
	send(env)
	assert.Equal(t, 1, stored(), "a repeat of the step stores nothing")

	other := env
	other.Value = json.RawMessage("8")
	send(other)
	assert.Equal(t, 2, stored(), "a run that a resume took back can send another value from the same step")

	storeExec(t, h, "UPDATE workflow_status SET created_at = 1")
	send(env)
	assert.Equal(t, 3, stored(), "a later run with the same id is another sender")

	env.Sender = "item-99-r1"
	_, err := engine.sendStep(t.Context(), env, spawnedRun{Run: "item-21-r1"})
	require.ErrorContains(t, err, "is not in the store")
	require.ErrorAs(t, err, new(*refusedSend), "a second try cannot cure it")
}

// A restart can repeat a send after the child took the message and ended.
func TestSendStep_ARepeatAfterTheChildEndedIsSentAndANewMessageIsRefused(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)
	require.NoError(t, receive(t, runInBackground(engine, testItem)).err)
	require.NoError(t, receive(t, runInBackground(engine, "21")).err)

	env := envelope{Topic: "chat", Sender: testRun, ID: testRun + ":send:s#1", Value: json.RawMessage("7")}
	key, err := engine.sendKey(env)
	require.NoError(t, err)
	require.NoError(t, putMessage(t.Context(), engine.inbox, "item-21-r1", key, env))

	child := spawnedRun{Item: "21", Run: "item-21-r1"}
	_, err = engine.sendStep(t.Context(), env, child)
	require.NoError(t, err, "the message is there already")

	env.Value = json.RawMessage("8")
	_, err = engine.sendStep(t.Context(), env, child)
	require.ErrorContains(t, err, "item 21 has no open run: its last attempt item-21-r1 ended")
	require.ErrorAs(t, err, new(*refusedSend), "a second try cannot cure it")
}

func TestRetention_ANewRunWithAnOldIDReadsNoOldMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	finishedRun(t, h)

	client := h.client(t, testVersion)
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("old", "7")))

	h.opts.Retention = time.Nanosecond
	later := h.deps()
	later.Clock.Wall = func() time.Time { return time.Now().Add(time.Hour) }
	launchOn(t, h, later)()

	left, err := client.inbox.Runs(t.Context())
	require.NoError(t, err)
	require.Empty(t, left, "the messages of the run are deleted with it")

	h.flowIs(t, `def main(item):
    a = recv("chat", timeout = "50ms", name = "first")
    command(name = "got", run = ["got", str(a.timed_out)])
`)
	require.NoError(t, receive(t, runInBackground(h.engine(t), testItem)).err)
	assert.Equal(t, "got True", h.commands.ranBy(testItem)[len(h.commands.ranBy(testItem))-1])
}

func TestRetention_TheMessagesOfARunAreDeletedBeforeTheRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	finishedRun(t, h)

	engine := h.engine(t)
	require.NoError(t, sendEnvelope(t.Context(), engine.inbox, testRun, chat("old", "7")))
	storeExec(t, h, `CREATE TRIGGER refuse_delete BEFORE DELETE ON workflow_status BEGIN SELECT RAISE(ABORT, 'the store refused the delete'); END`)

	require.ErrorContains(t, engine.deleteRuns([]string{testRun}), "the store refused the delete")

	_, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found, "the run stays")

	left, err := engine.inbox.Runs(t.Context())
	require.NoError(t, err)
	assert.Empty(t, left, "its messages are gone already")
}

func TestRetention_TheSweepDeletesOnlyTheMessagesOfRunsThatAreGone(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	finishedRun(t, h)

	client := h.client(t, testVersion)
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, chat("kept", "1")))
	require.NoError(t, sendEnvelope(t.Context(), client.inbox, "item-99-r1", chat("gone", "2")))

	launchOn(t, h, h.deps())

	left, err := client.inbox.Runs(t.Context())
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, testRun, left[0].Run)
}

func TestFork_AForkGetsNoUnreadMessageOfItsSource(t *testing.T) {
	t.Parallel()

	w := forkSeed(t)
	require.NoError(t, sendEnvelope(t.Context(), w.client.inbox, testRun, chat("c-1", "7")))

	fork := w.fork(t, testRun, "command:two#2", nil)

	held, err := w.client.inbox.Runs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{testRun}, heldRuns(held), "the message stays with the source %s and the fork %s gets none", testRun, fork)
}

// forkChatsFlow takes two messages of the topic chat with a command between the takes, so a fork can start after the first take.
const forkChatsFlow = `def main(item):
    a = recv("chat", timeout = "20s", name = "first")
    command(name = "one", run = ["one"])
    b = recv("chat", timeout = "5s", name = "second")
    command(name = "got", run = ["got", str(a.value), str(b.value)])
`

// A number can come back when the messages of a run are deleted and the clock is set back.
func TestFork_AForkTakesAMessageWithTheNumberOfOneThatItsSourceTook(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := &forkWorld{h: h, engine: h.engine(t), client: h.client(t, testVersion)}
	require.NoError(t, sendEnvelope(t.Context(), w.client.inbox, testRun, chat("c-1", "1")))
	require.NoError(t, sendEnvelope(t.Context(), w.client.inbox, testRun, chat("c-2", "2")))

	_, err := w.engine.RunFile(testItem, testProject, writeFlow(t, forkChatsFlow), modeOff())
	require.NoError(t, err)

	sqlOnInbox(t, h, `DELETE FROM messages WHERE key = 'chat.c-2'`)
	sqlOnInbox(t, h, `UPDATE messages SET run = 'item-12-r2', key = 'chat.c-9', envelope = '{"topic":"chat","sender":"person","id":"c-9","value":9}' WHERE key = 'chat.c-1'`)

	held, err := w.client.inbox.Runs(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"item-12-r2"}, heldRuns(held), "the one message left is to the fork")

	require.Equal(t, "item-12-r2", w.fork(t, testRun, "command:one#1", nil))
	assert.Contains(t, w.ran(), "got 1 9")
}

// heldRuns is the run of each entry.
func heldRuns(held []inbox.Held) []string {
	ids := make([]string, len(held))
	for i, one := range held {
		ids[i] = one.Run
	}

	return ids
}

func TestClient_ResumeOnThisBuildRefusesARunOfABuildWithNoInboxModule(t *testing.T) {
	t.Parallel()

	h, _, other := strandedHarness(t)
	storeExec(t, h, "UPDATE workflow_status SET application_version = '"+testVersion+"+core1.agent1'")

	requireStranded(t, other, moduleInbox)

	err := other.ResumeOnThisBuild(testItem)
	require.ErrorContains(t, err, "Nothing changed. Finish the run on the build that started it")
	require.ErrorContains(t, err, "beehest cancel "+testItem)
	require.ErrorContains(t, err, "beehest run "+testItem)
	require.ErrorContains(t, err, "The run started under version "+testVersion+"+core1.agent1 and this is "+other.version)
}

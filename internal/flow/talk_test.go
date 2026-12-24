package flow

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tobocop2/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/workflow"
)

// hears makes the fake agent look for messages, as the real runner does, until it has the number of them or its context ends. take gets each new one.
func hears(count int, take func(AgentRequest, agent.Message)) func(context.Context, AgentRequest) {
	return func(ctx context.Context, request AgentRequest) {
		for seen := map[string]bool{}; len(seen) < count && ctx.Err() == nil; {
			for _, message := range request.Talk.Due(ctx, request.Resume) {
				if !seen[message.ID] {
					seen[message.ID] = true
					take(request, message)
				}
			}

			_ = pause(ctx, request.Talk.Every) //nolint:errcheck // the loop reads the end of the context
		}
	}
}

// talkingRun starts a run whose agent waits for count messages, and returns the client, the texts that the agent read, and the end of the run.
func talkingRun(t *testing.T, count int, take func(AgentRequest, agent.Message)) (*harness, *Client, <-chan runOutcome) {
	t.Helper()

	harness := newHarness(t)
	harness.agents.talk = hears(count, take)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the agent to run", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})

	return harness, client, done
}

// followedAll returns what a follow of the ended run gives.
func followedAll(t *testing.T, client *Client) []FollowedEntry {
	t.Helper()

	got := &collected{}
	require.NoError(t, client.Follow(t.Context(), testItem, got.add))

	return got.all()
}

func TestSay_AMessageReachesTheRunningAgentOnceAndTheFollowShowsThatItGotIt(t *testing.T) {
	t.Parallel()

	var read []string

	_, client, done := talkingRun(t, 2, func(request AgentRequest, message agent.Message) {
		read = append(read, message.Text)
		request.Talk.Told(message.ID)
		request.Talk.Told(message.ID)
		request.Talk.Told("an id that the CLI made")
	})

	before := time.Now().Add(-time.Second)

	for range 2 {
		id, err := client.Say(testItem, TalkMessage{Key: "k1", Sender: "cli:ann", Text: "/clear sk-ant-abcdefghijklmnop0123"})
		require.NoError(t, err)
		assert.Equal(t, "k1", id)
	}

	second, err := client.Say(runID(testItem, 1), TalkMessage{Sender: "cli:bob", Text: "and the red one"})
	require.NoError(t, err)
	assert.NotEmpty(t, second, "a message with no key gets a fresh one")
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{"A person who follows this run (cli:ann) says:\n\n/clear [redacted]", "A person who follows this run (cli:bob) says:\n\nand the red one"}, read)

	entries := followedAll(t, client)
	require.Len(t, entries, 2, "each message shows once, and none is left at the end")
	assert.Equal(t, EntryTold, entries[0].Kind)
	assert.Equal(t, "/clear [redacted]", entries[0].Text)
	assert.Equal(t, "cli:ann", entries[0].Message.Sender)
	assert.True(t, entries[0].Message.Sent.After(before), "the entry holds the time of the message")
	assert.Equal(t, second, entries[1].Message.ID)

	stored, err := client.places.talk(t.Context(), runID(testItem, 1))
	require.NoError(t, err)
	assert.Len(t, stored, 2, "a second message with the same key stores nothing")
}

func TestSay_ALaterStepOfTheRunDoesNotGetAMessageThatAnEarlierStepHas(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, "def main(item):\n    agent(name = \"first\", prompt = \"prompts/work.md\", model = \"m\")\n    agent(name = \"second\", prompt = \"prompts/work.md\", model = \"m\")\n")
	nameSession(harness, "s1")

	var later []agent.Message

	first := hears(1, func(request AgentRequest, message agent.Message) { request.Talk.Told(message.ID) })
	harness.agents.talk = func(ctx context.Context, request AgentRequest) {
		if len(harness.agents.seen()) == 1 {
			first(ctx, request)
		} else {
			later = request.Talk.Due(ctx, "")
		}
	}

	engine := harness.engine(t)
	client := harness.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the agent to run", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})

	_, err := client.Say(testItem, TalkMessage{Sender: "cli:ann", Text: "hi"})
	require.NoError(t, err)
	require.NoError(t, receive(t, done).err)

	assert.Len(t, harness.agents.seen(), 2)
	assert.Empty(t, later)

	entries := followedAll(t, client)
	require.Len(t, entries, 1)
	assert.Equal(t, "s1", entries[0].Message.Session)
}

func TestListening_ARunIDWithNoAttemptNumberIsItsOwnName(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)

	file := filepath.Join(filepath.Dir(harness.opts.StateDir), defaultFlowName)
	pinned, err := moduleChecker(t).Pin(file)
	require.NoError(t, err)

	handle, err := dbos.RunWorkflow(engine.ctx, engine.item, ItemInput{Item: testItem, File: file, Files: pinned, Login: "alice"}, dbos.WithWorkflowID("item-12-rx"))
	require.NoError(t, err)
	_, err = handle.GetResult()
	require.NoError(t, err)

	_, err = harness.client(t, testVersion).Listening("item-12-rx")
	require.ErrorContains(t, err, "item item-12-rx has no open run")
}

func TestSay_AMessageThatTheAgentDoesNotTakeShowsWithTheReasonAndAgainAtTheEndOfTheRun(t *testing.T) {
	t.Parallel()

	_, client, done := talkingRun(t, 1, func(request AgentRequest, message agent.Message) { request.Talk.Held(message.ID, "a review") })

	id, err := client.Say(testItem, TalkMessage{Sender: "cli:ann", Text: "approve it"})
	require.NoError(t, err)
	require.NoError(t, receive(t, done).err)

	entries := followedAll(t, client)
	require.Len(t, entries, 2)
	assert.Equal(t, EntryHeld, entries[0].Kind)
	assert.Equal(t, "a review", entries[0].Message.Reason)
	assert.Equal(t, EntryUnread, entries[1].Kind)
	assert.Equal(t, "approve it", entries[1].Text)
	assert.Equal(t, id, entries[1].Message.ID)
}

func TestSay_RefusesAMessageThatNoRunCanTake(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	_, err := harness.engine(t).Run(testItem, testProject)
	require.NoError(t, err)

	client := harness.client(t, testVersion)

	for name, test := range map[string]struct {
		target string
		msg    TalkMessage
		want   string
	}{
		"ended_item":  {target: testItem, msg: TalkMessage{Text: "hi"}, want: "item " + testItem + " has no open run"},
		"ended_run":   {target: runID(testItem, 1), msg: TalkMessage{Text: "hi"}, want: "item " + testItem + " has no open run"},
		"no_run":      {target: "fix-none", msg: TalkMessage{Text: "hi"}, want: "item fix-none has no open run"},
		"empty":       {target: testItem, msg: TalkMessage{Text: " \n"}, want: "the message is empty"},
		"over_cap":    {target: testItem, msg: TalkMessage{Text: strings.Repeat("a", workflow.MaxMessageBytes+1)}, want: "the message is 65537 bytes, and the cap is 65536"},
		"refused_key": {target: testItem, msg: TalkMessage{Text: "hi", Key: "Not A Key"}, want: `key "Not A Key" is not allowed`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			id, err := client.Say(test.target, test.msg)

			require.ErrorContains(t, err, test.want)
			assert.Empty(t, id)
		})
	}
}

func TestListening_NamesTheOpenRunAndItsItemAndRefusesARunOfAnotherBuild(t *testing.T) {
	t.Parallel()

	harness, client, done := talkingRun(t, 1, func(request AgentRequest, message agent.Message) { request.Talk.Told(message.ID) })

	for _, target := range []string{testItem, runID(testItem, 1)} {
		open, err := client.Listening(target)
		require.NoError(t, err)
		assert.Equal(t, TalkRun{ID: runID(testItem, 1), Item: testItem}, open)

		_, err = harness.client(t, "v-other").Listening(target)
		require.ErrorIs(t, err, errStranded)
	}

	_, err := client.Say(testItem, TalkMessage{Text: "go"})
	require.NoError(t, err)
	require.NoError(t, receive(t, done).err)
}

// noted is what a listener wrote to the stream.
type noted struct {
	kind EntryKind
	text string
	note TalkNote
}

// testListener is a listener of the call agent:a#1 over a list of messages and of earlier entries. It returns what the listener writes and warns.
func testListener(stored []storedTalk, earlier ...AgentEntry) (*listener, *[]noted, *[]error) {
	var (
		wrote  []noted
		warned []error
	)

	return &listener{
		in:      PhaseInput{Run: "item-1-r1", Call: "agent:a#1"},
		stored:  func(context.Context) ([]storedTalk, error) { return stored, nil },
		earlier: func() ([]AgentEntry, error) { return earlier, nil },
		write:   func(kind EntryKind, text string, note TalkNote) { wrote = append(wrote, noted{kind, text, note}) },
		warn:    func(err error) { warned = append(warned, err) },
		byUUID:  map[string]storedTalk{},
	}, &wrote, &warned
}

func TestListener_AStartGetsTheMessagesThatItsSessionDoesNotHold(t *testing.T) {
	t.Parallel()

	told := func(call, session string) AgentEntry {
		return AgentEntry{Kind: EntryTold, Message: &TalkNote{ID: "m1", Call: call, Session: session}}
	}

	for name, test := range map[string]struct {
		earlier AgentEntry
		resumes string
		due     int
	}{
		"never_told":               {earlier: AgentEntry{Kind: EntryHeld, Message: &TalkNote{ID: "m1", Call: "agent:a#1"}}, due: 1},
		"told_to_another_call":     {earlier: told("agent:b#1", "s1"), due: 0},
		"told_and_resumed":         {earlier: told("agent:a#1", "s1"), resumes: "s1", due: 0},
		"told_and_resumed_another": {earlier: told("agent:a#1", "s1"), resumes: "s2", due: 1},
		"told_and_started_fresh":   {earlier: told("agent:a#1", "s1"), due: 1},
		"told_to_a_nameless_start": {earlier: told("agent:a#1", ""), due: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			l, _, _ := testListener([]storedTalk{{ID: "m1", Text: "hi"}}, test.earlier)

			assert.Len(t, l.due(t.Context(), test.resumes), test.due)
		})
	}
}

func TestListener_ASecondStartGivesTheMessageTheSameID(t *testing.T) {
	t.Parallel()

	first, _, _ := testListener([]storedTalk{{ID: "m1"}, {ID: "m2"}})
	second, _, _ := testListener([]storedTalk{{ID: "m1"}, {ID: "m2"}})
	got := first.due(t.Context(), "")

	assert.Equal(t, got, second.due(t.Context(), ""), "the agent CLI drops the second copy of a message by its id")
	assert.NotEqual(t, got[0].ID, got[1].ID)
}

func TestListener_AMessageThatArrivesBeforeTheSessionHasANameWaitsForIt(t *testing.T) {
	t.Parallel()

	l, wrote, _ := testListener([]storedTalk{{ID: "m1", Text: "hi"}, {ID: "m2", Text: "ho"}})
	due := l.due(t.Context(), "")
	l.got(due[0].ID)
	assert.Empty(t, *wrote)

	l.named("s1")

	first := noted{EntryTold, "hi", TalkNote{ID: "m1", Call: "agent:a#1", Session: "s1"}}
	assert.Equal(t, []noted{first}, *wrote)

	l.got(due[1].ID)
	assert.Equal(t, []noted{first, {EntryTold, "ho", TalkNote{ID: "m2", Call: "agent:a#1", Session: "s1"}}}, *wrote, "a later message is written at once, before the agent ends")
}

func TestListener_AnAgentThatNeverNamesItsSessionStillLeavesTheEntry(t *testing.T) {
	t.Parallel()

	l, wrote, _ := testListener([]storedTalk{{ID: "m1", Text: "hi"}})
	l.got(l.due(t.Context(), "")[0].ID)
	l.finish()

	assert.Equal(t, []noted{{EntryTold, "hi", TalkNote{ID: "m1", Call: "agent:a#1"}}}, *wrote)
}

func TestListener_AFailedReadGivesNoMessageAndIsLoggedOnce(t *testing.T) {
	t.Parallel()

	l, _, warned := testListener([]storedTalk{{ID: "m1"}})
	l.earlier = func() ([]AgentEntry, error) { return nil, errFake }

	assert.Empty(t, l.due(t.Context(), ""), "a message whose earlier delivery is unknown is not sent")
	assert.Empty(t, l.due(t.Context(), ""))
	assert.Equal(t, []error{errFake}, *warned)
}

func TestListener_AReadThatTheEndOfTheAgentCutIsNotLogged(t *testing.T) {
	t.Parallel()

	l, _, warned := testListener(nil)
	l.stored = func(context.Context) ([]storedTalk, error) { return nil, context.Canceled }

	ctx, stop := context.WithCancel(t.Context())
	stop()

	assert.Empty(t, l.due(ctx, ""))
	assert.Empty(t, *warned)
}

func TestListen_AStoreThatCannotBeReadIsLoggedAndGivesNoMessage(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)
	engine.places = brokenPlaces(t)

	s, _, _ := recordedStreamer(0)

	assert.Empty(t, engine.listen(t.Context(), PhaseInput{Item: testItem}, s).due(t.Context(), ""))
}

func TestTalkEntries_AClosedStoreIsAnError(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)
	require.NoError(t, dbos.Shutdown(client.flow, time.Second))

	_, err := talkEntries(client.store(), "item-1-r1")
	require.Error(t, err)
}

func TestTalk_AStoreWithNoMessageTableNamesTheRead(t *testing.T) {
	t.Parallel()

	places := newPlaceStore(config.Database{}, t.TempDir())
	t.Cleanup(func() { require.NoError(t, places.Close()) })

	_, err := places.talk(t.Context(), "item-1-r1")
	require.ErrorContains(t, err, "read the messages")

	_, err = brokenPlaces(t).talk(t.Context(), "item-1-r1")
	require.ErrorContains(t, err, "open the store to read the messages")
}

func TestInboxTable_IsInTheSchemaOfTheLibraryOnPostgres(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase("postgres://beehest@127.0.0.1:1/beehest")
	require.NoError(t, err)
	t.Cleanup(database.Close)

	assert.Equal(t, "dbos.notifications", inboxTable(database))
	assert.Equal(t, "notifications", inboxTable(config.Database{}))
}

func TestScanTalk_ARowThatIsNoMessageFailsTheRead(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	for name, query := range map[string]string{
		"not_json": "SELECT 'x', 1",
		"no_time":  "SELECT '{}', NULL",
	} {
		rows, err := db.QueryContext(t.Context(), query)
		require.NoError(t, err)

		_, err = scanTalk(rows)
		require.ErrorContains(t, err, "read a message", name)
		require.NoError(t, rows.Close())
	}
}

func TestFollow_MessagesThatCannotBeReadAtTheEndAreAnError(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	_, err := harness.engine(t).Run(testItem, testProject)
	require.NoError(t, err)

	client := harness.client(t, testVersion)
	require.ErrorContains(t, (&Client{places: brokenPlaces(t)}).unread(t.Context(), "r", nil, func(FollowedEntry) {}), "open the store to read the messages")
	assert.Empty(t, followedAll(t, client))
}

func TestStreamer_AnEntryAboutAMessageIsWrittenAfterTheCut(t *testing.T) {
	t.Parallel()

	s, written, _ := recordedStreamer(0)
	s.resume([]AgentEntry{{Seq: 1, Try: 1, Text: streamCutText}})

	go s.run()

	s.note(EntryTold, "hi", TalkNote{ID: "m1"})
	s.finish()

	assert.Equal(t, []AgentEntry{{Seq: 2, Try: 2, Kind: EntryTold, Text: "hi", Message: &TalkNote{ID: "m1"}}}, *written)
}

func TestStreamer_AnEntryAboutAMessageIsWrittenAfterAFailedWrite(t *testing.T) {
	t.Parallel()

	var written []AgentEntry

	writes, warned := 0, 0
	write := func(entry AgentEntry) error {
		writes++
		if writes == 2 {
			return errFake
		}

		written = append(written, entry)

		return nil
	}
	s := newStreamer(write, agent.Redactor(), func(error) { warned++ })

	s.say(agent.Said{Text: "one"})
	s.say(agent.Said{Text: "lost"})
	s.note(EntryTold, "hi", TalkNote{ID: "m1"})
	s.say(agent.Said{Text: "dropped"})

	go s.run()

	s.finish()

	assert.Equal(t, []AgentEntry{{Seq: 1, Try: 1, Kind: EntryText, Text: "one"}, {Seq: 3, Try: 1, Kind: EntryTold, Text: "hi", Message: &TalkNote{ID: "m1"}}}, written)
	assert.Equal(t, 1, warned)
}

func TestSay_ASecretThatOnlyTheEngineKnowsIsNotInTheStream(t *testing.T) {
	t.Parallel()

	const secret = "only-the-engine-knows-this"

	harness := newHarness(t)
	harness.agents.talk = hears(1, func(request AgentRequest, message agent.Message) { request.Talk.Told(message.ID) })
	harness.opts.Env = map[string]string{"DEPLOY_TOKEN": secret}
	engine := harness.engine(t)
	harness.opts.Env = map[string]string{}
	client := harness.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the agent to run", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})

	_, err := client.Say(testItem, TalkMessage{Sender: "cli:ann", Text: "use " + secret})
	require.NoError(t, err)
	require.NoError(t, receive(t, done).err)

	entries := followedAll(t, client)
	require.Len(t, entries, 1)
	assert.Equal(t, "use [redacted]", entries[0].Text)
}

func TestSay_TheMessagesOfOneMillisecondKeepTheirOrderWhateverTheirKeys(t *testing.T) {
	t.Parallel()

	keys := []string{"z", "", "a", "", "k"}
	harness, client, done := talkingRun(t, len(keys), func(request AgentRequest, message agent.Message) { request.Talk.Told(message.ID) })

	for i, key := range keys {
		_, err := client.Say(testItem, TalkMessage{Key: key, Text: strconv.Itoa(i)})
		require.NoError(t, err)
	}

	require.NoError(t, receive(t, done).err)
	storeExec(t, harness, "UPDATE notifications SET created_at_epoch_ms = 1")

	stored, err := client.places.talk(t.Context(), runID(testItem, 1))
	require.NoError(t, err)

	var texts []string
	for _, one := range stored {
		texts = append(texts, one.Text)
	}

	assert.Equal(t, []string{"0", "1", "2", "3", "4"}, texts)
}

// waitingChildFlow is a run whose child waits for the owner. The text before the spawn goes in front of it.
func waitingChildFlow(before string) string {
	return "def worker(item):\n    wait(name = \"ask\", question = \"What now?\")\n\ndef main(item):\n" + before +
		"    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    gather(runs, name = \"fan\")\n"
}

func TestSay_ARunWithNoAgentOfItsOwnNamesItsOpenChildrenAndStoresNothing(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		flow   string
		open   string
		stored int
	}{
		"only_children":   {flow: waitingChildFlow(""), open: runID("21", 1)},
		"own_agent":       {flow: waitingChildFlow("    agent(name = \"first\", prompt = \"prompts/work.md\", model = \"m\")\n"), open: runID("21", 1), stored: 1},
		"no_child_so_far": {flow: "def main(item):\n    wait(name = \"ask\", question = \"What now?\")\n", open: runID(testItem, 1), stored: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			harness.flowIs(t, test.flow)
			engine := harness.engine(t)
			client := harness.client(t, testVersion)

			runInBackground(engine, testItem)
			pollRunState(t, client, test.open, runRunning)

			_, err := client.Say(testItem, TalkMessage{Text: "hi"})
			if test.stored == 0 {
				require.ErrorIs(t, err, errNoOwnAgent)
				require.EqualError(t, err, "the text was not sent: run "+runID(testItem, 1)+" has started no agent step of its own. Its agents work in the runs that it started. Send the text to one of these open runs: "+runID("21", 1))
			} else {
				require.NoError(t, err)
			}

			stored, err := client.places.talk(t.Context(), runID(testItem, 1))
			require.NoError(t, err)
			assert.Len(t, stored, test.stored)
		})
	}
}

func TestSay_APassOfARoundNamesTheOpenRunsThatAnEarlierPassStarted(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, strings.Replace(adoptFlow, `command(name = "w", run = ["w"])`, `wait(name = "ask", question = "What now?")`, 1)), modeOff())
	require.NoError(t, err)
	pollRunState(t, client, passID(testRoundBase, 1, 1), runRunning)
	pollRunState(t, client, runID("21", 1), runRunning)

	_, err = client.Say(testRound, TalkMessage{Text: "hi"})

	require.ErrorIs(t, err, errNoOwnAgent)
	assert.ErrorContains(t, err, "open runs: "+runID("21", 1))
}

func TestSameRound_JoinsTheRunsOfOneRoundKeyOnly(t *testing.T) {
	t.Parallel()

	first := runID(testRound, 1)

	assert.True(t, sameRound(first, passID(testRoundBase, 1, 2)))
	assert.True(t, sameRound(passID(testRoundBase, 1, 1), passID(testRoundBase, 1, 2)))
	assert.False(t, sameRound(first, passID(testRoundBase+"0", 1, 1)))
	assert.False(t, sameRound(runID("1", 1), runID("1", 2)), "an item that is no round has no round key")
}

func TestListener_ALateTurnThatDidNotEndWellIsWrittenWithTheReason(t *testing.T) {
	t.Parallel()

	l, wrote, _ := testListener([]storedTalk{{ID: "m1", Text: "hi"}})
	id := l.due(t.Context(), "")[0].ID

	l.talk(time.Second).Cut(id, "reached a cap")

	assert.Equal(t, []noted{{EntryCut, "hi", TalkNote{ID: "m1", Call: "agent:a#1", Reason: "reached a cap"}}}, *wrote)
}

func TestStreamRead_ThePageLeavesOutTheMessagesOfThePeople(t *testing.T) {
	t.Parallel()

	page, size := streamRead{}, 0
	left := page.take("p1", []AgentEntry{{Seq: 1, Kind: EntryTold, Text: "hi", Message: &TalkNote{ID: "m1"}}, {Seq: 2, Kind: EntryText, Text: "done"}}, workflow.StreamCursor{}, &size)

	assert.False(t, left)
	assert.Equal(t, []AgentEntry{{Seq: 2, Kind: EntryText, Text: "done"}}, page.Entries, "the parent workflow never reads the words of a person as the output of the agent")
}

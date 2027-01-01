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
	"github.com/tobocop2/beehest/internal/workflow"
)

// debounceWindow is the window of the tests. It is long enough that a read right after a start sees the delayed run, and short enough that a test waits for the end of it.
const debounceWindow = 2 * time.Second

// debounceFiles writes one workflow file for each tag. The tag makes the bytes differ, so the pinned file of a run tells which start the run took.
func debounceFiles(t *testing.T, tags ...string) []string {
	t.Helper()

	files := make([]string, 0, len(tags))
	for _, tag := range tags {
		files = append(files, writeFlow(t, "def main(item):\n    wait(name = \"ask\", question = \"What now?\")\n# "+tag+"\n"))
	}

	return files
}

// TestClientJoin_ANewRunReadsNoMessageOfAnEarlierRunWithItsID starts a run from a client on a new store, while the messages of the deleted store are still there and before an engine removes them.
// A second start in the window takes over the delayed run, and that run keeps the messages that it got.
func TestClientJoin_ANewRunReadsNoMessageOfAnEarlierRunWithItsID(t *testing.T) {
	t.Parallel()

	for name, options := range map[string][]RunOption{"debounced": {RunDebounce(time.Hour)}, "at once": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				engine, err := NewEngine(t.Context(), h.opts, h.deps())
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

				client := engine.asClient()
				in, err := pinnedInput(engine.checker, testItem, testProject, debounceFiles(t, "only")[0], append(options, modeOff())...)
				require.NoError(t, err)

				require.NoError(t, sendEnvelope(t.Context(), engine.inbox, testRun, chat("old", "1")))
				require.NoError(t, sendEnvelope(t.Context(), engine.inbox, "item-9-r1", chat("other", "1")))

				handle, err := client.planHandle(t.Context(), in)
				require.NoError(t, err)
				require.Equal(t, testRun, handle.GetWorkflowID())
				require.Empty(t, messagesOf(t, engine, testRun), "the message of the earlier run is gone")
				require.Len(t, messagesOf(t, engine, "item-9-r1"), 1, "another run keeps its messages")

				require.NoError(t, sendEnvelope(t.Context(), engine.inbox, testRun, chat("new", "2")))
				handle, err = client.planHandle(t.Context(), in)
				require.NoError(t, err)
				require.Equal(t, testRun, handle.GetWorkflowID())
				require.Len(t, messagesOf(t, engine, testRun), 1, "the run keeps a message that came after its start")
			})
		})
	}
}

func TestClientJoin_AnInboxThatCannotBeReadStartsNoRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.engine(t).asClient()
	in, err := pinnedInput(client.checker, testItem, testProject, debounceFiles(t, "only")[0], modeOff())
	require.NoError(t, err)

	client.inbox = brokenInbox(t)
	_, err = client.planHandle(t.Context(), in)
	require.ErrorContains(t, err, "list the runs with messages")

	_, found, err := latestRun(client.store(), testItem)
	require.NoError(t, err)
	require.False(t, found)
}

// messagesOf reads the messages to the run on the topic of the tests.
func messagesOf(t *testing.T, engine *Engine, id string) []inbox.Message {
	t.Helper()

	all, err := engine.inbox.Topic(t.Context(), id, "chat")
	require.NoError(t, err)

	return all
}

// debounceFileOf returns the file that the stored input of the run pins.
func debounceFileOf(t *testing.T, r run) string {
	t.Helper()

	in, err := r.input()
	require.NoError(t, err)

	return in.File
}

// debouncedRunIs reports whether the item has one run, in the status, with the id and the file.
func debouncedRunIs(t *testing.T, c *Client, status dbos.WorkflowStatusType, id, file string) bool {
	t.Helper()

	runs := replaceRuns(t, c, testItem)

	return len(runs) == 1 && runs[0].Status.Status == status && runs[0].Status.ID == id && debounceFileOf(t, runs[0]) == file
}

// wallNow is a reading of the wall clock with no monotonic reading, so a comparison with it uses the wall clock.
// The store holds a debounce deadline on the wall clock. The monotonic clock stops while the host sleeps, so it reads a right start as early.
func wallNow() time.Time { return time.Now().Round(0) }

// assertStartedNoEarlierThan checks the start that the store records for the run of the item.
func assertStartedNoEarlierThan(t *testing.T, c *Client, earliest time.Time) {
	t.Helper()

	started := replaceRuns(t, c, testItem)[0].Status.StartedAt
	assert.False(t, started.Before(earliest.Add(-storeResolution)), "the run started at %s, before its window ended at %s", started, earliest)
}

func TestDebounce_AStartWaitsForTheWindowAndThenRunsOnceUnderTheFirstAttemptId(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "only")

	began := wallNow()

	startFile(engine, testItem, testProject, files[0], RunDebounce(debounceWindow))

	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", files[0]) }, "the start stores a delayed run under the id of attempt 1")

	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusPending, "item-12-r1", files[0]) }, "the run starts when the window ends")
	assertStartedNoEarlierThan(t, client, began.Add(debounceWindow))

	in, err := replaceRuns(t, client, testItem)[0].input()
	require.NoError(t, err)
	assert.Zero(t, in.Debounce, "the window is an instruction of the start, so the store holds none")

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_ABurstOfStartsFromTheEngineAndTheClientGivesOneRunWithTheInputOfTheLastStart(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "b1", "b2", "b3", "b4")

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	joined := make(chan error, len(files))

	for i, file := range files {
		if i%2 == 0 {
			startFile(engine, testItem, testProject, file, RunDebounce(debounceWindow))
		} else {
			go func() {
				_, err := client.JoinRun(ctx, testItem, testProject, file, modeOff(), RunDebounce(debounceWindow))
				joined <- err
			}()
		}

		soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", file) }, "the start took the place of the earlier start, and the run keeps the id of the first")
	}

	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusPending, "item-12-r1", files[3]) }, "one run starts, with the file of the last start")

	require.NoError(t, client.Cancel(testItem))

	for range 2 {
		// A join waits for the run that its bounce kept, so the cancel of that run ends it. Its error is the cancel.
		require.Error(t, <-joined)
	}
}

func TestDebounce_AStartAfterTheWindowMakesANewRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "early", "late")

	startFile(engine, testItem, testProject, files[0], RunDebounce(debounceWindow))
	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusPending, "item-12-r1", files[0]) }, "the first run started")
	require.NoError(t, client.Cancel(testItem))

	startFile(engine, testItem, testProject, files[1], RunDebounce(debounceWindow))

	soon(t, func() bool {
		runs := replaceRuns(t, client, testItem)

		return len(runs) == 2 && runs[0].Status.Status == dbos.WorkflowStatusCancelled && runs[1].Status.ID == "item-12-r2" && runs[1].delayed() && debounceFileOf(t, runs[1]) == files[1]
	}, "the start after the run ended is a new attempt in its own window")

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_AStartWithAWindowJoinsARunThatHasStarted(t *testing.T) {
	t.Parallel()

	_, engine, client := openRunRig(t)
	files := debounceFiles(t, "dropped")

	startFile(engine, testItem, testProject, files[0], RunDebounce(debounceWindow))

	staysTrue(t, func() bool {
		runs := replaceRuns(t, client, testItem)

		return len(runs) == 1 && runs[0].Status.Status == dbos.WorkflowStatusPending
	}, "the run that started is joined: no delayed run, no new attempt")
}

func TestDebounce_AStartWithNoWindowStartsAtOnce(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "now")

	startFile(engine, testItem, testProject, files[0], RunDebounce(0))

	soon(t, func() bool {
		runs := replaceRuns(t, client, testItem)

		return len(runs) == 1 && runs[0].Status.Status == dbos.WorkflowStatusPending
	}, "the run starts with no delay")

	staysTrue(t, func() bool { return !replaceRuns(t, client, testItem)[0].delayed() }, "no window holds the run")

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_AReplacingBurstCancelsTheStaleRunAtOnceAndLaterStartsBounceTheDelayedRun(t *testing.T) {
	t.Parallel()

	_, engine, client := openRunRig(t)
	files := debounceFiles(t, "r1", "r2", "r3")
	start := func(file string) {
		startFile(engine, testItem, testProject, file, RunOnOpen(workflow.OnOpenReplace), RunDebounce(debounceWindow))
	}

	start(files[0])

	soon(t, func() bool {
		runs := replaceRuns(t, client, testItem)

		return len(runs) == 2 && runs[0].Status.Status == dbos.WorkflowStatusCancelled && runs[1].delayed() && debounceFileOf(t, runs[1]) == files[0]
	}, "the first start cancels the stale run at once, while the new run still waits for its window")

	for _, file := range files[1:] {
		start(file)

		soon(t, func() bool {
			runs := replaceRuns(t, client, testItem)

			return len(runs) == 2 && runs[1].Status.ID == "item-12-r2" && runs[1].delayed() && debounceFileOf(t, runs[1]) == file
		}, "a later start bounces the delayed run: it is not canceled, and it keeps its id")
	}

	soon(t, func() bool {
		runs := replaceRuns(t, client, testItem)

		return len(runs) == 2 && runs[1].Status.Status == dbos.WorkflowStatusPending && debounceFileOf(t, runs[1]) == files[2]
	}, "one new run starts, with the input of the last start")

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_AStartForAnotherProjectIsRefusedWhileTheWindowIsOpen(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "mine", "theirs")

	startFile(engine, testItem, testProject, files[0], RunDebounce(debounceWindow))
	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", files[0]) }, "the first start holds its window")

	for _, policy := range []workflow.OnOpen{workflow.OnOpenJoin, workflow.OnOpenReplace} {
		ctx, cancel := context.WithTimeout(t.Context(), refusalWait)
		_, err := client.JoinRun(ctx, testItem, "other", files[1], modeOff(), RunOnOpen(policy), RunDebounce(debounceWindow))

		cancel()
		require.ErrorIs(t, err, errProjectConflict, policy)
	}

	assert.True(t, debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", files[0]) || debouncedRunIs(t, client, dbos.WorkflowStatusPending, "item-12-r1", files[0]), "the refused starts changed nothing")
}

func TestDebounce_ANegativeWindowIsRefusedByTheEngineAndTheClientAndStartsNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "x")
	sentence := `debounce is "-1s", which must be above zero. Write a duration such as "30s", or leave debounce out to start at once`

	refused := refusedAtOnce(t, startFile(engine, testItem, testProject, files[0], RunDebounce(-time.Second)))
	require.EqualError(t, refused.err, sentence)

	ctx, cancel := context.WithTimeout(t.Context(), refusalWait)
	defer cancel()

	_, err := client.JoinRun(ctx, testItem, testProject, files[0], modeOff(), RunDebounce(-time.Second))
	require.EqualError(t, err, sentence)

	assert.Empty(t, replaceRuns(t, client, testItem), "a refused start stores no run")
}

func TestDebounce_AKeyThatAnotherRunHoldsIsReportedAndStartsNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "x")

	in, err := pinnedInput(moduleChecker(t), testItem, testProject, files[0], modeOff())
	require.NoError(t, err)

	// A run that no debounce made holds the key of the item on the roots queue.
	_, err = dbos.Enqueue[ItemResult](client.flow, rootsQueueName, itemName, in, dbos.WithEnqueueDeduplicationID(itemName+"-"+testItem), dbos.WithEnqueueApplicationVersion("another-build"))
	require.NoError(t, err)

	in.Debounce = debounceWindow
	_, err = client.debounce(in, 1)

	require.ErrorIs(t, err, dbos.ErrQueueDeduplicated)
	assert.Contains(t, err.Error(), "hold the start of item 12 for 2s")
}

// storeResolution is the step of the time that DBOS stores for a deadline.
const storeResolution = time.Millisecond

// bracket is the wall clock readings of the test just before a call and just after it.
type bracket struct{ before, after time.Time }

// requireStoredDeadlines checks the cap and the window that the store holds for a delayed run against the readings of the calls that set them.
// DBOS reads the wall clock inside a call, so each stored time lies between the reading before the call and the reading after it, whatever the load.
// The cap is set by the first call: it ends debounceHold windows after it. The window end is set by the latest call: it ends one window after it, or at the cap if that comes first.
func requireStoredDeadlines(t *testing.T, row dbos.WorkflowStatus, first, latest bracket, window time.Duration) {
	t.Helper()

	hold := debounceHold * window
	require.False(t, row.DebounceDeadline.IsZero(), "the run has no cap")
	assert.WithinRange(t, row.DebounceDeadline, first.before.Add(hold-storeResolution), first.after.Add(hold+storeResolution), "the cap is not %s after the first start", hold)

	soonest := first.before.Add(hold)
	if end := latest.before.Add(window); end.Before(soonest) {
		soonest = end
	}

	assert.WithinRange(t, row.DelayUntil, soonest.Add(-storeResolution), latest.after.Add(window+storeResolution), "the window is not %s after the latest start, or the cap", window)
}

func TestDebounce_AStreamOfStartsCannotHoldTheRunBackBeyondTenWindows(t *testing.T) {
	t.Parallel()

	// The delay of a delayed run and the cap are DBOS deadlines that DBOS reads from the wall clock when it takes a start, so no test clock can move them.
	// The test decides on lower bounds that load cannot break: a run starts no earlier than its window or its cap says.
	// A pass slower than the window may let the run start by its window. The start is then right, and the test has nothing to say.
	const window = 500 * time.Millisecond

	h := newHarness(t)
	h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "stream-a", "stream-b")

	in, err := pinnedInput(moduleChecker(t), testItem, testProject, files[0], modeOff())
	require.NoError(t, err)

	in.Debounce = window
	began := time.Now()
	last, prior := wallNow(), wallNow()
	sent := ""

	var (
		seen        time.Time
		first, call bracket
	)

	// Each pass is a later start in the window, and it goes only after the store shows the previous bounce: the delayed run holds the file of the previous start.
	// The pass reads the store, so the stream needs no pause. The run must start although the stream goes on.
	for pass := 0; ; pass++ {
		runs := replaceRuns(t, client, testItem)
		seen = wallNow()

		if len(runs) == 1 && !runs[0].delayed() {
			break
		}

		require.Less(t, time.Since(began), eventTimeout, "the stream of starts held the run back past the cap")

		if sent != "" {
			require.Len(t, runs, 1, replaceStates(runs))
			require.Equal(t, sent, debounceFileOf(t, runs[0]), "the store shows the previous bounce")
			requireStoredDeadlines(t, runs[0].Status, first, call, window)
		}

		sent = files[pass%len(files)]
		in.File = sent
		prior, last = last, wallNow()

		_, err := client.debounce(in, 1)
		call = bracket{before: last, after: wallNow()}

		require.NoError(t, err)

		if pass == 0 {
			first = call
		}
	}

	runs := replaceRuns(t, client, testItem)
	require.Len(t, runs, 1, replaceStates(runs))
	assert.False(t, runs[0].delayed(), "the stream of starts held the run back past the cap")

	// A pass that stalls between its read and its start can send the start after the window of the previous start ended. The run has then left its window, the start bounces nothing, and the stored input is still the one of the previous start.
	// The window that started the run is the window of the latest start that took, and the stored input tells which start that is. The start before it took: the pass that sent it read its bounce back.
	took := last
	if debounceFileOf(t, runs[0]) != sent {
		took = prior
	}

	// The run started before the read that found it. It started by its window only if the window of the latest start that took had ended by that read, and by its cap only if the cap had.
	byCap := seen.Sub(first.before)+storeResolution >= debounceHold*window
	byWindow := seen.Sub(took)+storeResolution >= window
	assert.True(t, byCap || byWindow, "the run started %s after the latest start that took and %s after the first: before its window and before its cap, so the bounces did not push it back", seen.Sub(took), seen.Sub(first.before))

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_AStartThatLandsAfterTheWindowEndedLeavesTheStoredInputOfTheRunThatStarted(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "in-window", "after-window")

	in, err := pinnedInput(moduleChecker(t), testItem, testProject, files[0], modeOff())
	require.NoError(t, err)

	in.Debounce = 100 * time.Millisecond
	_, err = client.debounce(in, 1)
	require.NoError(t, err)

	soon(t, func() bool {
		runs := replaceRuns(t, client, testItem)

		return len(runs) == 1 && !runs[0].delayed()
	}, "the run leaves its window")

	in.File = files[1]
	_, err = client.debounce(in, 1)
	require.NoError(t, err)

	runs := replaceRuns(t, client, testItem)
	require.Len(t, runs, 1, replaceStates(runs))
	assert.False(t, runs[0].delayed(), "a start after the window does not put the run back in a window")
	assert.Equal(t, files[0], debounceFileOf(t, runs[0]), "a start after the window does not replace the input of the run that started")

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_TheOpenRunOfAHeldStartIsDelayedUntilTheWindowEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	files := debounceFiles(t, "held")

	startFile(engine, testItem, testProject, files[0], RunDebounce(debounceWindow))

	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", files[0]) }, "the start holds its window")

	open, err := client.OpenRun(testItem)
	require.NoError(t, err)
	assert.True(t, open.Delayed, "the run waits in its window")

	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusPending, "item-12-r1", files[0]) }, "the run starts when the window ends")

	open, err = client.OpenRun(testItem)
	require.NoError(t, err)
	assert.False(t, open.Delayed, "a run that started is not delayed")

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_AStartFromAnotherBuildIsRefusedAndTheDelayedRunKeepsItsInputAndItsVersion(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	other := h.client(t, "another-build")
	files := debounceFiles(t, "stored", "refused")

	in, err := pinnedInput(moduleChecker(t), testItem, testProject, files[0], modeOff())
	require.NoError(t, err)

	in.Debounce = debounceWindow
	stored := other.version
	_, err = other.debounce(in, 1)
	require.NoError(t, err)

	for _, policy := range []workflow.OnOpen{workflow.OnOpenJoin, workflow.OnOpenReplace} {
		refused := refusedAtOnce(t, startFile(engine, testItem, testProject, files[1], RunOnOpen(policy), RunDebounce(debounceWindow)))

		require.ErrorIs(t, refused.err, errStranded, policy)
		assert.Contains(t, refused.err.Error(), "The run started under version "+stored+" and this is "+engine.version, policy)
		assert.Contains(t, refused.err.Error(), "End it there with beehest cancel "+testItem+", then start again", policy)
	}

	runs := replaceRuns(t, client, testItem)
	require.Len(t, runs, 1, replaceStates(runs))
	assert.Equal(t, stored, runs[0].Status.ApplicationVersion, "the version of the delayed run does not move")
	assert.Equal(t, files[0], debounceFileOf(t, runs[0]), "the refused start did not bounce the input")

	require.ErrorIs(t, client.Cancel(testItem), errStranded, "the cancel of this build is refused")
	require.NoError(t, other.Cancel(testItem), "the cancel of the build that stored the run works")

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
	require.NoError(t, err, "the start works after the cancel")
}

func TestDebounce_ARunHeldInItsWindowStartsOnceWithTheLastInputWhenANewEngineTakesTheStateFolder(t *testing.T) {
	t.Parallel()

	const window = 4 * time.Second

	h := newHarness(t)
	files := debounceFiles(t, "first", "last")
	deps := h.deps()

	first, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, first.Launch())
	t.Cleanup(func() { require.NoError(t, first.Shutdown(t.Context())) })

	client := h.client(t, testVersion)
	began := wallNow()
	starts := make([]<-chan runOutcome, 0, len(files))

	for _, file := range files {
		starts = append(starts, startFile(first, testItem, testProject, file, RunDebounce(window)))

		soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", file) }, "the start holds its window")
	}

	// The engine stops while the window is open. Its starts end, and the delayed run stays in the store.
	require.NoError(t, first.Shutdown(t.Context()))

	for _, start := range starts {
		require.Error(t, receive(t, start).err)
	}

	require.Len(t, replaceRuns(t, client, testItem), 1, "the stop keeps the delayed run and makes no second")

	engineOn(t, h, deps)

	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusPending, "item-12-r1", files[1]) }, "the new engine starts the delayed run once, with the input of the last start")
	assertStartedNoEarlierThan(t, client, began.Add(window))
	assert.Len(t, replaceRuns(t, client, testItem), 1)

	require.NoError(t, client.Cancel(testItem))
}

func TestDebounce_TheWindowIsAnInstructionOfTheStartAndTheStoredInputReadsItEmpty(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(ItemInput{Item: testItem, Debounce: debounceWindow})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "ebounce")
	assert.NotContains(t, string(raw), "2000000000")
}

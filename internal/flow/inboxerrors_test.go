package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/inbox"
)

// engineWithDeadStore is an engine whose workflow store is shut down and whose inbox works and holds one message to the run of the test item.
func engineWithDeadStore(t *testing.T) *Engine {
	t.Helper()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	box := inbox.At(config.Database{}, t.TempDir())
	t.Cleanup(func() { require.NoError(t, box.Close()) })
	require.NoError(t, sendEnvelope(t.Context(), box, testRun, chat("kept", "1")))
	engine.inbox = box

	return engine
}

func TestNewEngine_AnInboxFileThatCannotBeOpenedStopsTheEngineAndClosesTheLedger(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	require.NoError(t, os.MkdirAll(filepath.Join(h.opts.StateDir, inbox.FileName), 0o700))

	_, err := NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorContains(t, err, inbox.FileName)
	requireNoLedgerSidecars(t, h.opts.StateDir)
}

func TestRetention_AnInboxThatCannotBeReadKeepsTheRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	finishedRun(t, h)

	engine := idleEngine(t, h)
	working := engine.inbox
	engine.inbox = brokenInbox(t)
	deleteErr, sweepErr := engine.deleteRuns([]string{testRun}), engine.sweepInbox()
	engine.inbox = working

	require.Error(t, deleteErr)
	require.Error(t, sweepErr)

	_, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	assert.True(t, found, "no run is deleted while its messages can stay behind")
}

func TestRetention_AWorkflowStoreThatCannotBeReadKeepsTheMessages(t *testing.T) {
	t.Parallel()

	engine := engineWithDeadStore(t)

	require.Error(t, engine.deleteRuns([]string{testRun}))
	require.ErrorContains(t, engine.sweepInbox(), "list the runs that have messages")

	left, err := engine.inbox.Runs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{testRun}, heldRuns(left))
}

func TestSendKey_AWorkflowStoreThatCannotBeReadNamesTheSender(t *testing.T) {
	t.Parallel()

	_, err := engineWithDeadStore(t).sendKey(envelope{Sender: testRun})
	require.ErrorContains(t, err, "read the run "+testRun+" that sends")
}

func TestPutMessage_AValueThatIsNotJSONStoresNothing(t *testing.T) {
	t.Parallel()

	box := inbox.At(config.Database{}, t.TempDir())
	t.Cleanup(func() { require.NoError(t, box.Close()) })

	require.ErrorContains(t, putMessage(t.Context(), box, testRun, "k", envelope{Topic: "chat", Value: json.RawMessage("{")}), "encode the message k")

	held, err := box.Runs(t.Context())
	require.NoError(t, err)
	assert.Empty(t, held)
}

func TestTakenOf_ARowThatIsNoMessageIsAnError(t *testing.T) {
	t.Parallel()

	_, err := takenOf(testRun, inbox.Message{Key: "k", Envelope: []byte("x")})
	require.ErrorContains(t, err, "read the message k")
}

func TestTellParent_ANoticeThatCannotBeStoredIsLoggedWithBothRuns(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	client := &Client{inbox: brokenInbox(t), logger: slog.New(slog.NewTextHandler(&out, nil))}
	client.tellParent(t.Context(), run{Status: dbos.WorkflowStatus{ID: "item-21-r1", ParentWorkflowID: testRun}})

	assert.Contains(t, out.String(), "cannot tell the parent run")
	assert.Contains(t, out.String(), "run=item-21-r1 parent="+testRun)
}

func TestTellParent_AnEndNoticeThatTheEngineCannotStoreIsLoggedWithTheItemAndTheParent(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	engine := idleEngine(t, newHarness(t))
	working := engine.inbox
	engine.inbox, engine.logger = brokenInbox(t), slog.New(slog.NewTextHandler(&out, nil))
	engine.tellParent(engine.ctx, ItemInput{Item: "21", Parent: testRun})
	engine.inbox = working

	assert.Equal(t, 1, strings.Count(out.String(), "cannot tell the parent run that this run ended"))
	assert.Contains(t, out.String(), "item=21 parent="+testRun)
}

func TestClient_ResumeOnThisBuildOfACanceledRunWithNoInboxModuleAsksForNoSecondCancel(t *testing.T) {
	t.Parallel()

	h, _, other := strandedHarness(t)
	require.NoError(t, h.client(t, testVersion).Cancel(testItem))
	storeExec(t, h, "UPDATE workflow_status SET application_version = '"+testVersion+"+core1.agent1'")

	err := other.ResumeOnThisBuild(testItem)
	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "Finish the run on the build that started it, or start the item again on this one: beehest run "+testItem)
	assert.NotContains(t, err.Error(), "beehest cancel")
}

func TestClient_ResumeOfARunWithNoInboxModuleOffersACancelThereAndNoMove(t *testing.T) {
	t.Parallel()

	h, _, other := strandedHarness(t)
	storeExec(t, h, "UPDATE workflow_status SET application_version = '"+testVersion+"+core1.agent1'")

	err := other.Resume(testItem)
	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "Start version "+testVersion+" to finish it, or end it there with beehest cancel "+testItem+" and start the item again on this one: beehest run "+testItem)
	require.ErrorContains(t, err, "The run cannot move to this build, which does not hold its messages")
	assert.NotContains(t, err.Error(), "--on-this-build")
}

func TestTellParent_TheNoticeIsStoredAfterTheCommandStopped(t *testing.T) {
	t.Parallel()

	box := inbox.At(config.Database{}, t.TempDir())
	t.Cleanup(func() { require.NoError(t, box.Close()) })

	stopped, stop := context.WithCancel(t.Context())
	stop()

	(&Client{inbox: box}).tellParent(stopped, run{Status: dbos.WorkflowStatus{ID: "item-21-r1", ParentWorkflowID: testRun}})

	held, err := box.Runs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{testRun}, heldRuns(held))
}

func TestShutdown_TheInboxIsClosed(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, sendEnvelope(t.Context(), engine.inbox, testRun, chat("c-1", "1")))

	log := filepath.Join(h.opts.StateDir, inbox.FileName+"-wal")
	require.FileExists(t, log)
	require.NoError(t, engine.Shutdown(t.Context()))
	assert.NoFileExists(t, log, "the last connection that closes deletes the file")
}

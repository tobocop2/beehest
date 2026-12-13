package flow

import (
	"bytes"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// refuseSetting makes the state database refuse each write that sets a cancel mark.
	refuseSetting = `CREATE TRIGGER refuse_cancel_mark BEFORE UPDATE OF attributes ON workflow_status WHEN json_extract(NEW.attributes, '$.cancel') IS NOT NULL BEGIN SELECT RAISE(ABORT, 'no cancel mark'); END`
	// refuseClearing makes the state database refuse each write that leaves a run with no cancel mark.
	refuseClearing = `CREATE TRIGGER refuse_clear_mark BEFORE UPDATE OF attributes ON workflow_status WHEN json_extract(NEW.attributes, '$.cancel') IS NULL BEGIN SELECT RAISE(ABORT, 'no clear'); END`
)

// refuseAttributes installs one of the triggers above in the state database of the harness.
func refuseAttributes(t *testing.T, h *harness, trigger string) {
	t.Helper()

	_, err := sqlOf(t, h).ExecContext(t.Context(), trigger)
	require.NoError(t, err)
}

// markOn reads the cancel mark of a run through the flow client and reports whether the run holds one.
func markOn(t *testing.T, flow dbos.Client, id string) (cancelMark, bool) {
	t.Helper()

	mark, set, err := readCancel(viewOf(flow, t.TempDir()), id)
	require.NoError(t, err)

	return mark, set
}

// markedOn reports whether a run holds a cancel mark.
func markedOn(t *testing.T, flow dbos.Client, id string) bool {
	t.Helper()

	_, set := markOn(t, flow, id)

	return set
}

// itemMark is the cancel mark of the test item and the test project, with no token.
func itemMark() cancelMark {
	return cancelMark{ItemInput: ItemInput{Item: testItem, Project: testProject}}
}

func TestCancelMark_SetBeforeTheCancelIsReadByAnotherBuild(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)

	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-1"}))

	mark, set := markOn(t, harness.client(t, otherBuild).flow, testRun)

	require.True(t, set, "a reader in another process sees the mark")
	assert.Equal(t, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-1"}, mark)
}

func TestCancelMark_SurvivesTheStopOfTheExecutorAfterTheCancel(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)

	reader := harness.client(t, otherBuild).flow
	mark, set := markOn(t, reader, testRun)

	require.True(t, set)
	assert.Equal(t, "owner-12", mark.Owner, "the mark holds the claim that the run held at the cancel")

	rows, err := dbos.ListWorkflows(reader, dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status, "the mark and the cancel both outlive the executor")
}

func TestCancelMark_CanBeSetOnACanceledRunThatEnded(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)

	flow := harness.client(t, testVersion).flow
	require.NoError(t, clearCancel(flow, testRun))
	require.False(t, markedOn(t, flow, testRun))

	require.NoError(t, markCancel(flow, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-late"}))

	mark, set := markOn(t, harness.client(t, otherBuild).flow, testRun)
	require.True(t, set)
	assert.Equal(t, "owner-late", mark.Owner)
}

func TestCancelMark_CanBeSetOnACanceledRunThatStillRuns(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)

	harness.agents.gate = make(chan struct{})

	done := runInBackground(engine, testItem)
	t.Cleanup(func() {
		close(harness.agents.gate)
		receive(t, done)
	})

	waitOn(t, condition(func() bool { return harness.agents.running() == 1 }))

	require.NoError(t, engine.cancelTree(testRun))
	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-late"}))

	reader := harness.client(t, otherBuild).flow
	mark, set := markOn(t, reader, testRun)

	require.True(t, set, "the agent still runs, so nothing has cleared the mark")
	assert.Equal(t, "owner-late", mark.Owner)

	rows, err := dbos.ListWorkflows(reader, dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status, "the mark leaves the status as the cancel set it")
}

func TestCancelMark_KeepsTheOtherAttributesOfTheRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)

	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, map[string]any{"earlier": "kept"}, dbos.WithMergeAttributes()))
	require.NoError(t, markCancel(engine.ctx, testRun, itemMark()))
	require.NoError(t, clearCancel(engine.ctx, testRun))

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "kept", rows[0].Attributes["earlier"], "a mark and a clear leave the other keys")
}

func TestCancelMark_AStatusListReturnsTheMarkOfEachCanceledRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)

	rows, err := dbos.ListWorkflows(harness.client(t, otherBuild).flow, dbos.WithFilterStatus(dbos.WorkflowStatusCancelled))
	require.NoError(t, err)

	marks := marksOf(rows, newLogger(&bytes.Buffer{}, runRedactor(nil)))

	require.Contains(t, marks, testRun)
	assert.Equal(t, testItem, marks[testRun].Item)
	assert.Equal(t, testProject, marks[testRun].Project)
}

func TestForgetAttempt_ReportsAMarkThatTheStoreRefusesToClear(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)

	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-1"}))
	refuseAttributes(t, harness, refuseClearing)

	err := forgetAttempt(engine.ctx, engine.dir, testRun, "owner-1")

	require.ErrorContains(t, err, "clear the cancel mark of run "+testRun)
	assert.True(t, markedOn(t, engine.ctx, testRun), "a refused clear leaves the mark")
}

func TestForgetAttempt_KeepsAMarkThatNamesAnotherTokenAndReadsNoMarkOnARunWithNone(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)

	require.NoError(t, forgetAttempt(engine.ctx, engine.dir, testRun, "owner-1"), "a run with no mark has nothing to clear")

	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-2"}))
	require.NoError(t, forgetAttempt(engine.ctx, engine.dir, testRun, "owner-1"))
	assert.True(t, markedOn(t, engine.ctx, testRun), "the mark of a later cancel stays")

	require.NoError(t, markCancel(engine.ctx, testRun, itemMark()))
	require.NoError(t, forgetAttempt(engine.ctx, engine.dir, testRun, "owner-1"))
	assert.False(t, markedOn(t, engine.ctx, testRun), "a mark with no token goes with any attempt")
}

func TestEngineForgetAttempt_LogsAStoreThatCannotBeRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	var out bytes.Buffer

	engine.logger = newLogger(&out, runRedactor(nil))
	engine.forgetAttempt(testRun, "owner-1")

	assert.Contains(t, out.String(), "cannot remove the files of a finished run")
}

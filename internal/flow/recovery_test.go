package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Launch of an engine resumes a run of item 34 and the run ends. A request for item 12 is a different item: it starts its own attempt and does not report the result of item 34.
func TestRunFile_ASuccessRunOfAnotherItemThatTheLaunchResumedIsNotJoined(t *testing.T) {
	t.Parallel()

	const other = "34"

	rig := newAgentRig(t)
	rig.reply(`{"verdict":"ok"}`, exited)

	file := writeFlow(t, afterVerdictFlow)
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(file), "prompts"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "a.md"), []byte("Write to {{ .output_file }}\n"), 0o600))

	rig.crashItemAfterThePhaseEnded(t, other, file)

	next := rig.h.engine(t)

	waitOn(t, condition(func() bool {
		rows, err := dbos.ListWorkflows(next.ctx, dbos.WithFilterName(itemName), dbos.WithFilterStatus(dbos.WorkflowStatusSuccess))

		return err == nil && len(rows) == 1
	}))

	_, err := next.RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Equal(t, 1, storedRuns(t, next), "the item under test starts its own attempt")
	assert.Len(t, rig.h.agents.seen(), 2, "the agent runs once for item 34 and once for item 12")
	assert.Equal(t, []string{"after ok", "after ok"}, rig.h.commands.ran(), "each item reads its own output")
}

// Launch resumes the open run of a crashed engine. When that run ends before RunFile reads the item, RunFile must report its result and start no second attempt.
func TestRunFile_ARunThatTheLaunchResumedAndEndedIsNotRunAgain(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply(`{"verdict":"ok"}`, exited)

	file := writeFlow(t, afterVerdictFlow)
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(file), "prompts"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "a.md"), []byte("Write to {{ .output_file }}\n"), 0o600))

	rig.crashAfterThePhaseEnded(t, file)

	next := rig.h.engine(t)

	waitOn(t, condition(func() bool {
		rows, err := dbos.ListWorkflows(next.ctx, dbos.WithFilterName(itemName), dbos.WithFilterStatus(dbos.WorkflowStatusSuccess))

		return err == nil && len(rows) == 1
	}))

	_, err := next.RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"after ok"}, rig.h.commands.ran(), "the resumed run read the file once")
	assert.Len(t, rig.h.agents.seen(), 1, "the agent does not run again")
}

// The store keeps whole milliseconds, so a run that starts in the millisecond of the Launch can read as older than the Launch.
// A run that this engine started is no run that its Launch resumed, whatever time the store holds for it: a second call starts the next attempt.
func TestRunFile_ARunThatThisEngineStartedRunsAgainWhateverTimeTheStoreHoldsForIt(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	file := writeFlow(t, "def main(item):\n    command(run = [\"c\"])\n")

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.NoError(t, err)

	_, err = sqlOf(t, h).ExecContext(t.Context(), "UPDATE workflow_status SET created_at = created_at - 3600000 WHERE workflow_uuid = ?", runID(testItem, 1))
	require.NoError(t, err)

	_, err = engine.RunFile(testItem, testProject, file, modeOff())
	require.NoError(t, err)

	assert.Equal(t, []string{"c", "c"}, h.commands.ran(), "the second call starts attempt 2 and does not answer with the result of attempt 1")
	assert.Equal(t, 2, storedRuns(t, engine))
}

func TestOpenAtLaunch_HoldsTheOpenItemRunsAndNoEndedOne(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	statuses := []dbos.WorkflowStatusType{
		dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed, dbos.WorkflowStatusSuspended,
		dbos.WorkflowStatusCancelled, dbos.WorkflowStatusSuccess, dbos.WorkflowStatusError,
	}

	for _, status := range statuses {
		_, err := sqlOf(t, h).ExecContext(t.Context(), "INSERT INTO workflow_status (workflow_uuid, status, name) VALUES (?, ?, ?)", "row-"+string(status), string(status), itemName)
		require.NoError(t, err)
	}

	_, err := sqlOf(t, h).ExecContext(t.Context(), "INSERT INTO workflow_status (workflow_uuid, status, name) VALUES (?, ?, ?)", "phase-open", string(dbos.WorkflowStatusPending), phaseName)
	require.NoError(t, err)

	require.NoError(t, engine.noteOpenRuns())

	assert.Equal(t, map[string]bool{"row-PENDING": true, "row-ENQUEUED": true, "row-DELAYED": true, "row-SUSPENDED": true}, engine.openAtLaunch,
		"an ended item run, a canceled one with no move and an open run that is no item run are not open item runs")
}

// A mover cancels a run before it rewinds it. While move.lock is held the run is open, so a call that the run answers after it ends joins it and does not start a second attempt.
func TestOpenAtLaunch_HoldsARunThatALiveMoverCanceledAndHasNotRewound(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)

	_, err := sqlOf(t, h).ExecContext(t.Context(), "INSERT INTO workflow_status (workflow_uuid, status, name) VALUES (?, ?, ?)", "moving", string(dbos.WorkflowStatusCancelled), itemName)
	require.NoError(t, err)
	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, "moving", map[string]any{moveAttribute: moveMark{To: engine.version, Queue: itemsQueueName}}, dbos.WithMergeAttributes()))

	require.NoError(t, engine.noteOpenRuns())
	assert.Empty(t, engine.openAtLaunch, "with move.lock free the mover ended or died, so the canceled run is not open")

	held := lockFile(engine.dir, moveLockName)
	require.NoError(t, held.Lock())
	t.Cleanup(func() { require.NoError(t, held.Unlock()) })

	require.NoError(t, engine.noteOpenRuns())
	assert.Equal(t, map[string]bool{"moving": true}, engine.openAtLaunch, "with move.lock held the mover lives, so the canceled run is open")
}

func TestLaunch_AnEngineThatCannotListItsOpenItemRunsFailsItsLaunch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	require.ErrorContains(t, engine.Launch(), "list the runs open at the launch")
}

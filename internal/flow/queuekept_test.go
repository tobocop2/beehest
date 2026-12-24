package flow

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"
)

// canceledRootRun starts a run that waits for an answer on the roots queue, cancels it, and returns the client that read it and the stored row.
func canceledRootRun(t *testing.T) (*Client, dbos.WorkflowStatus) {
	t.Helper()

	harness := newHarness(t)
	harness.engine(t)
	client := harness.client(t, testVersion)

	in, err := pinnedInput(moduleChecker(t), testItem, testProject, writeFlow(t, bodyFlow("wait(name = \"ask\", question = \"What now?\")\n")), modeOff())
	require.NoError(t, err)

	_, err = client.planAndHandle(t.Context(), in)
	require.NoError(t, err)

	waitOn(t, waiting[struct{}]{what: "the open run to show a question", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		infos, statusErr := client.Status()

		return struct{}{}, statusErr == nil && len(infos) == 1 && infos[0].Question != "", nil
	}})
	require.NoError(t, client.Cancel(testItem))

	return client, storedRun(t, client, testRun)
}

func TestCancel_ACanceledRootRunKeepsTheRootsQueue(t *testing.T) {
	t.Parallel()

	_, row := canceledRootRun(t)

	require.Equal(t, dbos.WorkflowStatusCancelled, row.Status)
	assert.Equal(t, rootsQueueName, row.QueueName, "the library keeps the queue of a canceled run")
}

func TestResume_ACanceledRootRunGoesBackToTheRootsQueue(t *testing.T) {
	t.Parallel()

	client, row := canceledRootRun(t)

	require.Equal(t, dbos.WorkflowStatusCancelled, row.Status)
	require.NoError(t, client.Resume(testItem))

	assert.Equal(t, rootsQueueName, storedRun(t, client, testRun).QueueName, "a resumed root run waits for a slot of its queue")
}

func TestStoreView_ACanceledRowWithItsQueueAndNoMarkIsNotOpen(t *testing.T) {
	t.Parallel()

	client, row := canceledRootRun(t)

	require.Equal(t, rootsQueueName, row.QueueName)

	_, marked := moveMarkOf(row)
	require.False(t, marked, "no move marked the run")

	open, err := client.store().Open(t.Context(), rootsQueueName)
	require.NoError(t, err)
	assert.Empty(t, open, "a canceled run that keeps its queue is not an open run of that queue")
}

func TestReopen_ACanceledItemRunGoesBackToTheQueueItRanOn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		row  dbos.WorkflowStatus
		want string
	}{
		{"a_row_that_keeps_its_queue_returns_it_and_not_the_queue_of_its_input_depth", dbos.WorkflowStatus{Name: itemName, Status: dbos.WorkflowStatusCancelled, QueueName: itemsQueueOf(2), Input: `{"depth":1}`}, itemsQueueOf(2)},
		{"a_row_canceled_by_an_older_library_returns_the_queue_of_its_depth", dbos.WorkflowStatus{Name: itemName, Status: dbos.WorkflowStatusCancelled, Input: `{"depth":2}`}, itemsQueueOf(2)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := itemRewindQueue(tc.row)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGate_AHeldGateWhoseJobIsCanceledKeepsTheJobOnItsSlotQueue(t *testing.T) {
	t.Parallel()

	rig := newHoldRig(t, newStopGate("1"))

	first := queueHostGate(rig.engine, "project-a", "1", "A", "box")
	rig.expect(t, "start 1")

	running := rig.attemptsOfRunningJob(t)

	before, found, err := rig.client.readGate("1")
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, before.job)
	require.NotEmpty(t, before.job.QueueName, "a running job sits on its slot queue")

	require.NoError(t, rig.client.HoldGate("1"))
	rig.h.tick(t)
	receive(t, running)

	held, found, err := rig.client.readGate("1")
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, held.job)
	require.Equal(t, dbos.WorkflowStatusCancelled, held.job.Status)
	assert.Equal(t, before.job.QueueName, held.job.QueueName, "the canceled job keeps its slot queue")

	require.NoError(t, rig.client.ReleaseGate("1"))
	rig.expect(t, "start 1")
	rig.let("1")
	rig.expect(t, "end 1")
	require.NoError(t, receive(t, first).err)
}

func TestFork_AForkOfAPrioritizedRunTakesItsPriority(t *testing.T) {
	t.Parallel()

	const priority = 7

	w := forkSeed(t)

	storeExec(t, w.h, fmt.Sprintf("UPDATE workflow_status SET priority = %d WHERE workflow_uuid = '%s'", priority, testRun))
	require.Equal(t, priority, w.row(t, testRun).Priority)

	id := w.fork(t, testRun, "command:two#2", nil)

	assert.Equal(t, priority, w.row(t, id).Priority, "the fork keeps the place of the run it came from on the roots queue")
}

func TestRuns_ASQLitePrefixReadMatchesCaseAndWildcardsLiterally(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		item string
		have string
	}{
		{"a_prefix_in_other_case_finds_no_run", "12", "ITEM-12-r1"},
		{"an_underscore_in_the_item_is_no_wildcard", "fix-a_b", "item-fix-axb-r1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			client := harness.client(t, testVersion)

			_, err := sqlOf(t, harness).ExecContext(t.Context(), "INSERT INTO workflow_status (workflow_uuid, status, name) VALUES (?, ?, ?)",
				tc.have, string(dbos.WorkflowStatusSuccess), itemName)
			require.NoError(t, err)

			_, err = client.attemptsOf(tc.item)
			require.ErrorIs(t, err, errNoSuchRun, "the store holds %s, which is not a run of item %s", tc.have, tc.item)
		})
	}
}

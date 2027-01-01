package flow

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// agentCalls counts the agent requests that the fake agents received.
func agentCalls(h *harness) int {
	h.agents.mu.Lock()
	defer h.agents.mu.Unlock()

	return len(h.agents.requests)
}

// waitForFailed waits until the run with this id reads as failed.
func waitForFailed(t *testing.T, c *Client, id string) {
	t.Helper()

	waitOn(t, waiting[RunState]{what: "run " + id + " to read as failed", read: func() (RunState, bool, error) {
		infos, err := c.Status()
		if err != nil {
			return "", false, err
		}

		for _, info := range infos {
			if info.ID == id {
				return info.State, info.State == runFailed, nil
			}
		}

		return "", false, nil
	}})
}

// closedRow is the row of a run that failed at the time ended, with the given closed mark.
func closedRow(id string, ended time.Time, attributes map[string]any) dbos.WorkflowStatus {
	return dbos.WorkflowStatus{ID: id, Status: dbos.WorkflowStatusError, CompletedAt: ended, Attributes: attributes}
}

func TestStoreView_AFailedRowReadsCancelledOnlyWithAClosedMarkOfItsOwnRunAndFailure(t *testing.T) {
	t.Parallel()

	ended := time.UnixMilli(1_700_000_000_000)
	mark := func(run string, completed int64) map[string]any {
		return map[string]any{closedAttribute: closedMark{Run: run, Completed: completed}}
	}

	cases := map[string]struct {
		row  dbos.WorkflowStatus
		want dbos.WorkflowStatusType
	}{
		"the_mark_of_the_row_reads_canceled":       {closedRow("item-12-r1", ended, mark("item-12-r1", ended.UnixMilli())), dbos.WorkflowStatusCancelled},
		"another_run_id_reads_failed":              {closedRow("item-12-r2", ended, mark("item-12-r1", ended.UnixMilli())), dbos.WorkflowStatusError},
		"another_completion_time_reads_failed":     {closedRow("item-12-r1", ended.Add(time.Second), mark("item-12-r1", ended.UnixMilli())), dbos.WorkflowStatusError},
		"a_cleared_mark_reads_failed":              {closedRow("item-12-r1", ended, map[string]any{closedAttribute: nil}), dbos.WorkflowStatusError},
		"no_mark_reads_failed":                     {closedRow("item-12-r1", ended, nil), dbos.WorkflowStatusError},
		"a_zero_completion_time_reads_failed":      {closedRow("item-12-r1", time.Time{}, mark("item-12-r1", 0)), dbos.WorkflowStatusError},
		"a_mark_that_is_no_object_reads_failed":    {closedRow("item-12-r1", ended, map[string]any{closedAttribute: "closed"}), dbos.WorkflowStatusError},
		"a_mark_that_cannot_be_read_reads_failed":  {closedRow("item-12-r1", ended, map[string]any{closedAttribute: make(chan int)}), dbos.WorkflowStatusError},
		"a_run_that_is_not_failed_keeps_its_state": {dbos.WorkflowStatus{ID: "item-12-r1", Status: dbos.WorkflowStatusSuccess, CompletedAt: ended, Attributes: mark("item-12-r1", ended.UnixMilli())}, dbos.WorkflowStatusSuccess},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rows, err := storeView{}.settled([]dbos.WorkflowStatus{c.row})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, c.want, rows[0].Status)
			assert.Equal(t, c.want == dbos.WorkflowStatusCancelled, hasClosedMark(c.row) && c.row.Status == dbos.WorkflowStatusError)
		})
	}
}

func TestCancel_AFailedRunStaysFailedInTheStoreAndReadsCancelled(t *testing.T) {
	t.Parallel()

	harness, _, other := failedOnOtherBuild(t)

	require.NoError(t, other.Cancel(testItem))

	assert.Equal(t, dbos.WorkflowStatusError, statusIn(t, harness, testRun), "the store holds the run as failed: the closed mark ends it")
	requireClosedWithItsError(t, other, testRun)

	rows, err := other.store().List(dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status, "the store view reads the run as canceled")

	open, err := other.store().Open(t.Context(), "")
	require.NoError(t, err)
	assert.Empty(t, open, "a closed run is not open")
}

func TestCancel_ACancelOfAFailedRunWithNoCompletionTimeIsRefused(t *testing.T) {
	t.Parallel()

	harness, _, other := failedOnOtherBuild(t)
	storeExec(t, harness, "UPDATE workflow_status SET completed_at = NULL WHERE workflow_uuid = '"+testRun+"'")

	err := other.Cancel(testItem)
	require.ErrorIs(t, err, errNoCompletion)
	require.ErrorContains(t, err, testRun)

	requireFailedWithItsError(t, other, testRun)
}

func TestPendingCancels_ListsAClosedFailedRunAndLeavesAFailedRunOut(t *testing.T) {
	t.Parallel()

	_, engine, other := failedOnOtherBuild(t)
	require.NoError(t, markCancel(engine.ctx, testRun, itemMark()))

	pending, err := engine.pendingCancels(dbos.WorkflowStatusCancelled)
	require.NoError(t, err)
	assert.Empty(t, pending, "a failed run with a cancel mark and no closed mark is not canceled")

	require.NoError(t, other.Cancel(testItem))

	pending, err = engine.pendingCancels(dbos.WorkflowStatusCancelled)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Contains(t, pending, testRun)
	assert.Equal(t, ItemInput{Item: testItem, Project: testProject}, pending[testRun].ItemInput)
}

// setRunStatus sets the status column of the run of testItem through the handle of the place store, on SQLite and on Postgres.
func setRunStatus(t *testing.T, engine *Engine, status dbos.WorkflowStatusType) {
	t.Helper()

	db, err := engine.places.handle(t.Context())
	require.NoError(t, err)

	_, err = db.ExecContext(t.Context(), fmt.Sprintf("UPDATE %s SET status = '%s' WHERE workflow_uuid = '%s'", workflowTable(engine.database), status, testRun))
	require.NoError(t, err)
}

// addClosedRuns adds count failed runs that hold a closed mark of their own id, as copies of the closed run of testRun, and returns their ids. It writes the rows through the handle of the place store.
func addClosedRuns(t *testing.T, engine *Engine, count int) []string {
	t.Helper()

	ctx := t.Context()
	table := workflowTable(engine.database)

	db, err := engine.places.handle(ctx)
	require.NoError(t, err)

	marker := func(n int) string {
		if engine.database.Postgres() {
			return fmt.Sprintf("$%d", n)
		}

		return "?"
	}

	columns := "SELECT name FROM pragma_table_info('workflow_status')"
	if engine.database.Postgres() {
		columns = "SELECT column_name FROM information_schema.columns WHERE table_schema = '" + dbosSchema + "' AND table_name = 'workflow_status'"
	}

	rows, err := db.QueryContext(ctx, columns)
	require.NoError(t, err)

	names, err := scanIDs(rows)
	require.NoError(t, err)
	require.Contains(t, names, "attributes")

	var attributes string

	require.NoError(t, db.QueryRowContext(ctx, fmt.Sprintf("SELECT CAST(attributes AS TEXT) FROM %s WHERE workflow_uuid = %s", table, marker(1)), testRun).Scan(&attributes))

	// The copy takes every column of the closed run, the id from the first argument, and no deduplication id, which a queue keeps unique.
	copied := slices.Clone(names)
	for i, name := range copied {
		switch name {
		case "workflow_uuid":
			copied[i] = marker(1)
		case "deduplication_id":
			copied[i] = "NULL"
		}
	}

	ids := make([]string, 0, count)

	for i := range count {
		id := fmt.Sprintf("closed-%05d", i)
		ids = append(ids, id)

		_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s WHERE workflow_uuid = %s", table, strings.Join(names, ", "), strings.Join(copied, ", "), table, marker(2)), id, testRun)
		require.NoError(t, err)

		_, err = db.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET attributes = %s WHERE workflow_uuid = %s", table, marker(1), marker(2)), strings.ReplaceAll(attributes, testRun, id), id)
		require.NoError(t, err)
	}

	return ids
}

// closedReaders returns a counting context of the engine, the engine, and the count of closed runs of a store that holds more closed runs than one batch reads:
// the closed run of testRun and closedBatch+1 copies of it. The context counts the reads of the store that a reader sends.
func closedReaders(t *testing.T, database config.Database) (*failingRead, *Engine, int) {
	t.Helper()

	_, engine, other := failedOnOtherBuildIn(t, database)
	require.NoError(t, other.Cancel(testItem))

	copies := addClosedRuns(t, engine, closedBatch+1)

	return &failingRead{Context: engine.ctx}, engine, len(copies) + 1
}

func TestClosedRuns_ThePendingReadListsEveryClosedRunOfManyBatchesInOneReadForEachBatchOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		counted, engine, total := closedReaders(t, database)
		reader := &Engine{ctx: counted, dir: engine.dir, places: engine.places}

		closed, err := reader.closedRuns()
		require.NoError(t, err)
		assert.Len(t, closed, total, "every closed run is listed, from every batch")
		assert.Equal(t, 2, counted.seen, "501 closed runs and one more are two batches of the store, one read each")
	})
}

func TestCanceledFor_TheOpenReadListsEveryClosedRunOfManyBatchesInOneReadForEachBatchOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		counted, engine, total := closedReaders(t, database)
		view := viewOf(counted, engine.dir).withPlaces(engine.places)

		closed, err := view.canceledFor(t.Context(), nil)
		require.NoError(t, err)
		assert.Len(t, closed, total, "every closed run is listed, from every batch")
		assert.Equal(t, 3, counted.seen, "one read of the canceled runs, and the two batches of the closed runs")
	})
}

func TestCanceledFor_TheOptionsOfTheCallerNarrowTheClosedRunsOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		_, engine, other := failedOnOtherBuildIn(t, database)
		require.NoError(t, other.Cancel(testItem))

		view := engine.store()

		rows, err := view.canceledFor(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, rows, 1, "with no option the closed run is listed")

		rows, err = view.canceledFor(t.Context(), []dbos.ListWorkflowsOption{dbos.WithFilterQueueName("no-such-queue")})
		require.NoError(t, err)
		assert.Empty(t, rows, "the closed run is not on that queue, so the open read does not list it")
	})
}

func TestListByIDs_JoinsTheRowsOfEveryBatchInOrder(t *testing.T) {
	t.Parallel()

	reads := 0
	list := func(...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
		reads++

		return []dbos.WorkflowStatus{{ID: fmt.Sprintf("read-%d", reads)}}, nil
	}

	rows, err := listByIDs(list, []string{"a", "b", "c", "d", "e"}, 2)
	require.NoError(t, err)

	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}

	assert.Equal(t, []string{"read-1", "read-2", "read-3"}, ids, "five ids in batches of two are three reads, and the rows of each read are kept")
}

func TestClosedRunIDs_ListsOnlyTheFailedRunsThatHoldAClosedMarkOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		_, engine, other := failedOnOtherBuildIn(t, database)

		ids, err := engine.places.closedIDs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, ids, "a failed run with no closed mark is not listed")

		require.NoError(t, other.Cancel(testItem))

		ids, err = engine.places.closedIDs(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []string{testRun}, ids)

		setRunStatus(t, engine, dbos.WorkflowStatusSuccess)

		ids, err = engine.places.closedIDs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, ids, "a run of another status that carries the closed attribute is not listed")

		setRunStatus(t, engine, dbos.WorkflowStatusError)

		ids, err = engine.places.closedIDs(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []string{testRun}, ids, "the same run is listed again when it is failed")
	})
}

func TestListByIDs_AListLongerThanTheStoreBindsReadsTheClosedRunOfALaterBatchOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		_, engine, other := failedOnOtherBuildIn(t, database)
		require.NoError(t, other.Cancel(testItem))

		// 40000 ids are above the 32766 variables that SQLite binds in one statement, and the closed run is the last id: it sits in the last batch.
		ids := make([]string, 0, 40001)
		for i := range 40000 {
			ids = append(ids, fmt.Sprintf("absent-%d", i))
		}

		ids = append(ids, testRun)

		rows, err := listByIDs(engine.store().Exact, ids, closedBatch)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, testRun, rows[0].ID)

		if !database.Postgres() {
			_, err = engine.store().Exact(dbos.WithFilterStatus(dbos.WorkflowStatusError), dbos.WithFilterWorkflowIDs(ids...))
			require.ErrorContains(t, err, "variable number must be between", "control: one read of all the ids is refused, so the batches decide the result")
		}

		closed, err := engine.closedRuns()
		require.NoError(t, err)
		require.Len(t, closed, 1, "the read of the engine finds the run on the same store")
	})
}

func TestListByIDs_AReadThatFailsFailsTheListAndNoIDReadsNothing(t *testing.T) {
	t.Parallel()

	_, engine, _ := failedOnOtherBuild(t)

	rows, err := listByIDs(engine.store().Exact, nil, closedBatch)
	require.NoError(t, err)
	assert.Empty(t, rows, "no id makes no read")

	refuse := func(...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) { return nil, errFake }

	rows, err = listByIDs(refuse, []string{"a", "b", "c"}, 2)
	require.ErrorIs(t, err, errFake)
	assert.Empty(t, rows)
}

func TestCancel_AClosedRunReadsCancelledOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		_, engine, other := failedOnOtherBuildIn(t, database)
		require.NoError(t, other.Cancel(testItem))

		pending, err := engine.pendingCancels(dbos.WorkflowStatusCancelled)
		require.NoError(t, err)
		require.Contains(t, pending, testRun, "the read of the cancel marks lists the closed run")

		open, err := engine.store().Open(t.Context(), "")
		require.NoError(t, err)
		assert.Empty(t, open, "a closed run is not open")

		rows, err := engine.store().List(dbos.WithFilterWorkflowIDs(testRun))
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status)
	})
}

func TestPlaceStore_ReadsAgainAfterItIsClosedAndReadsNothingWhenNil(t *testing.T) {
	t.Parallel()

	_, engine, other := failedOnOtherBuild(t)
	require.NoError(t, other.Cancel(testItem))

	require.NoError(t, engine.places.Close())
	require.NoError(t, engine.places.Close(), "a second close has nothing to close")

	ids, err := engine.places.closedIDs(t.Context())
	require.NoError(t, err, "a read after the close opens the handle again")
	assert.Equal(t, []string{testRun}, ids)

	var none *placeStore

	ids, err = none.closedIDs(t.Context())
	require.NoError(t, err)
	assert.Empty(t, ids, "a view with no handle reads no closed run")
	require.NoError(t, none.Close())
}

func TestCancel_TheEngineReleasesWhatAClosedFailedRunHeld(t *testing.T) {
	t.Parallel()

	harness, _, other := failedOnOtherBuild(t)
	released := countOf(harness.life.seen(), "release")

	require.NoError(t, other.Cancel(testItem))
	require.True(t, markedOn(t, other.flow, testRun), "the engine of the run's build is live, so the cancel leaves the release to its tick")

	waitOn(t, condition(func() bool {
		harness.tick(t)

		return countOf(harness.life.seen(), "release") == released+1
	}))

	waitOn(t, condition(func() bool {
		harness.tick(t)

		return !markedOn(t, other.flow, testRun)
	}))

	assert.Equal(t, released+1, countOf(harness.life.seen(), "release"), "the claim of the closed run is released once")
}

// staleGiveBack runs the parts of a tick in the order that gives a run back twice: the tick cuts the closed run and lists the cancel marks, the give-back of the cut run ends,
// between runs, and only then the give-back that the list asks for starts.
func staleGiveBack(t *testing.T, engine *Engine, between func()) {
	t.Helper()

	cut := engine.cancels.cancel(engine.cancels.attempts())
	require.Len(t, cut, 1)

	listed, err := engine.pendingCancels(dbos.WorkflowStatusCancelled)
	require.NoError(t, err)
	require.Contains(t, listed, testRun, "the list holds the run while its first give-back is under way")

	engine.giveBackWhenEnded(cut[0], nil)
	between()

	stale := listed[testRun].attempt(testRun)
	require.True(t, engine.cancels.begin(stale), "the first give-back ended, so nothing holds the run")
	engine.giveBackStray(stale)
}

func TestCancel_AGiveBackFromAnOldListDoesNotReleaseTheRunAgain(t *testing.T) {
	t.Parallel()

	harness, engine, other := failedOnOtherBuild(t)
	released := countOf(harness.life.seen(), "release")

	require.NoError(t, other.Cancel(testItem))
	staleGiveBack(t, engine, func() {
		require.Equal(t, released+1, countOf(harness.life.seen(), "release"), "the first give-back releases the claim")
		require.False(t, markedOn(t, engine.ctx, testRun), "the first give-back clears the mark")
	})

	assert.Equal(t, released+1, countOf(harness.life.seen(), "release"), "the claim of the closed run is released once")
}

func TestCancel_AGiveBackFromAnOldListLeavesTheMarkOfALaterCancel(t *testing.T) {
	t.Parallel()

	harness, engine, other := failedOnOtherBuild(t)
	released := countOf(harness.life.seen(), "release")
	later := cancelMark{ItemInput: ItemInput{Item: testItem, Project: testProject}, Owner: "later"}

	require.NoError(t, other.Cancel(testItem))
	staleGiveBack(t, engine, func() { require.NoError(t, markCancel(engine.ctx, testRun, later)) })

	assert.Equal(t, released+1, countOf(harness.life.seen(), "release"), "the old list releases nothing for the later cancel")
	assert.True(t, markedOn(t, engine.ctx, testRun), "the mark of the later cancel stays for the next tick")

	harness.tick(t)
	waitOn(t, condition(func() bool { return !markedOn(t, engine.ctx, testRun) }))

	assert.Equal(t, released+2, countOf(harness.life.seen(), "release"), "the next tick gives back the later cancel once")
	assert.Contains(t, harness.life.releasedBy(), "later", "the next tick releases the claim of the later cancel")
}

func TestFailedRuns_LeavesOutAFailedRunThatACancelEnded(t *testing.T) {
	t.Parallel()

	_, _, other := failedOnOtherBuild(t)

	listed, unreadable, err := other.FailedRuns(FailedFilter{})
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Len(t, listed, 1, "the failed run is listed before the cancel")

	require.NoError(t, other.Cancel(testItem))

	listed, unreadable, err = other.FailedRuns(FailedFilter{})
	require.NoError(t, err)
	require.Empty(t, unreadable)
	assert.Empty(t, listed, "a run that a cancel ended is not failed")
}

func TestResume_ACancelOfAFailedRunKeepsTheFailedStepForTheResume(t *testing.T) {
	t.Parallel()

	for name, cancel := range map[string]func(t *testing.T, client *Client){
		"with no cancel": func(*testing.T, *Client) {},
		"after a cancel": func(t *testing.T, client *Client) {
			t.Helper()
			require.NoError(t, client.Cancel(testItem))
			require.Equal(t, runCancelled, stateOfRun(t, client, testRun))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onStoreCases(t, newHarness, func(t *testing.T, c *storeCase) {
				t.Helper()

				var broken atomic.Bool

				broken.Store(true)

				c.commands.before = func(_ context.Context, request CommandRequest) error {
					if broken.Load() && slices.Contains(request.Run, "two") {
						return errFake
					}

					return nil
				}

				engine := c.start(t)
				_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(`command(run = ["one"])
command(run = ["two"])`)), modeOff())
				require.ErrorContains(t, err, "fake failure")

				c.beside(t)
				client := c.client(t, testVersion)
				cancel(t, client)
				broken.Store(false)

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err, "the failed step runs again and the run goes on")
				assert.Equal(t, []string{"one", "two"}, c.commands.ran(), "the finished step does not run again")
			})
		})
	}
}

func TestResume_AClosedRunKeepsItsFinishedStepsAndRunsItsFailedAgentAgain(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")
	require.NoError(t, client.Cancel(testItem))

	calls := agentCalls(harness)
	require.Positive(t, calls, "control: the run failed in an agent")

	before, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	require.NoError(t, client.Resume(testItem))
	waitForFailed(t, client, testRun)

	assert.Equal(t, 2*calls, agentCalls(harness), "the resume runs the failed agent again")
	require.ErrorContains(t, storedRun(t, client, testRun).Error, "fake failure")
	assert.Equal(t, itemsQueueOf(0), storedRun(t, client, testRun).QueueName, "the run goes to the queue of its depth")

	after, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)
	requireRanAgainFromTheFailure(t, before, after)
}

// requireRanAgainFromTheFailure asserts that the steps before the failed one kept their records, and that the failed step and each step after it ran again.
// A step that ran again has a new time.
func requireRanAgainFromTheFailure(t *testing.T, before, after []dbos.StepInfo) {
	t.Helper()

	require.Len(t, after, len(before), "the second try records the same steps")

	failed := slices.IndexFunc(before, func(step dbos.StepInfo) bool { return step.Error != nil })
	require.Positive(t, failed, "control: a step failed after a finished one")

	again := 0
	for again < len(before) && before[again].StartedAt.Equal(after[again].StartedAt) {
		again++
	}

	require.Positive(t, again, "the finished steps keep their records")
	assert.LessOrEqual(t, again, failed, "the failed step runs again")

	for i, step := range before {
		assert.Equal(t, step.StepName, after[i].StepName)
		assert.Equal(t, i >= again, !step.StartedAt.Equal(after[i].StartedAt), "step %d (%s)", step.StepID, step.StepName)
	}
}

func TestReopenAgain_AClosedRunGoesToTheQueueOfItsDepth(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")
	require.NoError(t, client.Cancel(testItem))

	before, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	row, err := client.row(testRun)
	require.NoError(t, err)
	require.NoError(t, client.reopenAgain(row, itemsQueueOf(0)))
	waitForFailed(t, client, testRun)

	assert.Equal(t, itemsQueueOf(0), storedRun(t, client, testRun).QueueName)

	after, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)
	requireRanAgainFromTheFailure(t, before, after)
}

func TestResumeOnThisBuild_AClosedRunMovesLikeTheCanceledRunOfTheBase(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")

	other := harness.client(t, otherBuild)
	require.NoError(t, other.Cancel(testItem))

	require.NoError(t, other.ResumeOnThisBuild(testItem))
	assert.Equal(t, runQueued, stateOfRun(t, other, testRun), "the run waits in the queue of this build")
}

func TestResume_AClosedRunThatFailsAgainReadsFailed(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")
	require.NoError(t, client.Cancel(testItem))
	require.Equal(t, runCancelled, stateOfRun(t, client, testRun))

	require.NoError(t, client.Resume(testItem))
	waitForFailed(t, client, testRun)

	row := storedRun(t, client, testRun)
	_, kept := closedMarkOf(row)
	require.True(t, kept, "the resume leaves the old mark on the run")
	assert.False(t, hasClosedMark(row), "the old mark names a failure that is over")

	require.NoError(t, client.Cancel(testItem), "the new failure can be canceled again")
	requireClosedWithItsError(t, client, testRun)
}

func TestResume_AClosedRunStaysCanceledWhenAnyReadOfItsResumeFails(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")
	require.NoError(t, client.Cancel(testItem))

	last := mustNewest(t, client)
	broken := harness.client(t, testVersion)
	failures := 0

	// Each round fails one read later. The round whose resume ends before its failing read reopens the run.
	for {
		store := &failingRead{Context: engine.ctx, at: failures + 1}
		broken.flow = store

		err = broken.reopenRun(last)
		if store.seen < store.at {
			break
		}

		require.ErrorContains(t, err, "the store failed", "read %d", store.at)
		require.Equal(t, runCancelled, stateOfRun(t, client, testRun), "the run did not move after the failure of read %d", store.at)

		failures++
	}

	require.NoError(t, err, "control: the resume with no failed read reopens the run")
	require.Greater(t, failures, 1, "control: the resume reads the steps and the row")
	waitForFailed(t, client, testRun)
}

func TestReopen_ReportsTheStepsItCannotRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")

	err = (&Client{flow: &failingRead{Context: engine.ctx, at: 1}}).reopen(testRun)
	require.ErrorContains(t, err, "read the steps of "+testRun)
}

func TestReopenChild_APlainResumeLeavesAClosedItemRunCanceled(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run("23", testProject)
	require.ErrorContains(t, err, "fake failure")
	require.NoError(t, client.Cancel("23"))

	id := runID("23", 1)
	require.Equal(t, dbos.WorkflowStatusError, storedRun(t, client, id).Status, "the store holds the run as failed")

	reopened, err := client.reopenChild(id, nil, nil)
	require.NoError(t, err)
	assert.False(t, reopened, "a resume of the parent keeps a child that the user canceled after it failed")

	row, err := client.row(id)
	require.NoError(t, err)
	assert.Equal(t, dbos.WorkflowStatusCancelled, row.Status)
}

func TestFork_AForkOfAClosedRunReadsFailedWhenItFails(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"mode": "a", "keep": "k"}}
	}

	var failing atomic.Bool

	failing.Store(true)

	harness.commands.before = func(_ context.Context, request CommandRequest) error {
		if failing.Load() && slices.Contains(request.Run, "three") {
			return errFake
		}

		return nil
	}

	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, forkFlow), modeOff())
	require.ErrorContains(t, err, "fake failure")
	require.NoError(t, client.Cancel(testItem))

	id, err := client.Fork(ForkRequest{Run: testRun, Step: "command:two#2"})
	require.NoError(t, err)
	waitForFailed(t, client, id)

	row := storedRun(t, client, id)
	_, copied := closedMarkOf(row)
	require.True(t, copied, "the fork copies the attributes of the closed run")
	assert.False(t, hasClosedMark(row), "the copy names the source run, not the fork")
	assert.Equal(t, runCancelled, stateOfRun(t, client, testRun), "the source run stays closed")
}

func TestCancel_AFailedRunThatALiveMoverEndedReadsOpenOnTheVersionItMovesTo(t *testing.T) {
	t.Parallel()

	_, _, other := failedOnOtherBuild(t)
	last := mustNewest(t, other)

	span, err := other.beginMove(last)
	require.NoError(t, err)
	require.NoError(t, other.cancelHeld(t.Context(), testItem, last))

	open, err := other.store().Open(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, open, 1, "the store holds the run as failed, and the mover that lives makes it the run that its rewind makes")
	assert.Equal(t, testRun, open[0].ID)
	assert.Equal(t, dbos.WorkflowStatusPending, open[0].Status)

	require.NoError(t, span.end(true))

	open, err = other.store().Open(t.Context(), "")
	require.NoError(t, err)
	assert.Empty(t, open, "a mover that failed leaves the run closed, and a closed run is not open")
}

func TestCancel_TheEngineViewReadsAClosedRunThatALiveMoverHoldsAsOpen(t *testing.T) {
	t.Parallel()

	_, engine, other := failedOnOtherBuild(t)
	last := mustNewest(t, other)

	span, err := other.beginMove(last)
	require.NoError(t, err)
	require.NoError(t, other.cancelHeld(t.Context(), testItem, last))

	open, err := engine.store().Open(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, open, 1, "the view of the engine finds the closed run, so the cap counts the run that the mover rewinds")
	assert.Equal(t, testRun, open[0].ID)

	require.NoError(t, span.end(true))
}

func TestCancel_AFailedRunThatAMoverEndedAndDiedReadsCanceled(t *testing.T) {
	t.Parallel()

	_, _, other := failedOnOtherBuild(t)
	last := mustNewest(t, other)

	span, err := other.beginMove(last)
	require.NoError(t, err)
	require.NoError(t, other.cancelHeld(t.Context(), testItem, last))

	// A mover that dies frees its lock and leaves its move mark: the view reads the row again under the lock.
	require.NoError(t, span.end(false))

	rows, err := other.store().List(dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, dbos.WorkflowStatusError, storedRun(t, other, testRun).Status, "the store holds the run as failed")
	assert.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status, "the run that the dead mover ended reads canceled, not failed")
}

func TestCanceledAttempts_ListsALocalRunThatAClosedFailedRunEndedAndLeavesAFailedRunOut(t *testing.T) {
	t.Parallel()

	_, engine, other := failedOnOtherBuild(t)
	local := []*attempt{{id: testRun}}

	listed, err := engine.canceledAttempts(local)
	require.NoError(t, err)
	assert.Empty(t, listed, "a failed run with no closed mark is not canceled")

	require.NoError(t, other.Cancel(testItem))

	// cancelCancelled hands this list to cancels.cancel, which is how the tick gives back the claim and worktree of the closed run.
	listed, err = engine.canceledAttempts(local)
	require.NoError(t, err)
	assert.Equal(t, local, listed, "the run that a cancel ended after it failed reads as canceled")
}

// brokenPlaces returns a place store on a Postgres address whose pool is closed, so its first read cannot open the store.
func brokenPlaces(t *testing.T) *placeStore {
	t.Helper()

	database, err := config.ParseDatabase("postgres://beehest:secret@127.0.0.1:1/beehest")
	require.NoError(t, err)

	database.Close()

	return newPlaceStore(database, t.TempDir())
}

// closedStoreEngine returns the engine of a failed run whose place store holds an open handle that is closed, so each read of the closed runs fails.
func closedStoreEngine(t *testing.T) *Engine {
	t.Helper()

	_, engine, _ := failedOnOtherBuild(t)

	db, err := engine.places.handle(t.Context())
	require.NoError(t, err)
	require.NoError(t, db.Close())

	return engine
}

func TestPlaceStore_AReadThatCannotOpenTheStoreNamesTheOpenAndOpensNothing(t *testing.T) {
	t.Parallel()

	places := brokenPlaces(t)

	ids, err := places.closedIDs(t.Context())
	require.ErrorContains(t, err, "open the store to read the closed runs")
	require.ErrorContains(t, err, "cannot reach the database at 127.0.0.1")
	assert.NotContains(t, err.Error(), "secret", "the error never holds the password")
	assert.Empty(t, ids)
	assert.Nil(t, places.db, "a failed open leaves no handle, so the next read tries again")
}

func TestPlaceStore_AReadOfAStoreWithNoRunTableNamesTheRead(t *testing.T) {
	t.Parallel()

	places := newPlaceStore(config.Database{}, t.TempDir())
	t.Cleanup(func() { require.NoError(t, places.Close()) })

	ids, err := places.closedIDs(t.Context())
	require.ErrorContains(t, err, "read the closed runs")
	require.ErrorContains(t, err, "workflow_status")
	assert.Empty(t, ids)
}

func TestScanIDs_ARowThatHoldsNoIDFailsTheReadAndNamesTheClosedRun(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	rows, err := db.QueryContext(t.Context(), "SELECT 'item-1-r1' UNION ALL SELECT NULL")
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, rows.Close()) })

	ids, err := scanIDs(rows)
	require.ErrorContains(t, err, "read a closed run")
	assert.Empty(t, ids, "a read that fails returns no ids, not the ids before the failed row")
}

func TestPendingCancels_AReadOfTheClosedRunsThatFailsFailsTheReadOfTheCancelMarks(t *testing.T) {
	t.Parallel()

	engine := closedStoreEngine(t)

	pending, err := engine.pendingCancels(dbos.WorkflowStatusCancelled)
	require.ErrorContains(t, err, "read the cancel marks")
	require.ErrorContains(t, err, "read the closed runs")
	assert.Empty(t, pending)
}

func TestCanceledFor_AReadOfTheClosedRunIDsThatFailsFailsTheList(t *testing.T) {
	t.Parallel()

	_, engine, _ := failedOnOtherBuild(t)
	view := viewOf(engine.ctx, engine.dir).withPlaces(brokenPlaces(t))

	rows, err := view.canceledFor(t.Context(), nil)
	require.ErrorContains(t, err, "open the store to read the closed runs")
	assert.Empty(t, rows, "the canceled runs that the first read found are not returned when the closed runs cannot be read")
}

func TestCanceledFor_AReadOfTheClosedRunsThatFailsFailsTheList(t *testing.T) {
	t.Parallel()

	_, engine, other := failedOnOtherBuild(t)
	require.NoError(t, other.Cancel(testItem))

	// The first read is the list of canceled runs, the second the list of the closed runs by their ids.
	view := viewOf(&failingRead{Context: engine.ctx, at: 2}, engine.dir).withPlaces(engine.places)

	rows, err := view.canceledFor(t.Context(), nil)
	require.ErrorContains(t, err, "the store failed")
	assert.Empty(t, rows)

	rows, err = viewOf(&failingRead{Context: engine.ctx}, engine.dir).withPlaces(engine.places).canceledFor(t.Context(), nil)
	require.NoError(t, err, "the same view reads the closed run when no read fails")
	require.Len(t, rows, 1)
	assert.Equal(t, testRun, rows[0].ID)
}

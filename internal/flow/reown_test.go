package flow

import (
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	oldFinishedRun = "item-1-r1"
	oldOpenRun     = "item-2-r1"
)

func oldStoreURL(h *harness) string {
	return stateScheme + filepath.Join(h.opts.StateDir, databaseFile)
}

// oldInstall runs the old name beehave on a new state folder of h. It registers the agents queue and finishes one run, as a build before the rename did.
// The migrated database of the harness already holds the queue under the name beehest, so the old install starts from an empty folder.
func oldInstall(t *testing.T, h *harness) {
	t.Helper()

	h.fresh(t)
	require.NoError(t, config.EnsureStateDir(h.opts.StateDir))

	old, err := dbos.NewContext(t.Context(), dbos.Config{AppName: oldAppName, DatabaseURL: oldStoreURL(h), ApplicationVersion: "old", ExecutorID: executorName, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)

	finish := func(_ dbos.Context, in string) (string, error) { return in, nil }
	dbos.RegisterWorkflow(old, finish, dbos.WithWorkflowName(itemName))

	_, err = dbos.RegisterQueue(old, queueName)
	require.NoError(t, err)
	require.NoError(t, dbos.Launch(old))

	handle, err := dbos.RunWorkflow(old, finish, "done", dbos.WithWorkflowID(oldFinishedRun))
	require.NoError(t, err)

	_, err = handle.GetResult()
	require.NoError(t, err)
	require.NoError(t, dbos.Shutdown(old, shutdownTimeout))
}

// oldClient opens the store of h as the old name beehave. A client lists only the rows of its own application.
func oldClient(t *testing.T, h *harness) dbos.Client {
	t.Helper()

	client, err := dbos.NewClient(t.Context(), dbos.ClientConfig{DatabaseURL: oldStoreURL(h), AppName: oldAppName, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dbos.Shutdown(client, shutdownTimeout)) })

	return client
}

func TestNewEngine_MovesTheRowsOfTheOldNameToBeehestAndStartsAgainOnTheSameFolder(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	oldInstall(t, harness)

	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err, "the queue that the old name owns must not refuse the registration")

	moved, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterWorkflowIDs(oldFinishedRun))
	require.NoError(t, err)
	assert.Len(t, moved, 1, "the finished run of the old name is a run of beehest now")

	left, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterApplicationName(oldAppName), dbos.WithFilterWorkflowIDs(oldFinishedRun))
	require.NoError(t, err)
	assert.Empty(t, left, "no run is left under the old name")
	require.NoError(t, engine.Shutdown())

	again, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err, "a second start finds nothing to move")
	require.NoError(t, again.Shutdown())
}

func TestNewEngine_RefusesAStoreWithAnOpenRunOfTheOldNameAndMovesNothing(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	oldInstall(t, harness)

	old := oldClient(t, harness)
	_, err := dbos.Enqueue[string](old, queueName, itemName, "open", dbos.WithEnqueueWorkflowID(oldOpenRun))
	require.NoError(t, err)

	_, err = NewEngine(t.Context(), harness.opts, harness.deps())

	require.ErrorIs(t, err, errOldRuns)
	require.ErrorContains(t, err, "Finish or cancel them with the old build")

	kept, err := dbos.ListWorkflows(old, dbos.WithFilterWorkflowIDs(oldFinishedRun, oldOpenRun))
	require.NoError(t, err)
	assert.Len(t, kept, 2, "the refusal leaves every row with the old name")
}

func TestNewEngine_RefusesAStoreWhoseOpenRunOfTheOldNameIsInEachInFlightStatus(t *testing.T) {
	t.Parallel()

	for _, status := range []dbos.WorkflowStatusType{dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed, dbos.WorkflowStatusSuspended} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			oldInstall(t, harness)

			_, err := dbos.Enqueue[string](oldClient(t, harness), queueName, itemName, "open", dbos.WithEnqueueWorkflowID(oldOpenRun))
			require.NoError(t, err)
			storeExec(t, harness, `UPDATE workflow_status SET status = '`+string(status)+`' WHERE workflow_uuid = '`+oldOpenRun+`'`)

			_, err = NewEngine(t.Context(), harness.opts, harness.deps())

			require.ErrorIs(t, err, errOldRuns)
		})
	}
}

func TestNewEngine_RefusesAStoreWhoseOpenRunOfTheOldNameIsNoItemRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	oldInstall(t, harness)

	_, err := dbos.Enqueue[string](oldClient(t, harness), queueName, pollName, "poll", dbos.WithEnqueueWorkflowID("poll-1"))
	require.NoError(t, err)

	_, err = NewEngine(t.Context(), harness.opts, harness.deps())

	require.ErrorIs(t, err, errOldRuns, "any open run of the old name is refused, not only an item run")
}

func TestReownApplication_ReportsAStoreThatCannotBeRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, engine.Shutdown()) })

	err = reownApplication(&failingRead{Context: engine.ctx, at: 1}, engine.dir)

	require.ErrorContains(t, err, "list the open runs of the old name beehave: the store failed")
}

// refusesRename is a context whose store refuses to re-own the rows of an application.
type refusesRename struct {
	dbos.Context
}

func (refusesRename) RenameApplication(dbos.Client, dbos.RenameApplicationInput) (dbos.ApplicationRowCounts, error) {
	return dbos.ApplicationRowCounts{}, errors.New("the store refused")
}

func TestReownApplication_ReportsARenameThatTheStoreRefuses(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, engine.Shutdown()) })

	err = reownApplication(refusesRename{Context: engine.ctx}, engine.dir)

	require.ErrorContains(t, err, "move the rows of the old name beehave to beehest: the store refused")
}

package flow

import (
	"context"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeKept answers each list of the kept folders with the next of lists, and the last one after that. The call numbered failAt, from 1, fails.
type fakeKept struct {
	mu     sync.Mutex
	lists  [][]string
	failAt int
	calls  int
}

func (f *fakeKept) Kept(context.Context, string, string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls++
	if f.calls == f.failAt {
		return nil, errFake
	}

	return f.lists[min(f.calls, len(f.lists))-1], nil
}

// keptOfRound returns the kept folder that status shows for the run of the round item.
func keptOfRound(t *testing.T, client *Client) string {
	t.Helper()

	infos, err := client.Status()
	require.NoError(t, err)

	for _, info := range infos {
		if info.Item == testRound {
			return info.Kept
		}
	}

	t.Fatalf("status shows no run of %s", testRound)

	return ""
}

func TestKept_StatusNamesTheFolderThatTheAttemptMovedTheWorktreeTo(t *testing.T) {
	t.Parallel()

	for _, failed := range []bool{false, true} {
		harness := newHarness(t)
		harness.flowIs(t, noWorkFlow)
		harness.life.failing["release"] = failed
		harness.kept = &fakeKept{lists: [][]string{{"/kept/1"}, {"/kept/1", "/kept/2"}}}

		_, err := harness.engine(t).Run(testRound, testProject)

		if failed {
			require.ErrorContains(t, err, "release")
		} else {
			require.NoError(t, err)
		}

		assert.Equal(t, "/kept/2", keptOfRound(t, harness.client(t, testVersion)), "failed=%v: the folder that this attempt added, not the older one", failed)
	}
}

func TestKept_StatusNamesNoFolderWhenTheAttemptMovedNoWorktree(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, noWorkFlow)
	harness.kept = &fakeKept{lists: [][]string{{"/kept/1"}}}

	_, err := harness.engine(t).Run(testRound, testProject)

	require.NoError(t, err)
	assert.Empty(t, keptOfRound(t, harness.client(t, testVersion)), "the folder of an earlier attempt is not this attempt's")
}

func TestKept_AListOfTheKeptFoldersThatFailsEndsTheRunBeforeItsWorkflowFileRuns(t *testing.T) {
	t.Parallel()

	for name, failAt := range map[string]int{"before_the_worktree": 1, "after_the_worktree": 2} {
		harness := newHarness(t)
		harness.flowIs(t, "def main(item):\n    command(name = \"probe\", run = [\"true\"])\n")
		harness.kept = &fakeKept{lists: [][]string{nil}, failAt: failAt}

		_, err := harness.engine(t).Run(testRound, testProject)

		require.ErrorIs(t, err, errFake, name)
		require.ErrorContains(t, err, "make worktree of item "+testRound, name)
		assert.Empty(t, harness.commands.ran(), name)
	}
}

func TestKept_StatusNamesTheKeptFolderWhenTheWorktreeCannotBeMadeAfterTheMove(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, "def main(item):\n    command(name = \"probe\", run = [\"true\"])\n")
	harness.trees = &fakeTrees{ensureErr: errFake}
	harness.kept = &fakeKept{lists: [][]string{nil, {"/kept/1"}}}

	_, err := harness.engine(t).Run(testRound, testProject)

	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "make worktree of item "+testRound)
	assert.Empty(t, harness.commands.ran(), "no command ran")
	assert.Equal(t, "/kept/1", keptOfRound(t, harness.client(t, testVersion)), "the move took place, so status names its folder")
}

func TestKept_TheFolderIsShownOnlyFromTheBodyOfAStep(t *testing.T) {
	t.Parallel()

	engine := &Engine{deps: Deps{KeptTrees: &fakeKept{lists: [][]string{{"/kept/1"}}}}}

	err := engine.showKept(context.Background(), ItemInput{Item: testRound}, nil)

	require.ErrorContains(t, err, "item "+testRound+" cannot show the folder of its kept worktree /kept/1")
}

// stuckKept sets a kept folder that is not text, then waits for the owner.
func stuckKept(ctx dbos.Context, _ string) (string, error) {
	if err := dbos.SetEvent(ctx, keptKey, 42); err != nil {
		return "", err
	}

	return awaitInbox(ctx)
}

func TestClient_StatusReportsAKeptFolderThatIsNotText(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	state, err := openStore(harness.opts)
	require.NoError(t, err)

	t.Cleanup(func() { _ = state.log.Close() })

	flowCtx, err := dbos.NewContext(t.Context(), dbos.Config{
		AppName: appName, DatabaseURL: state.url, ApplicationVersion: applicationVersion(testVersion), ExecutorID: executorName,
	})
	require.NoError(t, err)

	dbos.RegisterWorkflow(flowCtx, stuckKept, dbos.WithWorkflowName(itemName))
	require.NoError(t, dbos.Launch(flowCtx))

	_, err = dbos.RunWorkflow(flowCtx, stuckKept, stuckItemName, dbos.WithWorkflowID(stuckItemID))
	require.NoError(t, err)

	client := harness.client(t, testVersion)

	waitOn(t, condition(func() bool {
		_, err := client.Status()

		return err != nil
	}))

	_, err = client.Status()
	require.ErrorContains(t, err, "read the kept worktree of "+stuckItemID)
	require.NoError(t, dbos.CancelWorkflow(flowCtx, stuckItemID))
	require.NoError(t, dbos.Shutdown(flowCtx, shutdownTimeout))
}

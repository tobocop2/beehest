package flow

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spendAskFlow is an agent call, a question for the owner, then a command.
var spendAskFlow = bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")
ask = wait("go?", name = "ask")
command(run = ["done"])
`)

// distinctCalls asserts that every row has its own execution id, so a second row is never a rewrite of the first.
func distinctCalls(t *testing.T, rows []spendRow) {
	t.Helper()

	seen := map[string]bool{}
	for _, row := range rows {
		assert.False(t, seen[row.Call], "two rows share the execution id %s", row.Call)

		seen[row.Call] = true
	}
}

// resumeWith resumes the latest run of the test item through resume, and waits for the end of that run.
func resumeWith(t *testing.T, engine *Engine, resume func(item string) error) {
	t.Helper()

	last, found, err := latestRun(viewOf(engine.ctx, engine.dir), testItem)
	require.NoError(t, err)
	require.True(t, found, "no run to resume")
	require.NoError(t, resume(testItem))

	handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, last.Status.ID)
	require.NoError(t, err)

	_, err = resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)
}

// failedAgentRun runs the item to a failure at its agent step, then lets the agent exit with a cost of 1. It returns the engine and a client of the same build.
func failedAgentRun(t *testing.T) (*Engine, *Client) {
	t.Helper()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	rig.h.agents.err = errFake
	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)

	_, err := engine.RunFile(testItem, testProject, flowFile(t, costFlow, "x\n"), RunSandbox(rig.sandbox))
	require.ErrorContains(t, err, "fake failure")

	rig.h.agents.mu.Lock()
	rig.h.agents.err = nil
	rig.h.agents.mu.Unlock()

	return engine, client
}

func TestSpend_AWipeOfDbosDbThenTheSameRunIdWritesTheRowOfTheNewRun(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	file := flowFile(t, costFlow, "x\n")

	first, err := NewEngine(t.Context(), rig.h.opts, rig.h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	_, err = first.RunFile(testItem, testProject, file, RunSandbox(rig.sandbox))
	require.NoError(t, err)
	require.NoError(t, first.Shutdown(t.Context()))

	for _, name := range []string{databaseFile, databaseFile + "-wal", databaseFile + "-shm"} {
		if err = os.Remove(filepath.Join(rig.h.opts.StateDir, name)); err != nil {
			require.ErrorIs(t, err, fs.ErrNotExist)
		}
	}

	rig.h.migrate(t)

	engine := rig.h.engine(t)

	runs, err := rig.h.client(t, testVersion).Status()
	require.NoError(t, err)
	require.Empty(t, runs, "the wipe left no run of the item in the workflow store, so the next run takes the id of the first")

	_, err = engine.RunFile(testItem, testProject, file, RunSandbox(rig.sandbox))
	require.NoError(t, err)

	rows := spendRows(t, engine)
	require.Len(t, rows, 2, "the run before the wipe and the run after it each wrote a row")
	assert.Equal(t, rows[0].Run, rows[1].Run, "the wiped store made the next run take the id of the first run")
	distinctCalls(t, rows)
}

func TestSpend_BeehaveResumeOfAnAgentStepWritesASecondRow(t *testing.T) {
	t.Parallel()

	engine, client := failedAgentRun(t)

	resumeWith(t, engine, client.Resume)

	rows := spendRows(t, engine)
	require.Len(t, rows, 2, "the failed execution and the rerun each spent money")
	assert.Equal(t, rows[0].Run, rows[1].Run, "a resume keeps the id of the run")
	distinctCalls(t, rows)
}

func TestSpend_ARewindThroughTheEngineWritesASecondRowAndNoKeyRefusesIt(t *testing.T) {
	t.Parallel()

	engine, _ := failedAgentRun(t)

	resumeWith(t, engine, engine.asClient().Resume)

	rows := spendRows(t, engine)
	require.Len(t, rows, 2, "the rewind of the engine runs the agent step again, and the ledger takes its row")
	distinctCalls(t, rows)
}

func TestSpend_AReplayOfARecordedAgentStepWritesNoRow(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(3))
	file := flowFile(t, spendAskFlow, "x\n")

	interrupted(t, rig.h, file)
	require.Len(t, rig.h.agents.seen(), 1)

	next := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	before := spendRows(t, next)
	require.Len(t, before, 1, "the first run wrote the row of its agent")

	done := runInBackground2(next, file)

	waitOn(t, waiting[struct{}]{what: "the open run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "yes"}) == nil, nil
	}})

	require.NoError(t, receive(t, done).err)
	assert.Len(t, rig.h.agents.seen(), 1, "the replay ran no agent")
	assert.Equal(t, before, spendRows(t, next), "the replay wrote no row and changed none")
}

func TestSpend_AForkFromBeforeTheAgentStepWritesARowAndAForkFromAfterWritesNone(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)

	_, err := engine.RunFile(testItem, testProject, flowFile(t, costFlow, "x\n"), RunSandbox(rig.sandbox))
	require.NoError(t, err)
	require.Len(t, spendRows(t, engine), 1)

	settle := func(step string) {
		id, forkErr := client.Fork(ForkRequest{Run: testRun, Step: step})
		require.NoError(t, forkErr)
		require.Eventually(t, func() bool {
			rows, listErr := dbos.ListWorkflows(client.flow, dbos.WithFilterWorkflowIDs(id))

			return listErr == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusSuccess
		}, forkSettle, 25*time.Millisecond)
	}

	settle("command#1")
	assert.Len(t, spendRows(t, engine), 1, "a fork from after the agent step replays the recorded step and writes no row")

	settle("agent:a#1")

	rows := spendRows(t, engine)
	require.Len(t, rows, 2, "a fork from the agent step runs the agent again, and the run is a new run")
	assert.NotEqual(t, rows[0].Run, rows[1].Run)
	distinctCalls(t, rows)
}

func TestDryRun_LeavesNoLedgerFileBehindWithOrWithoutAFixture(t *testing.T) {
	flow := dryFileWithPrompt(t, reviewLoop)
	fixture := fixtureOf(t, rejectTwice)

	for name, options := range map[string][]DryOption{
		"a_dry_run":              nil,
		"a_dry_run_with_fixture": {WithFixture(fixture)},
	} {
		t.Run(name, func(t *testing.T) {
			scratch := t.TempDir()
			t.Setenv("TMPDIR", scratch)

			var out safeBuffer

			require.NoError(t, DryRun(t.Context(), flowModules(), flow, "12", nil, &out, options...), out.String())
			assert.Contains(t, out.String(), "agent:review#1", "the dry run walked an agent step, which writes a spend row in the state folder of the run")

			left, err := os.ReadDir(scratch)
			require.NoError(t, err)
			assert.Empty(t, left, "the state folder of the dry run, with its ledger, is deleted at the end")
		})
	}
}

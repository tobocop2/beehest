package flow

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// leftWork is an engine with one piece of work that goes on after the end of its workflow, until free.
type leftWork struct {
	h      *harness
	engine *Engine
	free   func()
}

// leftAgent leaves an agent step that did not stop after its cancel.
func leftAgent(t *testing.T, newOn func(*testing.T) *harness) leftWork {
	t.Helper()

	pid := startSleeper(t)
	rig := newStuckRig(t, newOn, func(h *harness) {
		h.agents.pid = pid
		h.jobStop = 100 * time.Millisecond
	}, "21")
	first := rig.start("21")
	rig.agents(t, 1)
	rig.cancelAndName(t, "21", first)
	rig.markedStuck(t)

	return leftWork{h: rig.h, engine: rig.engine, free: rig.free["21"]}
}

// leftCommand leaves a command that did not stop after its cut.
func leftCommand(t *testing.T, newOn func(*testing.T) *harness) leftWork {
	t.Helper()

	h := newOn(t)
	h.jobStop = 100 * time.Millisecond

	started, stops := make(chan string, 1), make(chan struct{})
	free := sync.OnceFunc(func() { close(stops) })
	t.Cleanup(free)

	engine := h.engine(t)
	// The job of a run that no engine holds does not start its program.
	holdRun(t, h, engine, func(context.Context, CommandRequest) error {
		started <- "stuck"
		<-stops

		return nil
	})

	in := ExclusiveInput{Kind: kindCommand, Run: runID(testItem, 1), RunItem: testItem, Project: testProject, Item: testItem, Request: CommandRequest{Project: testProject, Item: testItem, Run: []string{"stuck"}}}
	stuck, err := dbos.RunWorkflow(engine.ctx, engine.exclusive, in)
	require.NoError(t, err)
	receive(t, started)
	require.Len(t, engine.cancels.stop(stuck.GetWorkflowID()), 1)

	_, err = stuck.GetResult()
	require.ErrorContains(t, err, errStillStops.Error())

	return leftWork{h: h, engine: engine, free: free}
}

// The state folder has one writer: a second engine starts only when the last work of the first one has returned, also when that is after the stop.
func TestShutdown_TheStateFolderStaysLockedUntilTheWorkThatTheStopLeftHasEnded(t *testing.T) {
	t.Parallel()

	for backend, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		for name, c := range map[string]struct {
			leave func(*testing.T, func(*testing.T) *harness) leftWork
			named string
		}{
			"an agent":                    {leftAgent, "the agent of item 21 in run item-21-r1"},
			"an agent its runner stopped": {leftByRunner, "the agent of item 21 in run item-21-r1"},
			"a command":                   {leftCommand, "the command of item 12 in run item-12-r1"},
		} {
			t.Run(name+" on "+backend, func(t *testing.T) {
				t.Parallel()

				left := c.leave(t, newOn)
				err := left.engine.Shutdown(t.Context())
				// The cleanup of the harness stops the engine again, and gets the result of the first stop.
				left.engine.downErr = nil

				require.ErrorContains(t, err, c.named, "the stop says what it left")

				_, err = NewEngine(t.Context(), left.h.opts, left.h.deps())
				require.ErrorIs(t, err, ErrStateBusy, "the work can still write into the state folder")

				left.free()

				var next *Engine

				soon(t, func() bool {
					next, err = NewEngine(t.Context(), left.h.opts, left.h.deps())

					return err == nil
				}, "the next engine starts when the work has ended")
				require.NoError(t, next.Launch())
				require.NoError(t, next.Shutdown(t.Context()))
			})
		}
	}
}

// endlessRun is an engine whose run waits in a comment step that no cancel ends, until free.
type endlessRun struct {
	h       *harness
	engine  *Engine
	file    string
	entered <-chan struct{}
	free    func()
}

func newEndlessRun(t *testing.T) endlessRun {
	t.Helper()

	h, f := prHarness(t)
	held := &heldComment{forge: f, entered: make(chan struct{}, 1), hold: make(chan struct{})}
	free := sync.OnceFunc(func() { close(held.hold) })
	t.Cleanup(free)

	engine := launchedWith(t, h, func(deps *Deps) { deps.Forge = held })
	file := writeFlow(t, bodyFlow(`pr_comment(text = "x", key = "k", name = "c")`))

	return endlessRun{h: h, engine: engine, file: file, entered: held.entered, free: free}
}

// requireStopLeavesTheRun stops the engine and fails unless the stop returns at its limit, says that work is left and keeps the folder locked.
func (r endlessRun) requireStopLeavesTheRun(t *testing.T) {
	t.Helper()

	stopped := make(chan error, 1)

	go func() { stopped <- r.engine.Shutdown(context.Background()) }()

	select {
	case err := <-stopped:
		require.ErrorIs(t, err, errLeft)
	case <-time.After(3 * shutdownTimeout):
		require.Fail(t, "the stop waits without a limit")
	}

	// The cleanup of the harness stops the engine again, and gets the result of the first stop.
	r.engine.downErr = nil

	require.EqualError(t, r.engine.outliving.left(), errLeft.Error(), "only the run goes on")

	_, err := NewEngine(t.Context(), r.h.opts, r.h.deps())
	require.ErrorIs(t, err, ErrStateBusy, "the run can still write into the state folder")
}

// locked reports whether an engine still holds the state folder.
func (r endlessRun) locked() bool {
	running, err := engineRuns(r.engine.dir, nil)

	return err != nil || running
}

// A step that is no agent, command, gate or merge keeps its run open, and no list of left calls names it.
func TestShutdown_TheStateFolderStaysLockedUntilARunThatOutlivedTheStopHasEnded(t *testing.T) {
	t.Parallel()

	run := newEndlessRun(t)

	// No call waits for this run, as for a run that the launch resumed.
	in, err := pinnedInput(run.engine.checker, testItem, testProject, run.file, modeOff())
	require.NoError(t, err)
	_, err = run.engine.joinOrStart(in)
	require.NoError(t, err)
	receive(t, run.entered)

	run.requireStopLeavesTheRun(t)
	run.free()
	soon(t, func() bool { return !run.locked() }, "the folder is free when the run has ended")
}

// A call of run waits as long as its run, so the stop of beehest run must not wait for the call when the run goes on.
func TestShutdown_TheCallOfARunThatGoesOnHoldsTheStateFolderAndNotTheStop(t *testing.T) {
	t.Parallel()

	run := newEndlessRun(t)
	called := runInBackground2(run.engine, run.file)
	receive(t, run.entered)

	// This call stands for one at its last read of the store.
	run.engine.callers.Add(1)

	lastReadEnds := sync.OnceFunc(run.engine.callers.Done)
	t.Cleanup(lastReadEnds)

	run.requireStopLeavesTheRun(t)
	assert.Empty(t, called, "the call waits for its run")

	run.free()
	receive(t, called)
	staysTrue(t, run.locked, "the folder is locked until the last call has returned")

	lastReadEnds()
	soon(t, func() bool { return !run.locked() }, "the folder is free when the last call has returned")
}

func TestOutliving_TheErrorNamesOnlyTheCallsThatGoOn(t *testing.T) {
	t.Parallel()

	var calls outliving

	endMerge := calls.begin("the merge of item 3")
	endGate := calls.begin("the gate of item 2")
	endCommand := calls.begin("the command of item 1")

	endMerge()
	require.EqualError(t, calls.left(), errLeft.Error()+": the command of item 1, the gate of item 2")

	endGate()
	endCommand()
	require.EqualError(t, calls.left(), errLeft.Error())
}

// leaveRunOpen leaves one open run in the stores of the harness, whose agent the stop of its engine ended.
func leaveRunOpen(t *testing.T, h *harness) {
	t.Helper()

	h.flowIs(t, waitFlow)
	h.agents.hangAt = 1

	first, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())
	runInBackground(first, testItem)
	soon(t, func() bool { return h.agents.running() == 1 }, "the agent of the run works")
	require.NoError(t, first.Shutdown(t.Context()))
	require.Len(t, h.agents.seen(), 1)
}

// requireNextStartResumes fails unless a new engine starts the agent of the open run again.
func requireNextStartResumes(t *testing.T, h *harness) {
	t.Helper()

	h.takeover = 0
	h.engine(t)
	soon(t, func() bool { return len(h.agents.seen()) == 2 }, "the next engine resumes the run")
}

func TestLaunch_AStopBeforeTheLaunchResumesNoRun(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		h := newHarness(t)
		h.opts.Database = database
		leaveRunOpen(t, h)

		ctx, stop := context.WithCancel(t.Context())
		defer stop()

		engine, err := NewEngine(ctx, h.opts, h.deps())
		require.NoError(t, err)
		stop()

		err = engine.Launch()
		require.NoError(t, engine.Shutdown(t.Context()))
		require.ErrorIs(t, err, ErrStartStopped)
		assert.True(t, OnlyStartStopped(err), "%v", err)
		assert.Len(t, h.agents.seen(), 1, "the stopped start resumed no run")

		requireNextStartResumes(t, h)
	})
}

func TestLaunch_AStopEndsTheWaitForTheTakeoverAndResumesNoRun(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	leaveRunOpen(t, h)

	const reached = 500 * time.Millisecond

	h.takeover = time.Hour

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	engine, err := NewEngine(ctx, h.opts, h.deps())
	require.NoError(t, err)

	launched := make(chan error, 1)
	began := time.Now()

	time.AfterFunc(reached, stop)

	go func() { launched <- engine.Launch() }()

	err = receive(t, launched)
	assert.GreaterOrEqual(t, time.Since(began), reached, "the launch was at its wait when the stop came")
	require.NoError(t, engine.Shutdown(t.Context()))
	require.ErrorIs(t, err, ErrStartStopped)
	require.ErrorIs(t, err, errStoppedAtLaunch)
	assert.True(t, OnlyStartStopped(err), "%v", err)
	assert.Len(t, h.agents.seen(), 1, "the stopped start resumed no run")

	requireNextStartResumes(t, h)
}

// A worker that waits for a silent database is left, and the stop says so in its result and not only on the terminal.
func TestShutdown_AWorkerThatWaitsForASilentDatabaseIsAnError(t *testing.T) {
	t.Parallel()

	h, engine, wire, said := engineBehind(t, 0)
	// The pool closes only when the worker lets its connection go.
	t.Cleanup(wire.end)

	wire.mute()

	err := engine.Shutdown(t.Context())
	engine.downErr = nil

	require.ErrorContains(t, err, "the stop left work that had not ended")
	assert.Equal(t, 1, strings.Count(said.String(), "The open runs stay open"))
	assert.Zero(t, h.agents.running(), "the agent ended with the engine")
}

// On Postgres the engine also owns the database. Work that the stop left still runs for it, so an engine with another state folder waits as well.
func TestShutdown_ThePostgresDatabaseStaysLockedUntilTheWorkThatTheStopLeftHasEnded(t *testing.T) {
	t.Parallel()

	for name, leave := range map[string]func(*testing.T, func(*testing.T) *harness) leftWork{"an agent": leftAgent, "an agent its runner stopped": leftByRunner, "a command": leftCommand} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// postgresHarness puts the state on a new Postgres database.
			left := leave(t, postgresHarness)
			require.ErrorIs(t, left.engine.Shutdown(t.Context()), errLeft)
			// The cleanup of the harness stops the engine again, and gets the result of the first stop.
			left.engine.downErr = nil

			other := left.h.opts
			other.StateDir = t.TempDir() + "/state"
			other.Database = sameDatabase(t, left.h.opts.Database)

			early, err := NewEngine(t.Context(), other, left.h.deps())
			if err == nil {
				require.NoError(t, early.Shutdown(t.Context()))
			}

			require.ErrorContains(t, err, "another engine holds this database", "the work still runs for this database")

			left.free()
			soon(t, func() bool {
				running, err := engineRuns(left.engine.dir, nil)

				return err == nil && !running
			}, "the state folder is free when the work has ended")

			// The two locks go together, so the database is free as soon as the folder is.
			next, err := NewEngine(t.Context(), other, left.h.deps())
			require.NoError(t, err)
			require.NoError(t, next.Shutdown(t.Context()))
		})
	}
}

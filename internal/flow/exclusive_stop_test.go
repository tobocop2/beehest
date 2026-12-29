package flow

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
)

// stopsTheEngine is a command that stops the engine on its first run and fails with the stop: the call fails while the engine stops. Every later run succeeds.
func stopsTheEngine(t *testing.T, engine func() *Engine, ran *atomic.Int32) func(context.Context, CommandRequest) error {
	t.Helper()

	return func(ctx context.Context, _ CommandRequest) error {
		if ran.Add(1) > 1 {
			return nil
		}

		running := engine()

		go func(stopCtx context.Context) { assert.NoError(t, running.Shutdown(stopCtx)) }(ctx)

		hang(running.ctx.Done())

		return errors.New("the command ended with the stop of the engine")
	}
}

func TestExclusiveStop_ARunWhoseCallFailsWhileTheEngineStopsStaysOpenAndRunsTheCallAgainAtTheNextStart(t *testing.T) {
	t.Parallel()

	// The call is queued by a run of the test item that holds its claim. The next start recovers that run, which holds its claim again before the call runs.
	call := ExclusiveInput{Kind: kindCommand, Run: runID(testItem, 1), RunItem: testItem, Project: testProject, Item: testItem, Request: CommandRequest{Project: testProject, Item: testItem, Run: []string{"call"}}}

	for name, run := range map[string]struct {
		workflow string
		start    func(*Engine) (dbos.WorkflowHandle[ExclusiveOutput], error)
	}{
		"the exclusive run": {exclusiveName, func(e *Engine) (dbos.WorkflowHandle[ExclusiveOutput], error) {
			return dbos.RunWorkflow(e.ctx, e.exclusive, call)
		}},
		"the host job": {hostJobName, func(e *Engine) (dbos.WorkflowHandle[ExclusiveOutput], error) {
			return dbos.RunWorkflow(e.ctx, e.hostJob, call)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)

			var (
				ran   atomic.Int32
				first atomic.Pointer[Engine]
			)

			engine, err := NewEngine(t.Context(), h.opts, h.deps())
			require.NoError(t, err)

			first.Store(engine)
			require.NoError(t, engine.Launch())

			held := holdRun(t, h, engine, stopsTheEngine(t, first.Load, &ran))

			_, err = run.start(engine)
			require.NoError(t, err)

			// The call fails while the engine stops. Shutdown returns once the run has unwound.
			require.Error(t, receive(t, held.done), "the run of the item ends its wait with the stop of the engine")
			require.NoError(t, engine.Shutdown(t.Context()))

			next := h.engine(t)
			t.Cleanup(func() { held.once.Do(func() { close(held.release) }) })

			var rows []dbos.WorkflowStatus

			waitOn(t, condition(func() bool {
				rows, err = dbos.ListWorkflows(next.ctx, dbos.WithFilterName(run.workflow), dbos.WithFilterLoadOutput(true))

				return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusSuccess
			}))

			text, isText := rows[0].Output.(string)
			require.True(t, isText)
			assert.NotContains(t, text, "shutting down", "the stop is not the saved result of the run: the next start ran the call again")
			assert.NotContains(t, text, `"failure"`, "the run that the next start ran ends with no failure")
			assert.EqualValues(t, 2, ran.Load(), "the call ran at the stop and once more at the next start")
		})
	}
}

func TestExclusiveStop_ACallThatFailsEndsAsTheStopOnlyWhenTheEngineStopped(t *testing.T) {
	t.Parallel()

	// A call of a kind that no run has fails at once with no step, so the test sets the state of the engine and nothing else.
	in := ExclusiveInput{Kind: "none", Project: testProject, Item: testItem}

	for name, run := range map[string]func(*Engine) (ExclusiveOutput, error){
		"the exclusive run": func(e *Engine) (ExclusiveOutput, error) { return e.exclusive(e.ctx, in) },
		"the host job":      func(e *Engine) (ExclusiveOutput, error) { return e.hostJob(e.ctx, in) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			engine := newHarness(t).opened(t)

			out, err := run(engine)

			require.NoError(t, err, "while the engine runs, a failed call is a result of the run")
			require.NotNil(t, out.Failure)
			assert.Contains(t, out.Failure.Text, "no kind")

			require.NoError(t, engine.Shutdown(t.Context()))

			out, err = run(engine)

			require.ErrorIs(t, err, context.Canceled, "once the engine stopped, the failed call is the stop")
			assert.Nil(t, out.Failure, "the stop is no saved failure")
		})
	}
}

func TestTrackGate_OnlyAGateGetsAContextThatTheEndOfTheRunCancels(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).opened(t)

	for kind, tracked := range map[string]bool{kindGate: true, kindMerge: false, kindCommand: false} {
		run, _, end := engine.trackGate(engine.ctx, ExclusiveInput{Kind: kind})

		require.NoError(t, run.Err(), "the run of kind %s runs until its end", kind)

		end()

		assert.Equal(t, tracked, run.Err() != nil, "the end of a run of kind %s cancels its context only when the kind is tracked", kind)
	}
}

func TestTrackGate_ACancelOfACommandOnABuildHostEndsItsWaitAndNotItsJob(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.commands.jobs = &fakeHostJobs{}
	engine := h.opened(t)

	run, a, end := engine.trackGate(engine.ctx, ExclusiveInput{Kind: kindCommand, HostKey: "box", Request: CommandRequest{Host: "box"}})
	defer end()

	a.cancel()

	require.ErrorIs(t, context.Cause(run), errWaitCut)
	assert.NotErrorIs(t, context.Cause(run), host.ErrCanceled, "that cause stops the job on the host")
}

func TestExclusiveStop_ACallThatPanicsFailsItsRunAndLeavesTheEngineRunning(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).opened(t)
	count := -1

	out, err := engine.stoppable(engine.ctx, ExclusiveInput{Kind: kindCommand}, "place", 1, func(dbos.Context, ExclusiveInput, *ExclusiveOutput) error {
		return errors.New(strings.Repeat("x", count))
	})

	require.ErrorContains(t, err, "the call of kind command panicked: strings: negative Repeat count")
	assert.Nil(t, out.Failure, "a panic is no result of the call")
}

func TestExclusiveStop_NoJobEntersAPlaceThatACanceledProgramStillTakes(t *testing.T) {
	t.Parallel()

	job := func(id, place string) *attempt {
		return &attempt{id: id, place: place, gate: true, cancel: func() {}, ended: make(chan struct{})}
	}

	var list cancels

	stuck := job("stuck", "a")

	require.Empty(t, list.enter(stuck, 1))
	require.Empty(t, list.enter(job("beside", "a"), 1), "the queue keeps the count of a place where no job was cut")
	list.forget(list.attempts())
	list.add(stuck)
	require.Len(t, list.stop("stuck"), 1)

	assert.Equal(t, "stuck", list.enter(job("next", "a"), 1), "the next job of the place is refused and learns which job takes it")
	assert.Equal(t, "stuck", list.enter(job("stuck", "a"), 1), "a second run of the canceled job is refused too")
	assert.Empty(t, list.attempts(), "a refused job is not listed")
	assert.Empty(t, list.enter(job("other", "b"), 1), "a job of another place starts")

	assert.Empty(t, list.enter(job("second", "a"), 2), "a place for two jobs has room for one beside the canceled one")
	assert.Equal(t, "stuck", list.enter(job("third", "a"), 2), "and for no third one")

	close(stuck.ended)
	assert.Empty(t, list.enter(job("next", "a"), 2), "the place is free after the program stopped")
}

// A program that does not stop takes the place of its own host or project only. The next job of that place is refused, and a job of another place runs.
func TestExclusiveStop_AProgramThatDoesNotStopTakesOnlyThePlaceOfItsHostOrProject(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		host  string
		start func(*Engine, ExclusiveInput) (dbos.WorkflowHandle[ExclusiveOutput], error)
		other func(*ExclusiveInput)
	}{
		"a job on another host": {
			"a",
			func(e *Engine, in ExclusiveInput) (dbos.WorkflowHandle[ExclusiveOutput], error) {
				return dbos.RunWorkflow(e.ctx, e.hostJob, in)
			},
			func(in *ExclusiveInput) { in.HostKey = "b" },
		},
		"a job of another project": {
			"",
			func(e *Engine, in ExclusiveInput) (dbos.WorkflowHandle[ExclusiveOutput], error) {
				return dbos.RunWorkflow(e.ctx, e.exclusive, in)
			},
			func(in *ExclusiveInput) { in.Project = "other" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.jobStop = 100 * time.Millisecond

			started, stops := make(chan string, 1), make(chan struct{})
			engine := h.engine(t)
			held := holdRun(t, h, engine, func(_ context.Context, request CommandRequest) error {
				if request.Run[0] == "stuck" {
					started <- "stuck"
					<-stops
				}

				return nil
			})

			t.Cleanup(func() {
				close(stops)
				assert.NoError(t, held.finish())
			})

			job := func(command string) ExclusiveInput {
				return ExclusiveInput{Kind: kindCommand, Run: runID(testItem, 1), RunItem: testItem, Project: testProject, HostKey: c.host, Item: testItem, Request: CommandRequest{Project: testProject, Item: testItem, Run: []string{command}}}
			}

			stuck, err := c.start(engine, job("stuck"))
			require.NoError(t, err)
			receive(t, started)
			require.Len(t, engine.cancels.stop(stuck.GetWorkflowID()), 1)

			_, err = stuck.GetResult()
			require.ErrorContains(t, err, errStillStops.Error())

			in := job("next")
			c.other(&in)

			beside, err := c.start(engine, in)
			require.NoError(t, err)

			out, err := beside.GetResult()
			require.NoError(t, err)
			assert.Nil(t, out.Failure, "a job of another place runs")

			next, err := c.start(engine, job("next"))
			require.NoError(t, err)

			out, err = next.GetResult()
			require.NoError(t, err)
			require.NotNil(t, out.Failure, "the next job of the place does not run")
			assert.Contains(t, out.Failure.Text, "the job "+stuck.GetWorkflowID()+" was canceled, its program did not stop within 100ms and still runs, so this job does not start beside it")
		})
	}
}

func TestExclusiveStop_TheRefusalOfTheNextJobNamesTheCommandForItsOwnItem(t *testing.T) {
	t.Parallel()

	engine, job := waitedJob(t, newHarness(t))
	engine.cancels.add(&attempt{id: "stuck", place: "a", gate: true, cancel: func() {}, ended: make(chan struct{})})
	require.Len(t, engine.cancels.stop("stuck"), 1)

	err := engine.takePlace(&attempt{id: job, place: "a", gate: true, cancel: func() {}, ended: make(chan struct{})}, 1)
	require.EqualError(t, err, "the job stuck was canceled, its program did not stop within 5m0s and still runs, so this job does not start beside it. "+
		"Stop the program of that job. Run beehest resume 12 to continue it from its last finished step")
	require.ErrorIs(t, err, errProgramRuns, "a resume runs the refused job again")
}

func TestExclusiveStop_TheWaitForTheStopGoesOnAfterTheEndOfTheContextOfTheRun(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.deps.Clock.JobStop = time.Hour

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	a := &attempt{id: "job", ended: make(chan struct{})}
	time.AfterFunc(100*time.Millisecond, func() { close(a.ended) })

	require.NoError(t, engine.waitForStop(canceled, a), "the wait ends with the program and not with the canceled context")
}

func TestExclusiveStop_ACallThatSucceedsIsSavedAsASuccessAfterTheEngineStopped(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).opened(t)
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, engine.ctx.Err(), "the engine has stopped")

	out := ExclusiveOutput{Command: CommandOutput{Stdout: "done"}}

	saved, err := engine.endCall(&out, nil)

	require.NoError(t, err)
	assert.Equal(t, "done", saved.Command.Stdout, "a result that the call returned is true after the stop")
	assert.Nil(t, saved.Failure)

	_, err = engine.endCall(&out, errors.New("the call failed"))

	require.ErrorIs(t, err, context.Canceled, "a call that failed while the engine had stopped is the stop")
}

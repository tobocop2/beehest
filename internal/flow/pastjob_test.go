package flow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
)

const (
	// goesOn is the work after a job: a local command, a job on the host, a command that ends the run the first time, and a last command.
	goesOn = `
    command(name = "local", run = ["local"])
    command(name = "other", run = ["other"], host = "build", slots = "mutation")
    command(name = "hold", run = ["hold"])
    command(name = "after", run = ["after"])
`
	// stopsThere is goesOn with no work that finishes between the job and the end of the run.
	stopsThere = `
    command(name = "hold", run = ["hold"])
    command(name = "after", run = ["after"])
`
)

// The two ends of a run that pastRig makes in the command "hold".
const (
	endsFailed   = "failed"
	endsCanceled = "canceled"
)

// asValue makes the call of a job return its failure as a value, as the sweep of the example does.
func asValue(job string) string { return strings.TrimSuffix(job, ")") + `, failure = "return")` }

// pastRig runs a workflow whose first call of the command "job" does what the test says, and whose first call of "hold" ends the run. It counts the calls of each command.
type pastRig struct {
	t      *testing.T
	h      *harness
	engine *Engine
	// file is the workflow file of the run, and text is what start wrote in it.
	file, text string
	// change sets other collaborators for the next engine.
	change func(*Deps)
	end    string
	// job is the first call of the command "job". Every later call succeeds.
	job     func(context.Context) error
	holding chan struct{}

	mu    sync.Mutex
	calls map[string]int
}

func newPastRig(t *testing.T, end string, job func(context.Context) error) *pastRig {
	t.Helper()

	return newPastRigOn(t, newHarness(t), end, job)
}

func newPastRigOn(t *testing.T, h *harness, end string, job func(context.Context) error) *pastRig {
	t.Helper()

	rig := &pastRig{t: t, h: h, change: func(*Deps) {}, end: end, job: job, holding: make(chan struct{}), calls: map[string]int{}}
	rig.h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	rig.h.commands.before = rig.call

	return rig
}

// call counts the command and gives its end. It does not count the git commands of a merge.
func (r *pastRig) call(ctx context.Context, request CommandRequest) error {
	name := request.Run[0]
	if name == "git" {
		return nil
	}

	r.mu.Lock()
	r.calls[name]++
	first := r.calls[name] == 1
	r.mu.Unlock()

	switch {
	case !first:
		return nil
	case name == "job":
		return r.job(ctx)
	case name == "hold":
		close(r.holding)

		if r.end == endsFailed {
			return errFake
		}

		<-ctx.Done()

		return ctx.Err()
	}

	return nil
}

// ran returns how often each command was called.
func (r *pastRig) ran() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := map[string]int{}
	for name, count := range r.calls {
		out[name] = count
	}

	return out
}

func (r *pastRig) client() *Client { return r.h.client(r.t, testVersion) }

// start runs the workflow whose main makes the calls of body.
func (r *pastRig) start(body string) <-chan runOutcome {
	r.t.Helper()

	r.engine = launchedWith(r.t, r.h, r.change)

	r.text = "def main(item):\n" + body
	r.file = writeFlow(r.t, r.text)

	return runInBackground2(r.engine, r.file)
}

// cancel cancels the run as a person does.
func (r *pastRig) cancel() {
	r.t.Helper()
	require.NoError(r.t, r.client().Cancel(testItem))
	r.h.tick(r.t)
}

// endInHold waits until the run ended in the command "hold" and stops the engine.
func (r *pastRig) endInHold() {
	r.t.Helper()
	receive(r.t, r.holding)

	want := dbos.WorkflowStatusError
	if r.end == endsCanceled {
		want = dbos.WorkflowStatusCancelled

		r.cancel()
	}

	waitOn(r.t, condition(func() bool { return childStatus(r.t, r.engine, testItem) == want }))
	require.NoError(r.t, r.engine.Shutdown(r.t.Context()))
}

// steps reads the recorded steps of the test run. It needs no engine.
func (r *pastRig) steps() []dbos.StepInfo {
	r.t.Helper()

	steps, err := dbos.GetWorkflowSteps(r.client().flow, testRun, dbos.WithStepsLoadOutput(true))
	require.NoError(r.t, err)

	return steps
}

// jobRow is the first job of the test run that has the name.
func (r *pastRig) jobRow(name string) dbos.WorkflowStatus {
	r.t.Helper()

	rows, err := dbos.ListWorkflows(r.client().flow, dbos.WithFilterName(name), dbos.WithFilterParentWorkflowID(testRun))
	require.NoError(r.t, err)
	require.NotEmpty(r.t, rows)

	return rows[0]
}

// resumes resumes the run once and requires that it ends well on a new engine.
func (r *pastRig) resumes() {
	r.t.Helper()
	require.NoError(r.t, r.client().Resume(testItem))

	last := acc933Last(r.t, launchedWith(r.t, r.h, r.change), run.terminal)
	require.Equal(r.t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
}

// holdOpenAfter holds the run in its release, once done reports true for its steps, until the run is canceled or the engine stops.
func (r *pastRig) holdOpenAfter(done func([]dbos.StepInfo) bool) <-chan struct{} {
	reached := make(chan struct{})

	var once sync.Once

	r.h.life.onRelease = func() {
		steps, err := dbos.GetWorkflowSteps(r.engine.ctx, testRun, dbos.WithStepsLoadOutput(true))
		if err != nil || !done(steps) {
			return
		}

		once.Do(func() {
			close(reached)
			until(r.t.Context(), func() bool {
				last, found, err := latestRun(viewOf(r.engine.ctx, r.engine.dir), testItem)

				return r.engine.ctx.Err() != nil || (err == nil && found && stateOf(last.Status.Status) == runCancelled)
			})
		})
	}

	return reached
}

// refusals are the ends of a job that a resume repairs when the run is not past the job. A fault of the engine is one of them: the job has no result.
var refusals = map[string]func(context.Context) error{
	"the claim is lost":  func(context.Context) error { return fmt.Errorf("the job did not start: %w", errClaimLost) },
	"a program runs":     func(context.Context) error { return fmt.Errorf("the job did not start: %w", errProgramRuns) },
	"the engine faulted": func(context.Context) error { panic("a fault of the test") }, //nolint:forbidigo // stands for a panic of the code of the job
}

func TestHostResult_AResumeKeepsARefusalThatTheRunTookAsAValueBeforeFinishedWork(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for refusal, first := range refusals {
			for _, end := range []string{endsFailed, endsCanceled} {
				t.Run(kind+", "+refusal+", "+end, func(t *testing.T) {
					t.Parallel()

					rig := newPastRig(t, end, first)
					rig.start(asValue(job) + goesOn)
					rig.endInHold()

					before := rig.jobRow(hostJobName)

					rig.resumes()

					after := rig.jobRow(hostJobName)
					assert.Equal(t, before.Status, after.Status, "the resume does not touch the job")
					assert.Equal(t, before.QueueName, after.QueueName)
					assert.Equal(t, map[string]int{"job": 1, "local": 1, "other": 1, "hold": 2, "after": 1}, rig.ran())
				})
			}
		}
	}
}

func TestHostResult_AResumeRunsARefusedJobWhoseValueNoFinishedWorkFollows(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for _, end := range []string{endsFailed, endsCanceled} {
			t.Run(kind+", "+end, func(t *testing.T) {
				t.Parallel()

				rig := newPastRig(t, end, refusals["the claim is lost"])
				rig.start(asValue(job) + stopsThere)
				rig.endInHold()
				rig.resumes()

				assert.Equal(t, map[string]int{"job": 2, "hold": 2, "after": 1}, rig.ran())
			})
		}
	}
}

func TestHostResult_AResumeRunsARefusedJobThatEndedTheRunBeforeItsFinish(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig := newPastRig(t, endsFailed, refusals["the claim is lost"])
			done := rig.start(job + `
    command(name = "after", run = ["after"])

def finish(item):
    command(name = "job", run = ["bye"])
    command(name = "far", run = ["far"], host = "build", slots = "mutation")
`)
			require.ErrorIs(t, receive(t, done).err, errClaimLost)
			require.Equal(t, map[string]int{"job": 1, "bye": 1, "far": 1}, rig.ran(), "control: finish ran its commands after the refusal")
			require.NoError(t, rig.engine.Shutdown(t.Context()))

			rig.resumes()

			assert.Equal(t, map[string]int{"job": 2, "after": 1, "bye": 2, "far": 2}, rig.ran())
		})
	}
}

func TestHostResult_AResumeRunsNoFinishedWorkAgainAfterAJobThatAnEarlierResumeReopened(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for _, end := range []string{endsFailed, endsCanceled} {
			t.Run(kind+", "+end, func(t *testing.T) {
				t.Parallel()

				started := make(chan struct{})
				rig := newPastRig(t, end, func(ctx context.Context) error {
					close(started)
					<-ctx.Done()

					return ctx.Err()
				})
				done := rig.start(job + goesOn)
				receive(t, started)
				rig.cancel()
				require.Error(t, receive(t, done).err)

				require.NoError(t, rig.client().Resume(testItem))
				rig.endInHold()
				require.Equal(t, 1, countSteps(rig.steps(), rewindStepName), "control: the run opened its job again")

				rig.resumes()

				assert.Equal(t, map[string]int{"job": 2, "local": 1, "other": 1, "hold": 2, "after": 1}, rig.ran())
			})
		}
	}
}

func TestHostResult_AResumeRunsNoFinishedWorkAgainAfterAMergeThatAnEarlierResumeReopened(t *testing.T) {
	t.Parallel()

	for _, end := range []string{endsFailed, endsCanceled} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()

			batch := newBatchRig(t)
			batch.foldOf("1")
			batch.merger.hold = make(chan context.Context)

			rig := newPastRigOn(t, batch.h, end, nil)
			rig.change = func(deps *Deps) { deps.Batch, deps.Gate, deps.Merge = batch.host, batch.gate, batch.merger }

			done := rig.start(`    g = gate(name = "g")
    merge(members = [` + batch.member("1") + `], base = "main", repo = "o/r", gate = g, name = "b")` + goesOn)
			receive(t, batch.merger.hold)
			rig.cancel()
			require.Error(t, receive(t, done).err)

			batch.merger.hold = nil

			require.NoError(t, rig.client().Resume(testItem))
			rig.endInHold()
			require.Equal(t, 1, countSteps(rig.steps(), rewindStepName), "control: the run opened its merge again")

			rig.resumes()

			assert.Equal(t, map[string]int{"local": 1, "other": 1, "hold": 2, "after": 1}, rig.ran())
			assert.Equal(t, []string{"1"}, batch.merger.asked, "the member merges once")
		})
	}
}

// stuckJob runs the workflow until a person canceled it in its job, whose program does not stop, and resumes it once. The returned function stops the program.
func (r *pastRig) stuckJob(body string) (stop func()) {
	r.t.Helper()

	started, stops := make(chan struct{}), make(chan struct{})
	stop = sync.OnceFunc(func() { close(stops) })
	r.t.Cleanup(stop)

	r.h.jobStop = time.Second
	r.job = func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		<-stops

		return ctx.Err()
	}

	done := r.start(body)
	receive(r.t, started)
	r.cancel()
	require.Error(r.t, receive(r.t, done).err)
	require.NoError(r.t, r.client().Resume(testItem))

	return stop
}

// failedStop reports whether the steps hold a wait for the earlier program of a job that failed.
func failedStop(steps []dbos.StepInfo) bool {
	for _, step := range steps {
		if step.StepName == jobStopStepName && step.Error != nil {
			return true
		}
	}

	return false
}

func TestHostResult_AResumeKeepsAFailedWaitForAProgramThatTheRunTookAsAValueBeforeFinishedWork(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for _, end := range []string{endsFailed, endsCanceled} {
			t.Run(kind+", "+end, func(t *testing.T) {
				t.Parallel()

				rig := newPastRig(t, end, nil)
				stop := rig.stuckJob(asValue(job) + strings.Replace(goesOn, `, host = "build", slots = "mutation"`, "", 1))
				receive(t, rig.holding)
				stop()
				rig.endInHold()
				require.True(t, failedStop(rig.steps()), "control: the wait for the program failed")

				rig.resumes()

				assert.Equal(t, map[string]int{"job": 1, "local": 1, "other": 1, "hold": 2, "after": 1}, rig.ran())
			})
		}
	}
}

func TestHostResult_AResumeOfACanceledRunWaitsAgainForAProgramThatEndedTheRun(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig := newPastRig(t, endsCanceled, nil)
			reached := rig.holdOpenAfter(failedStop)
			stop := rig.stuckJob(job + "\n    command(name = \"after\", run = [\"after\"])\n")
			receive(t, reached)
			rig.cancel()
			stop()
			require.NoError(t, rig.engine.Shutdown(t.Context()))

			rig.resumes()

			assert.Equal(t, map[string]int{"job": 2, "after": 1}, rig.ran())
		})
	}
}

// pausedGate starts its program only after release is closed. It calls started at each call of Run.
type pausedGate struct {
	gate
	started func()
	release <-chan struct{}
}

func (g pausedGate) Run(ctx context.Context, project, item, host string, job GateJob) (GateResult, error) {
	g.started()

	select {
	case <-g.release:
		return g.gate.Run(ctx, project, item, host, job)
	case <-ctx.Done():
		return GateResult{}, ctx.Err()
	}
}

func TestHostResult_AResumeOfACanceledRunRunsARefusedGateAgain(t *testing.T) {
	t.Parallel()

	for refusal, refused := range map[string]error{
		"a program runs":               fmt.Errorf("the gate did not start: %w", errProgramRuns),
		"the folder has other changes": gatepkg.RequireClean("/w", gatepkg.State{}),
	} {
		for name, read := range map[string]bool{"the run read the refusal": true, "the run did not read it": false} {
			t.Run(refusal+", "+name, func(t *testing.T) {
				t.Parallel()

				rig := newPastRig(t, endsCanceled, nil)
				rig.h.gate.results, rig.h.gate.err = []GateResult{{Passed: true}}, refused

				reached := rig.holdOpenAfter(func(steps []dbos.StepInfo) bool { return countSteps(steps, resultStepName) == 1 })
				started, release := make(chan struct{}), make(chan struct{})
				begun := sync.OnceFunc(func() { close(started) })
				open := sync.OnceFunc(func() { close(release) })
				rig.change = func(deps *Deps) { deps.Gate = pausedGate{gate: deps.Gate, started: begun, release: release} }

				if read {
					open()
				}

				rig.start(`    gate(name = "g")
    command(name = "after", run = ["after"])
`)

				if read {
					receive(t, reached)
					rig.cancel()
				} else {
					receive(t, started)
					// The cancel takes the run alone, not its gate, so the run has ended before the gate has a result that it can read.
					require.NoError(t, dbos.CancelWorkflow(rig.client().flow, testRun))
					rig.h.tick(t)
					open()
					waitOn(t, condition(func() bool {
						rows := lostGateRows(t, rig.engine)

						return len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusSuccess
					}))
				}

				require.NoError(t, rig.engine.Shutdown(t.Context()))

				require.Equal(t, read, countSteps(rig.steps(), resultStepName) == 1, "control: the run read the refusal only when the test says so")

				rig.h.gate.err = nil

				rig.resumes()

				assert.Len(t, rig.h.gate.waitedOn(), 2, "the gate runs again")
				assert.Equal(t, map[string]int{"after": 1}, rig.ran())
			})
		}
	}
}

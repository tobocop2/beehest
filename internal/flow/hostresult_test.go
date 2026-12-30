package flow

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// liveJobs is a host job runner whose wait ends only with its context or with release. It records the job key of each submit.
type liveJobs struct {
	fakeHostJobs

	waiting chan struct{}
	release chan struct{}
	cut     chan error
	// cutSubmit makes the first submit wait for the end of its context, as a submit does that a lost claim cuts in the middle of the call.
	cutSubmit  atomic.Bool
	submitting chan struct{}

	keyMu sync.Mutex
	keys  []string
}

func newLiveJobs() *liveJobs {
	return &liveJobs{waiting: make(chan struct{}, 8), release: make(chan struct{}), cut: make(chan error, 8), submitting: make(chan struct{}, 1)}
}

func (l *liveJobs) Submit(ctx context.Context, request CommandRequest) (model.JobID, error) {
	l.keyMu.Lock()
	l.keys = append(l.keys, host.JobKey(ctx))
	l.keyMu.Unlock()

	job, err := l.fakeHostJobs.Submit(ctx, request)

	if l.cutSubmit.CompareAndSwap(true, false) {
		l.submitting <- struct{}{}
		<-ctx.Done()

		return "", ctx.Err()
	}

	return job, err
}

func (l *liveJobs) Await(ctx context.Context, request CommandRequest, job model.JobID) (CommandOutput, error) {
	out, err := l.fakeHostJobs.Await(ctx, request, job)
	l.waiting <- struct{}{}

	select {
	case <-ctx.Done():
		l.cut <- context.Cause(ctx)

		return CommandOutput{}, context.Cause(ctx)
	case <-l.release:
		return out, err
	}
}

func (l *liveJobs) submitKeys() []string {
	l.keyMu.Lock()
	defer l.keyMu.Unlock()

	return append([]string(nil), l.keys...)
}

// hostResultHarness is a harness whose slot command runs on the build host box as the job of jobs.
func hostResultHarness(t *testing.T, jobs *liveJobs) *harness {
	t.Helper()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	h.commands.jobs = jobs

	return h
}

// openCommandJobs lists the host jobs that are still open in the store.
func openCommandJobs(t *testing.T, engine *Engine) []dbos.WorkflowStatus {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(hostJobName), dbos.WithFilterStatus(dbos.WorkflowStatusPending))
	require.NoError(t, err)

	return rows
}

// loseCommandClaim makes the next tick lose the claim of the test run, waits for the end of the run and gives the claim store its answer back.
func loseCommandClaim(t *testing.T, h *harness, run <-chan runOutcome) {
	t.Helper()

	h.beats.fail(testOwner+testItem, "another engine holds the claim", nil)
	h.tick(t)
	require.ErrorIs(t, receive(t, run).err, errClaimLost)
	h.tick(t)
	h.beats.fail("", "", nil)
}

func TestHostResult_ALostClaimKeepsTheWaitForTheJobAndAResumeReadsItsEnd(t *testing.T) {
	t.Parallel()

	jobs := newLiveJobs()
	h := hostResultHarness(t, jobs)
	engine, _ := lostEngine(t, h, h.deps().Gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(hostCommand)))
	receive(t, jobs.waiting)

	loseCommandClaim(t, h, run)

	assert.Len(t, openCommandJobs(t, engine), 1, "the job goes on, so its run still counts against the slots of the host")
	assert.Empty(t, jobs.cut, "the loss of the claim does not cut the wait")

	close(jobs.release)

	_, err := resumeAndJoin(t, engine, h.client(t, testVersion))

	require.NoError(t, err, "the resume reads the real end of the job")
	assert.Equal(t, []string{"x"}, jobs.submits, "the resume submits no second job")
}

func TestHostResult_AnEngineThatStartsAgainAfterALostClaimStillWaitsForTheJob(t *testing.T) {
	t.Parallel()

	jobs := newLiveJobs()
	h := hostResultHarness(t, jobs)
	first := h.engineWith(t, func(*Engine) {})
	run := runInBackground2(first, writeFlow(t, bodyFlow(hostCommand)))
	receive(t, jobs.waiting)

	loseCommandClaim(t, h, run)
	require.NoError(t, first.Shutdown(t.Context()))

	second := h.engineWith(t, func(*Engine) {})
	receive(t, jobs.waiting)
	close(jobs.release)

	_, err := resumeAndJoin(t, second, h.client(t, testVersion))

	require.NoError(t, err, "the next engine reads the real end of the job")
	assert.Equal(t, []string{"x"}, jobs.submits)
}

func TestHostResult_AStartThatTheClaimCheckRefusedRunsOnTheResume(t *testing.T) {
	t.Parallel()

	jobs := newLiveJobs()
	close(jobs.release)

	h := hostResultHarness(t, jobs)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	// The lease lapses once, when the queue grants the slot, which is before the submit.
	var lapse sync.Once
	h.slots = func(string, string, string) (SlotGrant, error) {
		lapse.Do(func() { clk.advance(trustLimit) })

		return SlotGrant{Host: "box", Count: 1}, nil
	}
	engine := launchedWith(t, h, func(deps *Deps) { clk.install(&deps.Clock) })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())
	require.ErrorIs(t, err, errClaimLost)
	require.Empty(t, jobs.submits, "control: the claim check refused the start")

	_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

	require.NoError(t, err, "the refusal is no result of the job, so the resume starts it")
	assert.Equal(t, []string{"x"}, jobs.submits)
}

func TestHostResult_ASubmitThatALostClaimCutRunsAgainWithTheSameKeyOnTheResume(t *testing.T) {
	t.Parallel()

	jobs := newLiveJobs()
	jobs.cutSubmit.Store(true)
	close(jobs.release)

	h := hostResultHarness(t, jobs)
	engine, _ := lostEngine(t, h, h.deps().Gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(hostCommand)))
	receive(t, jobs.submitting)

	loseCommandClaim(t, h, run)

	_, err := resumeAndJoin(t, engine, h.client(t, testVersion))

	require.NoError(t, err, "a submit that was cut stores no result of the job")
	keys := jobs.submitKeys()
	require.Len(t, keys, 2)
	assert.Equal(t, keys[0], keys[1], "the host gets the key of the first submit, so it gives back a job that it already started")
}

func TestHostResult_ACancelEndsTheWaitAndAResumeWaitsForTheSameJob(t *testing.T) {
	t.Parallel()

	jobs := newLiveJobs()
	h := hostResultHarness(t, jobs)
	h.jobStop = 2 * time.Second
	engine, _ := lostEngine(t, h, h.deps().Gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(hostCommand)))
	receive(t, jobs.waiting)

	require.NoError(t, h.client(t, testVersion).Cancel(testItem))
	h.tick(t)
	require.Error(t, receive(t, run).err)
	require.NotErrorIs(t, receive(t, jobs.cut), host.ErrCanceled, "the cancel ends the wait and does not stop the job")

	again := resumeRun(t, engine, h.client(t, testVersion))
	receive(t, jobs.waiting)
	close(jobs.release)

	_, err := resultOfHandle(t, engine.ctx, again)

	require.NoError(t, err)
	assert.Equal(t, []string{"x"}, jobs.submits, "the resume submits no second job")
	assert.Equal(t, []model.JobID{"job-1", "job-1"}, jobs.awaits)
}

func TestHostResult_AHeldGateStaysHeldThroughACancelAndAResume(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h, engine := stopHarness(t, gate)
	client := h.client(t, testVersion)

	run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))
	gate.awaitPoll(t, run, 0)
	require.NoError(t, client.HoldGate(testItem))
	h.tick(t)
	waitOn(t, condition(gate.stopped))

	require.NoError(t, client.Cancel(testItem))
	h.tick(t)
	require.Error(t, receive(t, run).err)

	again := resumeRun(t, engine, client)

	// The resume wrote the queue of the gate before it returned, so no wait is needed to see a release.
	held, ok, err := client.readGate(testItem)
	require.NoError(t, err)
	require.True(t, ok, "the gate is open again")
	assert.True(t, held.held(), "a resume does not release a held gate")
	assert.Equal(t, 1, gate.jobs(), "a held gate starts no job")

	require.NoError(t, client.ReleaseGate(testItem))
	waitOn(t, condition(func() bool { return gate.jobs() == 2 }))
	gate.finish(1)

	_, err = resultOfHandle(t, engine.ctx, again)

	require.NoError(t, err, "a release starts the gate")
}

func TestHostResult_AMergeThatTheClaimCheckRefusedIsARunThatAResumeRunsAgain(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	run := startHeldRun(t, rig.h, rig.deps())
	loseClaim(run.engine, runID(testItem, 1), "a test lost the claim")

	handle, err := dbos.RunWorkflow(run.engine.ctx, run.engine.exclusive, ExclusiveInput{Kind: kindMerge, Run: runID(testItem, 1), RunItem: testItem, Project: testProject, Item: "1", Head: rig.heads["1"]},
		dbos.WithQueue(run.engine.exclusiveQueue), dbos.WithQueuePartitionKey(testProject))
	require.NoError(t, err)
	_, err = handle.GetResult()
	require.NoError(t, err)
	require.Error(t, run.finish())

	client := rig.h.client(t, testVersion)
	row, err := client.row(handle.GetWorkflowID())
	require.NoError(t, err)
	again, err := client.refusedRun(row)

	require.NoError(t, err)
	assert.True(t, again, "the merger was never asked, so the refusal is no result of the merge")
	assert.Empty(t, rig.merger.asked)
}

func TestHostResult_AMergeThatWaitsForItsRunOnTheHeldQueueGoesBackToTheExclusiveQueue(t *testing.T) {
	t.Parallel()

	text, err := json.Marshal(ExclusiveInput{Kind: kindMerge, Project: testProject})
	require.NoError(t, err)

	queue, _, err := gateRewindTarget(dbos.WorkflowStatus{Name: exclusiveName, QueueName: heldQueueName, Input: string(text)})

	require.NoError(t, err)
	assert.Equal(t, exclusiveQueueName, queue, "only a gate is held; a merge is on that queue while it waits for its run")
}

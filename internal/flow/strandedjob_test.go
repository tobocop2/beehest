package flow

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// stuckGate is a gate on a build host whose job of project-one never ends: the host gives no final state after a cancel.
type stuckGate struct {
	cleanTree

	mu      sync.Mutex
	starts  []string
	started chan string
	cut     chan struct{}
}

func newStuckGate() *stuckGate {
	return &stuckGate{started: make(chan string, 8), cut: make(chan struct{}, 8)}
}

func (*stuckGate) Key(_ context.Context, project, item, _, _, _ string) (GateKey, error) {
	return GateKey{ID: project + "/" + item}, nil
}

func (*stuckGate) Submit(_ context.Context, project, item, _, _, _, _ string, _ model.Slot) (GateJob, error) {
	return GateJob{ID: project + "-" + item, Head: gatedHead}, nil
}

func (g *stuckGate) Run(ctx context.Context, project, _, _ string, _ GateJob) (GateResult, error) {
	g.mu.Lock()
	g.starts = append(g.starts, project)
	g.mu.Unlock()
	g.started <- project

	if project != "project-one" {
		return GateResult{Passed: true, Head: gatedHead, Steps: commandStep(true)}, nil
	}

	<-ctx.Done()
	g.cut <- struct{}{}

	return GateResult{}, host.ErrJobState
}

// ran lists the projects whose jobs started.
func (g *stuckGate) ran() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]string(nil), g.starts...)
}

// stopsAgain lists the stops that the engine sent again.
func (u *upHosts) stopsAgain() []string {
	u.mu.Lock()
	defer u.mu.Unlock()

	return append([]string(nil), u.proved...)
}

// cancelGateOf cancels the gate of the project and its host job.
func cancelGateOf(t *testing.T, engine *Engine, project string) {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(exclusiveName), dbos.WithFilterLoadInput(true))
	require.NoError(t, err)

	for _, row := range rows {
		if in, ok := gateInputOf(row.Input); ok && in.Project == project {
			require.NoError(t, dbos.CancelWorkflows(engine.ctx, []string{row.ID}, dbos.WithCancelChildren()))

			return
		}
	}

	t.Fatalf("no gate of %s", project)
}

// stranded is an engine whose canceled gate of project-one left a job on the host box that gave no end.
func stranded(t *testing.T, proofs ...model.LostProof) (*harness, *upHosts, *stuckGate, *Engine) {
	t.Helper()

	h := newHarness(t)
	hosts := &upHosts{started: true, proofs: proofs}
	h.hosts = hosts
	h.slots = func(string, string, string) (SlotGrant, error) {
		return SlotGrant{Host: "box", Count: 1, WholeHost: true}, nil
	}
	gate := newStuckGate()
	engine, _ := lostEngine(t, h, gate)

	first := queueHostGate(engine, "project-one", "1", "A", "box")
	require.Equal(t, "project-one", receive(t, gate.started))
	cancelGateOf(t, engine, "project-one")
	h.tick(t)
	receive(t, gate.cut)
	require.Error(t, receive(t, first).err)

	return h, hosts, gate, engine
}

// noAnswer is what an ssh host says about a job while the link to it is down.
func noAnswer() model.LostProof {
	return model.LostProof{Note: "job beehest-1: no stop answered. Stop it with `systemctl --user stop beehest-1`"}
}

func answered() model.LostProof { return model.LostProof{Kind: model.LostStopped} }

func requireHeld(t *testing.T, err error) {
	t.Helper()

	require.ErrorIs(t, err, host.ErrPlaceHeld)
	require.ErrorContains(t, err, "on box: the job of item 1 of project project-one: job beehest-1")
	require.ErrorContains(t, err, "systemctl --user stop")
}

func TestStranded_TheNextGateEndsWithTheNameOfTheJobWhileTheHostDoesNotAnswer(t *testing.T) {
	t.Parallel()

	_, _, gate, engine := stranded(t, noAnswer())

	requireHeld(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
	assert.Equal(t, []string{"project-one"}, gate.ran(), "no job starts beside the one whose end is not known")
}

func TestStranded_AnEngineThatStartsAgainStillRefusesTheNextGate(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	hosts := &upHosts{started: true, proofs: []model.LostProof{noAnswer()}}
	h.hosts = hosts
	gate := newStuckGate()
	engine, _ := lostEngine(t, h, gate)

	first := queueHostGate(engine, "project-one", "1", "A", "box")
	require.Equal(t, "project-one", receive(t, gate.started))
	cancelGateOf(t, engine, "project-one")
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, first).err)

	next, _ := lostEngine(t, h, gate)

	requireHeld(t, receive(t, queueHostGate(next, "project-two", "2", "A", "box")).err)
	assert.Equal(t, []string{"project-one"}, gate.ran())
}

func TestStranded_AHostThatAnswersAgainStopsTheJobOnceAndTakesTheNextGate(t *testing.T) {
	t.Parallel()

	_, hosts, gate, engine := stranded(t, noAnswer(), answered())

	requireHeld(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "3", "A", "box")).err)
	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "4", "A", "box")).err)

	assert.Equal(t, []string{"project-one", "project-two", "project-two"}, gate.ran())
	assert.Equal(t, []string{"box/project-one-1", "box/project-one-1"}, hosts.stopsAgain(), "a stop that the host answered is not sent again")
}

func TestStranded_TheSameGateIsRefusedUntilTheHostAnswersForItsOldJob(t *testing.T) {
	t.Parallel()

	_, hosts, gate, engine := stranded(t, noAnswer(), answered())

	requireHeld(t, receive(t, queueHostGate(engine, "project-one", "1", "B", "box")).err)
	assert.Equal(t, []string{"project-one"}, gate.ran(), "the gate does not start again beside its own old job")

	second := queueHostGate(engine, "project-one", "1", "C", "box")
	require.Equal(t, "project-one", receive(t, gate.started))
	assert.Len(t, hosts.stopsAgain(), 2)

	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, second).err)
}

func TestStranded_AnAnsweredStopCountsForItsOwnCancelOnly(t *testing.T) {
	t.Parallel()

	ended := time.UnixMilli(1_700_000_000_000)
	row := dbos.WorkflowStatus{ID: "gate-1", CompletedAt: ended}
	assert.False(t, stopAnswered(row))

	row.Attributes = map[string]any{stoppedAttribute: map[string]any{"run": "gate-1", "completed": ended.UnixMilli()}}
	assert.True(t, stopAnswered(row))

	row.CompletedAt = ended.Add(time.Second)
	assert.False(t, stopAnswered(row), "a run that was resumed and canceled again has a job of its own to stop")
}

func TestStranded_AJobOnAnotherHostClosesNoPlaceHere(t *testing.T) {
	t.Parallel()

	_, hosts, _, engine := stranded(t, noAnswer())

	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "other")).err)
	assert.Empty(t, hosts.stopsAgain())
}

func TestStranded_AStopThatFailsIsAnErrorThatNamesTheJob(t *testing.T) {
	t.Parallel()

	_, hosts, gate, engine := stranded(t)
	hosts.mu.Lock()
	hosts.proofErr = errors.New("no host block")
	hosts.mu.Unlock()

	err := receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err

	require.ErrorContains(t, err, "stop the canceled job project-one-1 on box: no host block")
	assert.Equal(t, []string{"project-one"}, gate.ran())
}

func TestStranded_AJobOfAProjectThatLeftTheConfigIsStoppedThroughTheProjectOfTheNextJob(t *testing.T) {
	t.Parallel()

	_, hosts, gate, engine := stranded(t, answered())
	hosts.mu.Lock()
	hosts.gone = "project-one"
	hosts.mu.Unlock()

	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
	assert.Equal(t, []string{"box/project-one-1"}, hosts.stopsAgain())
	assert.Equal(t, []string{"project-one", "project-two"}, gate.ran())
}

func TestStranded_AStoreThatFailsRefusesTheNextJob(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ breaks, repairs, want string }{
		"the list of the canceled jobs": {
			`ALTER TABLE workflow_status RENAME COLUMN queue_name TO queue_away`, `ALTER TABLE workflow_status RENAME COLUMN queue_away TO queue_name`,
			"read the canceled jobs of host:box",
		},
		"the steps of the canceled job": {
			`ALTER TABLE operation_outputs RENAME TO outputs_away`, `ALTER TABLE outputs_away RENAME TO operation_outputs`,
			"read the steps of",
		},
		"the mark of the answered stop": {
			`CREATE TRIGGER refuse_stop_mark BEFORE UPDATE OF attributes ON workflow_status WHEN json_extract(NEW.attributes, '$.job_stopped') IS NOT NULL BEGIN SELECT RAISE(ABORT, 'no stop mark'); END`,
			`DROP TRIGGER refuse_stop_mark`,
			"mark the stop of the canceled job of run",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _, _, engine := stranded(t, answered())
			execOnStore(t, h, c.breaks)

			err := engine.stopStranded(t.Context(), ExclusiveInput{HostKey: hostKeyPrefix + "box"})

			execOnStore(t, h, c.repairs)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func TestStranded_ACommandOnTheHostIsRefusedToo(t *testing.T) {
	t.Parallel()

	h, _, _, engine := stranded(t, noAnswer())
	jobs := &fakeHostJobs{}
	h.commands.jobs = jobs

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.ErrorContains(t, err, "on box: the job of item 1 of project project-one: job beehest-1")
	assert.Empty(t, jobs.submits)
}

// openJobs is a host job runner whose first wait ends only with its context or a release.
type openJobs struct {
	fakeHostJobs

	waiting chan struct{}
	release chan struct{}
	cut     chan error
}

func newOpenJobs() *openJobs {
	return &openJobs{waiting: make(chan struct{}, 8), release: make(chan struct{}), cut: make(chan error, 8)}
}

func (o *openJobs) Await(ctx context.Context, request CommandRequest, job model.JobID) (CommandOutput, error) {
	out, err := o.fakeHostJobs.Await(ctx, request, job)
	o.waiting <- struct{}{}

	select {
	case <-ctx.Done():
		o.cut <- context.Cause(ctx)

		return CommandOutput{}, context.Cause(ctx)
	case <-o.release:
		return out, err
	}
}

// waitingCommand is an engine whose run waits for the host job of its one command.
func waitingCommand(t *testing.T) (*harness, *upHosts, *openJobs, *Engine, *leaseClock, <-chan runOutcome) {
	t.Helper()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	hosts := &upHosts{started: true, proofs: []model.LostProof{answered()}}
	h.hosts = hosts
	jobs := newOpenJobs()
	h.commands.jobs = jobs
	engine, clk := lostEngine(t, h, newStuckGate())
	run := runInBackground2(engine, writeFlow(t, bodyFlow(hostCommand)))
	receive(t, jobs.waiting)

	return h, hosts, jobs, engine, clk, run
}

func TestStranded_ACancelEndsTheWaitOfACommandAndTheResumeWaitsForTheSameJob(t *testing.T) {
	t.Parallel()

	h, hosts, jobs, engine, _, run := waitingCommand(t)

	require.NoError(t, dbos.CancelWorkflows(engine.ctx, []string{testRun}, dbos.WithCancelChildren()))
	h.tick(t)
	require.Error(t, receive(t, run).err)
	require.ErrorIs(t, receive(t, jobs.cut), errWaitCut, "the cancel ends the wait and does not stop the job")

	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
	assert.Empty(t, hosts.stopsAgain(), "no one stops the job of a command: its lock on the host keeps its place")

	again := resumeRun(t, engine, h.client(t, testVersion))
	receive(t, jobs.waiting)
	close(jobs.release)

	_, err := resultOfHandle(t, engine.ctx, again)

	require.NoError(t, err)
	assert.Equal(t, []string{"x"}, jobs.submits, "the resume submits no second job")
	assert.Equal(t, []model.JobID{"job-1", "job-1"}, jobs.awaits, "the resume waits for the job that still runs")
}

func TestStranded_TheJobOfACommandKeepsItsPlaceAfterItsRunLostTheClaimAndTheResumeReadsItsEnd(t *testing.T) {
	t.Parallel()

	h, hosts, jobs, engine, _, run := waitingCommand(t)
	h.beats.fail(testOwner+testItem, "another engine holds the claim", nil)
	h.tick(t)
	require.ErrorIs(t, receive(t, run).err, errClaimLost)
	h.tick(t)

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(hostJobName), dbos.WithFilterStatus(dbos.WorkflowStatusPending))
	require.NoError(t, err)
	require.Len(t, rows, 1, "the job goes on, so its run still counts against the slots of the host")
	assert.Empty(t, jobs.cut, "the loss of the claim does not cut the wait")
	assert.Empty(t, hosts.stopsAgain())

	h.beats.fail("", "", nil)
	close(jobs.release)

	_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

	require.NoError(t, err)
	assert.Equal(t, []string{"x"}, jobs.submits, "the resume submits no second job")
	assert.Equal(t, []model.JobID{"job-1"}, jobs.awaits)
}

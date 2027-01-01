package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// afterTheLimit makes the engine of h read a time one hour ahead, which is after the stop limit of each cancel of the test.
func afterTheLimit(h *harness) {
	h.reading = func() time.Time { return time.Now().Add(time.Hour) }
}

// leaveJob cancels the gate of project-one on the host box. The host gives no end of its job, and proofs are its answers to the next stops.
func leaveJob(t *testing.T, h *harness, proofs ...model.LostProof) (*upHosts, *stuckGate, *Engine) {
	t.Helper()

	hosts := &upHosts{started: true, proofs: proofs}
	h.hosts = hosts
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	gate := newStuckGate()
	engine, _ := lostEngine(t, h, gate)

	first := queueHostGate(engine, "project-one", "1", "A", "box")
	require.Equal(t, "project-one", receive(t, gate.started))
	cancelGateOf(t, engine, "project-one")
	h.tick(t)
	receive(t, gate.cut)
	require.Error(t, receive(t, first).err)

	return hosts, gate, engine
}

// noAnswer is what an ssh host says about a job while the link to it is down.
func noAnswer() model.LostProof {
	return model.LostProof{Note: "job beehest-1: no stop answered, so it may still run (link down)"}
}

// unknownJob is what a scheduler says about a job that it holds no record of.
func unknownJob() model.LostProof {
	return model.LostProof{NoRecord: true, Note: "job beehest-1: the scheduler holds no record of the job yet"}
}

func answered() model.LostProof { return model.LostProof{Kind: model.LostStopped} }

func requireHeld(t *testing.T, err error) {
	t.Helper()

	require.ErrorIs(t, err, errProgramRuns)
	require.ErrorContains(t, err, "the canceled job of item 1 of project project-one on box is not known to have ended")
	require.ErrorContains(t, err, "job beehest-1: no stop answered")
	assert.Equal(t, 1, strings.Count(err.Error(), "may still run"), "the text says it one time: %s", err)
}

func TestLeftJob_TheNextGateEndsWithTheNameOfTheJobWhileTheHostDoesNotAnswer(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		afterTheLimit(h)
		_, gate, engine := leaveJob(t, h, noAnswer())

		requireHeld(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
		assert.Equal(t, []string{"project-one"}, gate.ran(), "no job starts beside the one whose end is not known")
	})
}

func TestLeftJob_AnEngineThatStartsAgainStillRefusesTheNextGate(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		afterTheLimit(h)
		h.hosts = &upHosts{started: true, proofs: []model.LostProof{noAnswer()}}
		gate := newStuckGate()
		engine, _ := lostEngine(t, h, gate)

		first := queueHostGate(engine, "project-one", "1", "A", "box")
		require.Equal(t, "project-one", receive(t, gate.started))
		cancelGateOf(t, engine, "project-one")
		require.NoError(t, engine.Shutdown(t.Context()))
		require.Error(t, receive(t, first).err)
		h.opts.Database = reopened(t, h.opts.Database)

		next, _ := lostEngine(t, h, gate)

		requireHeld(t, receive(t, queueHostGate(next, "project-two", "2", "A", "box")).err)
		assert.Equal(t, []string{"project-one"}, gate.ran())
	})
}

func TestLeftJob_AHostThatAnswersAgainStopsTheJobOnceAndTakesTheNextGate(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		afterTheLimit(h)
		hosts, gate, engine := leaveJob(t, h, noAnswer(), answered())

		requireHeld(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
		require.NoError(t, receive(t, queueHostGate(engine, "project-two", "3", "A", "box")).err)
		require.NoError(t, receive(t, queueHostGate(engine, "project-two", "4", "A", "box")).err)

		assert.Equal(t, []string{"project-one", "project-two", "project-two"}, gate.ran())
		assert.Equal(t, []string{"box/project-one-1", "box/project-one-1"}, hosts.stopsAgain(), "a stop that the host answered is not sent again")
	})
}

func TestLeftJob_TheNextGateWaitsForAJobThatStillEndsAfterItsCancel(t *testing.T) {
	t.Parallel()

	for name, first := range map[string]model.LostProof{
		"the scheduler reads it as running":   {Note: "job 7: Slurm reads the state running, so it may still run"},
		"the scheduler holds no record of it": unknownJob(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				hosts, gate, engine := leaveJob(t, h, first, first, answered())

				require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
				assert.Len(t, hosts.stopsAgain(), 3, "the gate asks again until the job ended")
				assert.Equal(t, []string{"project-one", "project-two"}, gate.ran())
			})
		})
	}
}

func TestLeftJob_AJobWithNoRecordAfterTheStopLimitHasEnded(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		afterTheLimit(h)
		hosts, gate, engine := leaveJob(t, h, unknownJob())

		require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err, "the scheduler dropped the record of the old job")
		require.NoError(t, receive(t, queueHostGate(engine, "project-two", "3", "A", "box")).err)
		assert.Equal(t, []string{"project-one", "project-two", "project-two"}, gate.ran())
		assert.Len(t, hosts.stopsAgain(), 1)
	})
}

func TestLeftJob_ACancelEndsTheWaitForTheOldJob(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		h.lostPoll = time.Hour
		hosts, gate, engine := leaveJob(t, h, noAnswer())

		next := queueHostGate(engine, "project-two", "2", "A", "box")
		waitOn(t, condition(func() bool { return hosts.proofReads() == 1 }))
		cancelGateOf(t, engine, "project-two")
		h.tick(t)

		require.Error(t, receive(t, next).err)
		assert.Equal(t, []string{"project-one"}, gate.ran())
	})
}

func TestLeftJob_AnAnsweredStopCountsForItsOwnCancelOnly(t *testing.T) {
	t.Parallel()

	ended := time.UnixMilli(1_700_000_000_000)
	row := dbos.WorkflowStatus{ID: "gate-1", CompletedAt: ended}
	assert.False(t, stopAnswered(row))

	row.Attributes = map[string]any{stoppedAttribute: map[string]any{"run": "gate-1", "completed": ended.UnixMilli()}}
	assert.True(t, stopAnswered(row))

	row.CompletedAt = ended.Add(time.Second)
	assert.False(t, stopAnswered(row), "a run that was resumed and canceled again has a job of its own to stop")
}

func TestLeftJob_AJobOnAnotherHostClosesNoPlaceHere(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	afterTheLimit(h)
	hosts, _, engine := leaveJob(t, h, noAnswer())

	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "other")).err)
	assert.Empty(t, hosts.stopsAgain())
}

func TestLeftJob_AHostThatRefusesTheIDOfTheOldJobTakesTheNextGate(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	afterTheLimit(h)
	hosts, gate, engine := leaveJob(t, h)
	hosts.mu.Lock()
	hosts.proofErr = errors.New("not a job id of this host")
	hosts.mu.Unlock()

	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
	assert.Equal(t, []string{"project-one", "project-two"}, gate.ran())
}

func TestLeftJob_ARefusedIDDoesNotEndTheStopOfTheNextJobOfTheSameRun(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		afterTheLimit(h)
		hosts, gate, engine := leaveJob(t, h, noAnswer())
		steps := libraryTable(h.opts.Database, "operation_outputs")

		for _, step := range []string{kindGate, gateJobName} {
			execOnStore(t, h, fmt.Sprintf("INSERT INTO %[1]s (workflow_uuid, function_id, function_name, output, serialization)"+
				" SELECT workflow_uuid, function_id + 100 + %[2]d, '%[3]s', output, serialization FROM %[1]s WHERE function_name = '%[4]s'", steps, len(step), step, gateJobName))
		}

		hosts.mu.Lock()
		hosts.proofErr = errors.New("not a job id of this host")
		hosts.afterProof = func() {
			hosts.mu.Lock()
			defer hosts.mu.Unlock()

			hosts.proofErr = nil
		}
		hosts.mu.Unlock()

		requireHeld(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
		assert.Equal(t, []string{"project-one"}, gate.ran(), "the second job of the run may still run")
		assert.Len(t, hosts.stopsAgain(), 2, "the host refused the id of the first job, and only a step that submits names a job")
	})
}

func TestLeftJob_AJobOfAProjectThatLeftTheConfigIsStoppedThroughTheProjectOfTheNextJob(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	afterTheLimit(h)
	hosts, gate, engine := leaveJob(t, h, answered())
	hosts.mu.Lock()
	hosts.gone = "project-one"
	hosts.mu.Unlock()

	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "2", "A", "box")).err)
	require.NoError(t, receive(t, queueHostGate(engine, "project-two", "3", "A", "box")).err)
	assert.Equal(t, []string{"box/project-one-1"}, hosts.stopsAgain(), "the first stop was answered")
	assert.Equal(t, []string{"project-one", "project-two", "project-two"}, gate.ran())
}

func TestLeftJob_AStoreThatFailsRefusesTheNextJob(t *testing.T) {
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
		"the mark of the end": {
			`CREATE TRIGGER refuse_stop_mark BEFORE UPDATE OF attributes ON workflow_status WHEN json_extract(NEW.attributes, '$.job_stopped') IS NOT NULL BEGIN SELECT RAISE(ABORT, 'no stop mark'); END`,
			`DROP TRIGGER refuse_stop_mark`,
			"mark the end of the canceled job of run",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			_, _, engine := leaveJob(t, h, answered())
			execOnStore(t, h, c.breaks)

			err := engine.stopLeftJobs(t.Context(), "", ExclusiveInput{HostKey: hostKeyPrefix + "box"})

			execOnStore(t, h, c.repairs)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func TestLeftJob_ACommandOnTheHostIsRefusedToo(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		afterTheLimit(h)
		_, _, engine := leaveJob(t, h, noAnswer())
		jobs := &fakeHostJobs{}
		h.commands.jobs = jobs

		_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

		require.ErrorContains(t, err, "the canceled job of item 1 of project project-one on box is not known to have ended")
		assert.Empty(t, jobs.submits)
	})
}

package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestNewPhase_AReadOfTheStoreThatFailsIsNamed(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, capFile(t, bodyFlow(agentCallText(""))), modeOff())
	require.ErrorContains(t, err, "refused")

	phases := phaseRows(t, engine, testRun)
	require.Len(t, phases, 1)

	failing := func(at int) *failingRead { return &failingRead{Context: engine.ctx, at: at} }

	_, err = (&Engine{ctx: failing(2)}).freePhaseID(phases[0].ID, PhaseInput{})
	require.ErrorContains(t, err, "read the phase "+phases[0].ID+"-again2: the store failed")

	_, _, err = (&Client{flow: failing(1)}).canceledPhaseStep(testRun)
	require.ErrorContains(t, err, "read the steps of "+testRun)

	_, _, err = (&Client{flow: failing(2)}).canceledPhaseStep(testRun)
	require.ErrorContains(t, err, "read workflow "+phases[0].ID)

	err = (&Client{flow: failing(1)}).rewindOnQueue(testRun, "", 0)
	require.ErrorContains(t, err, "read workflow "+testRun)

	counted := &failingRead{Context: engine.ctx}
	_, err = (&Client{flow: counted}).leaseCut(testRun)
	require.NoError(t, err)

	err = (&Client{flow: failing(counted.seen + 1)}).resumeCanceled(testRun, "")
	require.ErrorContains(t, err, "the store failed")
}

func TestNewPhase_AFinishedPhaseAnswersTheSameAskOnly(t *testing.T) {
	t.Parallel()

	asked := PhaseInput{Call: "agent:a#2", Model: "m", Outputs: []string{"verdict"}, Place: placeAt("a", 1)}

	for name, c := range map[string]struct {
		change func(*PhaseInput)
		status dbos.WorkflowStatusType
		other  bool
	}{
		"the same ask": {func(*PhaseInput) {}, dbos.WorkflowStatusSuccess, false},
		"the same ask with another number": {func(in *PhaseInput) {
			in.Prompt = strings.ReplaceAll(in.Prompt, model.SafeName(in.Call), model.SafeName("agent:a#1"))
			in.Call = "agent:a#1"
		}, dbos.WorkflowStatusSuccess, false},
		"another place":                 {func(in *PhaseInput) { in.Place.Nth = 2 }, dbos.WorkflowStatusSuccess, true},
		"no place":                      {func(in *PhaseInput) { in.Place = callPlace{} }, dbos.WorkflowStatusSuccess, true},
		"another prompt":                {func(in *PhaseInput) { in.Prompt = "Do more." }, dbos.WorkflowStatusSuccess, true},
		"another model":                 {func(in *PhaseInput) { in.Model = "m2" }, dbos.WorkflowStatusSuccess, true},
		"another session":               {func(in *PhaseInput) { in.Resume = "sess-1" }, dbos.WorkflowStatusSuccess, true},
		"other data":                    {func(in *PhaseInput) { in.Data = `{"a":1}` }, dbos.WorkflowStatusSuccess, true},
		"another start commit":          {func(in *PhaseInput) { in.At = "abc" }, dbos.WorkflowStatusSuccess, true},
		"other outputs":                 {func(in *PhaseInput) { in.Outputs = []string{"other"} }, dbos.WorkflowStatusSuccess, true},
		"no edits":                      {func(in *PhaseInput) { in.NoEdits = true }, dbos.WorkflowStatusSuccess, true},
		"another prompt, still running": {func(in *PhaseInput) { in.Prompt = "Do more." }, dbos.WorkflowStatusPending, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			was := asked
			was.Prompt = "Write to " + model.SafeName(was.Call) + "/verdict."
			now := was
			c.change(&was)

			text, err := json.Marshal(was)
			require.NoError(t, err)
			require.Equal(t, c.other, answersOther(dbos.WorkflowStatus{Status: c.status, Input: string(text)}, now))
		})
	}
}

func TestNewPhase_ACanceledRunGoesToTheQueueItIsGiven(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)
	engine := canceledAtTheAgent(t, rig, capFile(t, bodyFlow(agentCallText(""))))
	require.NoError(t, engine.Shutdown(t.Context()))

	client := rig.h.client(t, testVersion)
	require.NotEqual(t, itemsQueueOf(0), storedRun(t, client, testRun).QueueName)

	require.NoError(t, client.resumeCanceled(testRun, itemsQueueOf(0)))
	require.Equal(t, itemsQueueOf(0), storedRun(t, client, testRun).QueueName)
}

func TestNewPhase_ARunWhoseRecordsCannotBeReadProvesNoStopAtTheContextCap(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.engine(t)
	failing := &failingRead{Context: engine.ctx, at: 1}

	require.Empty(t, (&Engine{ctx: failing}).firstUnreported([]ledger.Unpriced{{Run: testRun, Name: "a"}}).why)
	require.Equal(t, 1, failing.seen, "the read ran")
}

func TestNewPhase_APhaseWhoseInputIsNotReadableIsNamed(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)
	_, err := dbos.Enqueue[any](client.flow, queueName, phaseName, "not a phase", dbos.WithEnqueueWorkflowID("phase-x"), dbos.WithEnqueueQueuePartitionKey(testLogin))
	require.NoError(t, err)

	records := []dbos.StepInfo{{StepName: phaseName, ChildWorkflowID: "phase-x"}}

	require.ErrorContains(t, showRunners(client.store(), records, nil), "read the input of phase-x")
}

func TestNewPhase_AnEngineThatStopsBeforeThePhaseStartsLeavesTheRunOpen(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	holdClaim(engine, "", claimHold{renewed: time.Now()})

	_, err = engine.queuePhase(engine.ctx, PhaseInput{Item: testItem, Project: testProject, Login: testLogin})
	require.ErrorContains(t, err, "queue the agent step of item 12")
	require.NotErrorIs(t, err, context.Canceled)

	require.NoError(t, engine.Shutdown(t.Context()))
	holdClaim(engine, "", claimHold{renewed: time.Now()})

	_, err = engine.queuePhase(engine.ctx, PhaseInput{Item: testItem, Project: testProject, Login: testLogin})
	require.ErrorIs(t, err, context.Canceled, "the library records a run as failed for any other error")
}

// stoppedAtTheAgent holds, by the end of its run, a maker of a run that ended at its agent call and whose engine stopped.
var stoppedAtTheAgent = map[string]func(*testing.T, *agentRig) *Client{
	"canceled": func(t *testing.T, rig *agentRig) *Client {
		t.Helper()
		rig.reply("", exited)
		require.NoError(t, canceledAtTheAgent(t, rig, capFile(t, bodyFlow(agentCallText("")))).Shutdown(t.Context()))

		return rig.h.client(t, testVersion)
	},
	"failed": func(t *testing.T, rig *agentRig) *Client {
		t.Helper()
		inTurn(rig.h, notStarted, exited)

		engine := rig.h.engine(t)
		_, err := engine.RunFile(testItem, testProject, capFile(t, bodyFlow(agentCallText(""))), modeOff())
		require.ErrorContains(t, err, "refused")
		require.NoError(t, engine.Shutdown(t.Context()))

		return rig.h.client(t, testVersion)
	},
}

func TestNewPhase_AResumeRunsItsRewindAgainWhenAnotherWriteOfTheRunUndidIt(t *testing.T) {
	t.Parallel()

	for name, stopped := range stoppedAtTheAgent {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			client := stopped(t, rig)
			before := storedRun(t, client, testRun).Status
			spy := spyOn(t, client)

			spy.conflicts = rewindTries
			err := client.Resume(testItem)
			require.ErrorContains(t, err, "another process keeps writing the run "+testRun)
			require.ErrorContains(t, err, "40001")
			require.Equal(t, rewindTries, spy.rewinds)
			require.Equal(t, before, storedRun(t, client, testRun).Status)

			spy.conflicts = rewindTries - 1
			require.NoError(t, client.Resume(testItem))
			require.Equal(t, 2*rewindTries, spy.rewinds)
			require.Equal(t, dbos.WorkflowStatusEnqueued, storedRun(t, client, testRun).Status)

			engine := rig.h.engine(t)
			last := acc933Last(t, engine, run.terminal)
			require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			require.Len(t, rig.h.agents.seen(), 2, "one resume starts one agent, however often its rewind ran")
			require.Len(t, phaseStates(t, engine), 2)
		})
	}
}

// endRun writes the end of the test run as another process does: the status, at a later completion time.
func endRun(t *testing.T, client *Client, status dbos.WorkflowStatusType) {
	t.Helper()

	db, err := client.places.handle(t.Context())
	require.NoError(t, err)

	_, err = db.ExecContext(t.Context(), fmt.Sprintf("UPDATE %s SET status = '%s', completed_at = completed_at + 1 WHERE workflow_uuid = '%s'", workflowTable(client.database), status, testRun))
	require.NoError(t, err)
}

func TestNewPhase_AResumeDoesNotRewindARunThatAnotherProcessChanged(t *testing.T) {
	t.Parallel()

	// Each write goes to the store under the spy, so the spy counts only the rewinds of the resume.
	for name, c := range map[string]struct {
		from  string
		write func(*testing.T, *Client)
		state RunState
	}{
		"a canceled run that it resumed":       {"canceled", resumeOnce, runQueued},
		"a failed run that it resumed":         {"failed", resumeOnce, runQueued},
		"a canceled run that it finished":      {"canceled", func(t *testing.T, c *Client) { t.Helper(); endRun(t, c, dbos.WorkflowStatusSuccess) }, runDone},
		"a failed run that it finished":        {"failed", func(t *testing.T, c *Client) { t.Helper(); endRun(t, c, dbos.WorkflowStatusSuccess) }, runDone},
		"a failed run that failed again":       {"failed", func(t *testing.T, c *Client) { t.Helper(); endRun(t, c, dbos.WorkflowStatusError) }, runFailed},
		"a canceled run that it cancels again": {"canceled", func(t *testing.T, c *Client) { t.Helper(); endRun(t, c, dbos.WorkflowStatusCancelled) }, runCancelled},
		"a failed run that it closed":          {"failed", closeRun, runCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			client := stoppedAtTheAgent[c.from](t, rig)
			other := rig.h.client(t, testVersion)
			spy := spyOn(t, client)

			var written dbos.WorkflowStatus

			spy.conflicts = 1
			spy.onConflict = func() {
				c.write(t, other)
				written = storedRun(t, other, testRun)
			}

			err := client.Resume(testItem)
			require.ErrorIs(t, err, ErrWrongState)
			require.ErrorContains(t, err, "another process changed "+testRun+" during the resume, and it is now "+string(c.state))
			require.Equal(t, 1, spy.rewinds)

			now := storedRun(t, other, testRun)
			require.Equal(t, written.Status, now.Status)
			require.Equal(t, written.UpdatedAt, now.UpdatedAt, "the resume leaves what the other process wrote")
		})
	}
}

// Two resumes of one run at the same moment: one works, and the other one says what happened. The message of the library tells the person to cancel the run.
func TestNewPhase_AResumeThatComesSecondNamesTheOtherProcess(t *testing.T) {
	t.Parallel()

	for name, resume := range map[string]func(*testing.T, *Client, *Client, *moveSpy) error{
		"the other resume comes before the rewind": func(t *testing.T, client, other *Client, spy *moveSpy) error {
			t.Helper()

			spy.onRewind = func() { resumeOnce(t, other) }

			return client.Resume(testItem)
		},
		"the other resume comes before the read of the run": func(t *testing.T, client, other *Client, _ *moveSpy) error {
			t.Helper()
			resumeOnce(t, other)

			return client.rewindRow(storedRun(t, other, testRun))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			client := stoppedAtTheAgent["failed"](t, rig)
			spy := spyOn(t, client)

			err := resume(t, client, rig.h.client(t, testVersion), spy)
			require.ErrorIs(t, err, ErrWrongState)
			require.ErrorContains(t, err, "another process changed "+testRun+" during the resume, and it is now "+string(runQueued))
			require.NotContains(t, err.Error(), "cancel it first")
		})
	}
}

// resumeOnce puts the test run back to work as the resume of another process does, without the locks that the resume of the test holds.
func resumeOnce(t *testing.T, client *Client) {
	t.Helper()

	last, err := client.newest(testItem)
	require.NoError(t, err)
	require.NoError(t, client.reopenRun(last))
}

// closeRun writes the closed mark of the failed test run, as beehest cancel does.
func closeRun(t *testing.T, client *Client) {
	t.Helper()

	mark, err := closedMarkFor(storedRun(t, client, testRun))
	require.NoError(t, err)
	require.NoError(t, dbos.SetWorkflowAttributes(client.flow, testRun, map[string]any{closedAttribute: mark}))
}

func TestNewPhase_AResumeWhoseRewindWasUndoneStopsWhenItCannotGoOn(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		fail func(*moveSpy)
		want error
	}{
		"the context ended":   {func(s *moveSpy) { s.ended = context.Canceled }, context.Canceled},
		"the read failed":     {func(s *moveSpy) { s.listFailAt = s.listed + 1 }, errSpy},
		"another error comes": {func(s *moveSpy) { s.failRewind = true }, errSpy},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client := stoppedAtTheAgent["failed"](t, newAgentRig(t))
			spy := spyOn(t, client)
			spy.conflicts = 1
			spy.onConflict = func() { c.fail(spy) }

			require.ErrorIs(t, client.Resume(testItem), c.want)
			require.LessOrEqual(t, spy.rewinds, 2)
			require.Equal(t, dbos.WorkflowStatusError, storedRun(t, client, testRun).Status)
		})
	}
}

func TestNewPhase_AResumeOnPostgresGoesOnWhileAnotherConnectionWritesTheRun(t *testing.T) {
	t.Parallel()

	for name, stopped := range stoppedAtTheAgent {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.h.opts.Database = storetest.NewPostgres(t)
			rig.h.fresh(t)
			client := stopped(t, rig)

			pool, err := sameDatabase(t, rig.h.opts.Database).Pool(t.Context())
			require.NoError(t, err)
			other, err := pool.Begin(t.Context())
			require.NoError(t, err)

			defer func() { _ = other.Rollback(context.WithoutCancel(t.Context())) }() //nolint:errcheck // the commit of the test ended it already, unless a wait failed

			// The note of the resume writes the run too, so the other write takes the row after the note, right before the rewind.
			written := make(chan error, 1)
			spyOn(t, client).onRewind = func() {
				_, err := other.Exec(t.Context(), `UPDATE dbos.workflow_status SET updated_at = updated_at + 1 WHERE workflow_uuid = $1`, testRun)
				written <- err
			}

			done := make(chan error, 1)
			go func() { done <- client.Resume(testItem) }()

			require.NoError(t, receive(t, written))
			waitOn(t, condition(func() bool {
				var waiting int

				err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%recovery_attempts = %'`).Scan(&waiting)

				return err == nil && waiting == 1
			}))
			require.NoError(t, other.Commit(t.Context()))

			require.NoError(t, receive(t, done))
			require.Equal(t, dbos.WorkflowStatusEnqueued, storedRun(t, client, testRun).Status)
		})
	}
}

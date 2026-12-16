package flow

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

// releasedLease runs a workflow that takes and frees a lease, and returns the engine, the id of the run and the id of its holder.
func releasedLease(t *testing.T) (*Engine, string, string) {
	t.Helper()

	engine := newHarness(t).engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("lease_take(lease = \"L\", name = \"t\")\nlease_release(lease = \"L\", name = \"t\")")), modeOff())
	require.NoError(t, err)

	return engine, runID(testItem, 1), leaseHolderID(runID(testItem, 1), "L", 1)
}

func failingView(engine *Engine, at int, empty bool) storeView {
	return viewOf(&failingRead{Context: engine.ctx, at: at, empty: empty}, engine.dir).withRegistry(engine.registry)
}

func TestLease_TheFreeMarkNamesTheHolderThatItFrees(t *testing.T) {
	t.Parallel()

	engine, owner, holder := releasedLease(t)

	freed, err := engine.store().leaseFreed(owner, holder)
	require.NoError(t, err)
	assert.True(t, freed, "the holder of the release reads its mark")

	freed, err = engine.store().leaseFreed(owner, leaseHolderID(owner, "L", 2))
	require.NoError(t, err)
	assert.False(t, freed, "the mark of another holder frees nothing")
}

func TestLease_ARunWithNoFreeMarkFreesNothing(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("now()")), modeOff())
	require.NoError(t, err)

	freed, err := engine.store().leaseFreed(runID(testItem, 1), "holder")
	require.NoError(t, err)
	assert.False(t, freed)
}

func TestLease_TheReadOfTheStepsOfTheOwnerReportsAFailedRead(t *testing.T) {
	t.Parallel()

	engine, owner, holder := releasedLease(t)

	// The first read lists the names of the steps and the second reads their outputs.
	for read := 1; read <= 2; read++ {
		_, err := failingView(engine, read, false).leaseFreed(owner, holder)
		require.ErrorContains(t, err, "read the steps of "+owner, "read %d", read)
	}
}

func TestLease_TheStateOfTheOwnerReportsAFailedReadAndAMissingRun(t *testing.T) {
	t.Parallel()

	engine, owner, holder := releasedLease(t)
	in := LeaseInput{Run: owner, Project: testProject, Lease: "L"}

	_, _, err := failingView(engine, 1, false).leaseState(in, holder)
	require.ErrorContains(t, err, "read the run "+owner)

	_, _, err = failingView(engine, 1, true).leaseState(in, holder)
	require.ErrorIs(t, err, errLeaseOwnerGone)

	_, _, err = failingView(engine, 2, false).leaseState(in, holder)
	require.ErrorContains(t, err, "read the steps of "+owner)

	freed, ended, err := engine.store().leaseState(in, holder)
	require.NoError(t, err)
	assert.True(t, freed)
	assert.True(t, ended, "the run of the release is done")
}

func TestLease_APollOfTheOwnerEndsTheHoldOnlyAfterTwoReadsOfAnEndedRun(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("now()")), modeOff())
	require.NoError(t, err)

	in := LeaseInput{Run: runID(testItem, 1), Project: testProject, Lease: "L"}

	_, done, ended, err := engine.store().pollLease(in, "holder", false)
	require.NoError(t, err)
	assert.False(t, done, "one read of an ended run does not end the hold")
	assert.True(t, ended)

	_, done, _, err = engine.store().pollLease(in, "holder", true)
	require.ErrorContains(t, err, "ended inside the lease section")
	assert.True(t, done)

	_, done, _, err = failingView(engine, 1, false).pollLease(in, "holder", false)
	require.Error(t, err)
	assert.True(t, done)
}

func TestLease_TheHolderEndsWhenTheContextIsDone(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("now()")), modeOff())
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = engine.holdLease(ctx, LeaseInput{Run: runID(testItem, 1), Project: testProject, Lease: "L"}, "holder")
	require.Error(t, err)
}

func TestLease_TheWaitForTheHolderReportsAFailedReadAndAMissingHolder(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)
	later := time.Now().Add(time.Hour)

	done, _, err := engine.holderGate(failingView(engine, 1, false), "none", later)
	require.ErrorContains(t, err, "read the holder none of the lease")
	assert.True(t, done)

	done, _, err = engine.holderGate(failingView(engine, 1, true), "none", later)
	require.ErrorIs(t, err, errNoRow)
	assert.True(t, done)
}

func TestLease_TheWaitForTheHolderReadsEachStateOfTheHolder(t *testing.T) {
	t.Parallel()

	engine, _, holder := releasedLease(t)

	// The holder ends within a poll of the release.
	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(holder))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusSuccess
	}))

	done, acquired, err := engine.holderGate(engine.store(), holder, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, done, "a holder that ended is no hold")
	assert.False(t, acquired)
}

func TestLease_ADropOfAHolderReportsAStoreThatRefusesTheCancel(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	require.ErrorContains(t, engine.dropHolder("none"), "cancel the holder none of the lease that timed out")
}

func TestLease_TheLeaseQueueIsRefusedByAStoreThatIsClosed(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	require.ErrorContains(t, engine.registerLeaseQueue(), "register the lease queue")
}

func TestLease_ARunRefusesALeaseNameOrATimeoutThatIsComputed(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"take name":       "lease_take(lease = \"a\" + \" b\")",
		"take timeout":    "lease_take(lease = \"L\", timeout = \"x\" + \"y\")",
		"take keyword":    "lease_take(lease = \"L\", **{\"bogus\": 1})",
		"release name":    "lease_release(lease = \"a\" + \" b\")",
		"release keyword": "lease_release(lease = \"L\", **{\"bogus\": 1})",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := walkBody(t, newHarness(t), body)
			require.Error(t, err)
		})
	}
}

func TestLease_ACallOutsideAWorkflowRunFailsAtItsFirstRecordedStep(t *testing.T) {
	t.Parallel()

	call := leaseCall{lease: "L", timeout: time.Minute}
	dry := newHarness(t).engineWith(t, func(e *Engine) { e.deps.Waits = &parkAnswers{answer: answerRerun} })

	take := &script{e: dry, ctx: dry.ctx, counts: map[string]int{}}
	_, err := take.takeLease(call)
	require.Error(t, err, "the result of a take is a recorded step")

	free := &script{e: dry, ctx: dry.ctx, counts: map[string]int{}, leases: map[string]string{"L": "h"}}
	_, err = free.freeLease(call, "h")
	require.Error(t, err, "the result of a release is a recorded step")

	live := newHarness(t).engine(t)
	wait := &script{e: live, ctx: live.ctx, counts: map[string]int{}}
	_, err = wait.waitForHolder("lease_take#1", "holder", time.Minute)
	require.Error(t, err, "the deadline of a take is a recorded step")

	release := &script{e: live, ctx: live.ctx, counts: map[string]int{}, leases: map[string]string{"L": "h"}}
	_, err = release.freeLease(call, "h")
	require.Error(t, err, "the mark of a release is a recorded step")
}

func TestLease_AReleaseWhoseMarkCannotBeRecordedReturnsTheError(t *testing.T) {
	t.Parallel()

	live := newHarness(t).engine(t)
	release := &script{e: live, ctx: live.ctx, counts: map[string]int{}, leases: map[string]string{"L": "h"}}

	_, err := release.leaseRelease(starlark.NewBuiltin(leaseReleaseKind, nil), nil, []starlark.Tuple{{starlark.String(leaseKeyword), starlark.String("L")}})
	require.ErrorContains(t, err, `lease_release of "L": record the free mark lease_release#1`+leaseFreeMark, "a release outside a workflow run cannot record its mark")
	assert.Contains(t, release.leases, "L", "a release that failed keeps the lease")
}

func TestLease_ATakeWithNoTimeoutWaitsThirtyMinutes(t *testing.T) {
	t.Parallel()

	start := time.Unix(1_000_000, 0)
	engine := newHarness(t).engineWith(t, func(e *Engine) { e.deps.Clock.Reading = func() time.Time { return start } })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("lease_take(lease = \"L\")\nlease_release(lease = \"L\")")), modeOff())
	require.NoError(t, err)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, runID(testItem, 1))
	require.NoError(t, err)

	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == "lease_take#1"+leaseDeadlineMark })
	require.GreaterOrEqual(t, at, 0, "a take with no name records lease_take#1/deadline")
	assert.Equal(t, strconv.FormatInt(start.Add(30*time.Minute).UnixMilli(), 10), fmt.Sprint(steps[at].Output))
}

func TestLease_AHolderThatTheStoreRefusesToQueueFailsTheTake(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	s := &script{e: engine, ctx: engine.ctx, counts: map[string]int{}}
	call := leaseCall{lease: "L", timeout: time.Minute}

	_, err = s.queueHolder(call)
	require.ErrorContains(t, err, `queue the lease "L"`)

	_, _, err = s.acquireLease(call)
	require.ErrorContains(t, err, `queue the lease "L"`)
}

func TestLease_AResumeReopensAHolderThatAnEndOfTheRunCanceled(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]dbos.WorkflowStatus{
		"a failed child":              {Status: dbos.WorkflowStatusError, Name: phaseName},
		"a canceled holder":           {Status: dbos.WorkflowStatusCancelled, Name: leaseHoldName},
		"an item run of a gather":     {Status: dbos.WorkflowStatusCancelled, Name: itemName, ID: "a"},
		"a holder that still runs":    {Status: dbos.WorkflowStatusPending, Name: leaseHoldName},
		"a canceled phase by hand":    {Status: dbos.WorkflowStatusCancelled, Name: phaseName},
		"a canceled item by hand":     {Status: dbos.WorkflowStatusCancelled, Name: itemName, ID: "b"},
		"a holder that was released":  {Status: dbos.WorkflowStatusSuccess, Name: leaseHoldName},
		"an item run that is waiting": {Status: dbos.WorkflowStatusEnqueued, Name: itemName, ID: "a"},
	} {
		want := name == "a failed child" || name == "a canceled holder" || name == "an item run of a gather"
		assert.Equal(t, want, reopensOnResume(row, map[string]bool{"a": true}, false), name)
	}

	assert.True(t, reopensOnResume(dbos.WorkflowStatus{Status: dbos.WorkflowStatusCancelled, Name: itemName, ID: "b"}, nil, true), "a move reopens every canceled item run")
}

func TestLease_ATakeThatTimedOutIsNotReopenedAndATakeThatWaitsIs(t *testing.T) {
	t.Parallel()

	marks := func(take string, acquired bool) []dbos.StepInfo {
		return []dbos.StepInfo{{StepName: take + leaseDeadlineMark, Output: "1"}, {StepName: take + leaseWaitMark, Output: acquired}}
	}

	for name, take := range map[string]string{"named": "lease_take:t#1", "unnamed": "lease_take#1"} {
		assert.True(t, leaseDropped(marks(take, false)), "%s: the wait recorded false", name)
		assert.False(t, leaseDropped(marks(take, true)), "%s: the wait recorded true", name)
		assert.False(t, leaseDropped(marks(take, false)[:1]), "%s: a take that waits has no wait step yet", name)
	}

	other := marks("lease_take#1", false)
	other[1].StepName = "lease_take#2" + leaseWaitMark
	assert.False(t, leaseDropped(other), "the wait of another take is no timeout of this one")

	assert.False(t, leaseDropped(marks("gather#1", false)), "the marks of another builtin are no timeout")
	assert.False(t, leaseDropped(append([]dbos.StepInfo{{StepName: "command#1"}}, marks("lease_take#1", false)...)), "the marks of a later take are no timeout of this step")
	assert.False(t, leaseDropped(nil), "a step at the end of the history has no take after it")
}

func TestLease_TheReadOfARunThatMayHaveLostItsLeaseReportsAFailedRead(t *testing.T) {
	t.Parallel()

	engine, owner, _ := releasedLease(t)

	cut, err := (&Client{flow: engine.ctx}).leaseCut(owner)
	require.NoError(t, err)
	assert.False(t, cut, "a released holder is a lease that the run does not need")

	_, err = (&Client{flow: &failingRead{Context: engine.ctx, at: 1}}).leaseCut(owner)
	require.ErrorContains(t, err, "read the steps of "+owner)

	_, err = (&Client{flow: &failingRead{Context: engine.ctx, at: 2}}).leaseCut(owner)
	require.Error(t, err)

	err = (&Client{flow: &failingRead{Context: engine.ctx, at: 1}}).resumeCanceled(owner, "")
	require.ErrorContains(t, err, "read the steps of "+owner, "a resume that cannot read the lease of the run does not resume it")
}

func TestLease_ACanceledItemRunGoesBackToTheItemsQueueOfItsDepth(t *testing.T) {
	t.Parallel()

	options, err := rewindQueue(dbos.WorkflowStatus{Name: itemName, Status: dbos.WorkflowStatusCancelled, Input: `{"depth":1}`})
	require.NoError(t, err)
	assert.Len(t, options, 1)

	_, err = rewindQueue(dbos.WorkflowStatus{Name: itemName, Status: dbos.WorkflowStatusCancelled, Input: `not json`})
	require.Error(t, err)

	options, err = rewindQueue(dbos.WorkflowStatus{Name: itemName, Status: dbos.WorkflowStatusError, Input: `{}`})
	require.NoError(t, err)
	assert.Empty(t, options, "an item run with no queue that did not cancel names none")
}

func TestLease_ADryRunTakesAndFreesTheLeaseWithNoHolder(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engineWith(t, func(e *Engine) { e.deps.Waits = &parkAnswers{answer: answerRerun} })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("lease_take(lease = \"L\", name = \"t\")\nlease_release(lease = \"L\", name = \"t\")")), modeOff())
	require.NoError(t, err)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, runID(testItem, 1))
	require.NoError(t, err)

	for _, step := range steps {
		assert.NotContains(t, step.StepName, leaseFreeMark, "a dry run writes no mark")
	}
}

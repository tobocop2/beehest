package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leasePins pins the sentences of the help texts of lease_take and lease_release that say what the calls refuse, how long a take waits and who can hold a lease.
func leasePins() []docPin {
	return []docPin{
		{"builtin lease_release", "A lease that the run does not hold is refused.", []string{"TestLease_ReleaseOfALeaseNotHeldIsRefused"}},
		{"keyword lease_take.lease", "Two runs of one project that name the same lease never hold it at once.", []string{"TestLease_SecondRunWaitsUntilRelease", "TestLease_OtherNameRunsInParallel"}},
		{"keyword lease_take.timeout", `how long the call waits for the lease, as a duration text such as "10m".`, []string{"TestLease_TimeoutGivesAcquiredFalse"}},
		{"keyword lease_take.timeout", "A call that waits this long returns acquired false.", []string{"TestLease_TimeoutGivesAcquiredFalse"}},
	}
}

// leaseRig holds the commands of the lease tests. The command hold blocks until the test frees its item, and the trace lists the order of the commands.
type leaseRig struct {
	mu      sync.Mutex
	trace   []string
	entered map[string]chan struct{}
	free    map[string]chan struct{}
	failed  map[string]bool
}

func newLeaseRig(items ...string) *leaseRig {
	r := &leaseRig{entered: map[string]chan struct{}{}, free: map[string]chan struct{}{}, failed: map[string]bool{}}
	for _, item := range items {
		r.entered[item] = make(chan struct{}, 8)
		r.free[item] = make(chan struct{})
	}

	return r
}

func (r *leaseRig) note(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.trace = append(r.trace, text)
}

func (r *leaseRig) events() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.trace)
}

// before is the hook of the fake commands: a hold command notes its start, waits for the test, and notes its end.
func (r *leaseRig) before(ctx context.Context, request CommandRequest) error {
	if len(request.Run) < 2 {
		return nil
	}

	item := request.Run[1]

	switch request.Run[0] {
	case "lost":
		r.note("lost:" + item)
	case "hold", "boom":
		r.note("in:" + item)
		r.entered[item] <- struct{}{}

		r.mu.Lock()
		first := request.Run[0] == "boom" && !r.failed[item]
		r.failed[item] = true
		r.mu.Unlock()

		if first {
			return fmt.Errorf("the command of %s fails once", item)
		}

		select {
		case <-r.free[item]:
		case <-ctx.Done():
			return ctx.Err()
		}

		r.note("out:" + item)
	}

	return nil
}

// start runs the workflow text for the item in the background. The fake tracker gives every item the same id, so the text names the item itself.
func (r *leaseRig) start(t *testing.T, _ *harness, engine *Engine, item, project, text string) <-chan runOutcome {
	t.Helper()

	return startFile(engine, item, project, writeFlow(t, strings.ReplaceAll(text, "item.id", fmt.Sprintf("%q", item))))
}

func leaseFlow(lease, timeout, middle string) string {
	return fmt.Sprintf(`def main(item):
    got = lease_take(lease = %q, timeout = %q, name = "t")
    if not got.acquired:
        command(name = "lost", run = ["lost", item.id])
        return
    %s
    lease_release(lease = %q, name = "t")
`, lease, timeout, middle, lease)
}

const leaseHoldCommand = `command(name = "hold", run = ["hold", item.id])`

func leaseEngine(t *testing.T, r *leaseRig) (*harness, *Engine) {
	t.Helper()

	h := newHarness(t)
	h.commands.before = r.before

	return h, h.engine(t)
}

func (r *leaseRig) inOrder(first, second string) bool {
	events := r.events()
	out := slices.Index(events, "out:"+first)
	in := slices.Index(events, "in:"+second)

	return out >= 0 && in > out
}

func TestLease_SecondRunWaitsUntilRelease(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)
	flow := leaseFlow("L", "30m", leaseHoldCommand)

	first := r.start(t, h, engine, "1", testProject, flow)
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, flow)

	require.Never(t, func() bool { return len(r.entered["2"]) > 0 }, 3*storePoll, 100*time.Millisecond, "the second run entered the section while the first held the lease")

	close(r.free["1"])
	receive(t, r.entered["2"])
	close(r.free["2"])

	require.NoError(t, receive(t, first).err)
	require.NoError(t, receive(t, second).err)
	assert.True(t, r.inOrder("1", "2"), "the sections overlap: %v", r.events())
}

func TestLease_TimeoutGivesAcquiredFalse(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)

	first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, leaseFlow("L", "1s", leaseHoldCommand))
	outcome := receive(t, second)

	require.NoError(t, outcome.err, "a timed out take fails nothing")
	assert.Contains(t, r.events(), "lost:2")
	assert.NotContains(t, r.events(), "in:2")

	close(r.free["1"])
	require.NoError(t, receive(t, first).err)
}

func TestLease_FreedWhenRunFails(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)

	first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", `command(name = "hold", run = ["boom", item.id])`))
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["2"])
	close(r.free["2"])

	require.Error(t, receive(t, first).err)
	require.NoError(t, receive(t, second).err)
}

func TestLease_FreedWhenRunCanceled(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)
	client := h.client(t, testVersion)

	r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, leaseFlow("L", "30m", leaseHoldCommand))

	require.NoError(t, client.Cancel("1"))
	receive(t, r.entered["2"])
	close(r.free["2"])

	require.NoError(t, receive(t, second).err)
}

// A run that dies outside the engine reads as ended in the store, as a process that died does. The test cancels the row of the run with the library and not with the client.
func TestLease_FreedWhenProcessDies(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)

	r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, leaseFlow("L", "30m", leaseHoldCommand))

	require.NoError(t, dbos.CancelWorkflows(engine.ctx, []string{runID("1", 1)}))
	receive(t, r.entered["2"])
	close(r.free["2"])

	require.NoError(t, receive(t, second).err)
}

func TestLease_KeptOnResumeOfOpenRun(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)
	client := h.client(t, testVersion)

	first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	r.start(t, h, engine, "2", testProject, leaseFlow("L", "30m", leaseHoldCommand))

	// A resume of an open run is refused or changes nothing, and the lease stays with the run.
	t.Logf("resume of the open run: %v", client.Resume("1"))
	require.Never(t, func() bool { return len(r.entered["2"]) > 0 }, 3*storePoll, 100*time.Millisecond, "the lease moved while the first run held it")

	close(r.free["1"])
	require.NoError(t, receive(t, first).err)
	receive(t, r.entered["2"])
	close(r.free["2"])
}

func TestLease_TakenAgainOnResumeOfFailedRun(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1")
	h, engine := leaseEngine(t, r)
	client := h.client(t, testVersion)

	first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", `command(name = "hold", run = ["boom", item.id])`))
	receive(t, r.entered["1"])
	require.Error(t, receive(t, first).err)

	holder := leaseHolderID(runID("1", 1), "L", 1)
	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(holder))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusError
	}))

	require.NoError(t, client.Resume("1"))
	receive(t, r.entered["1"])

	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(holder))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusPending
	}))

	close(r.free["1"])
}

// A cancel ends the run and then its holder. A resume of the canceled run goes back to the take and holds the lease again before the next step.
func TestLease_TakenAgainOnResumeOfCanceledRun(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1")
	h, engine := leaseEngine(t, r)
	client := h.client(t, testVersion)

	r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	holder := leaseHolderID(runID("1", 1), "L", 1)

	require.NoError(t, client.Cancel("1"))
	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(holder))

		return err == nil && len(rows) == 1 && rows[0].Status != dbos.WorkflowStatusPending
	}))

	require.NoError(t, client.Resume("1"))
	receive(t, r.entered["1"])

	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(holder))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusPending
	}))

	close(r.free["1"])
}

func TestLease_TimedOutTakeNotReopenedOnResume(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)

	first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, leaseFlow("L", "1s", leaseHoldCommand))
	require.NoError(t, receive(t, second).err)

	close(r.free["1"])
	require.NoError(t, receive(t, first).err)

	rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(leaseHolderID(runID("2", 1), "L", 1)))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, dbos.WorkflowStatusCancelled, rows[0].Status, "the holder of a timed out take stays canceled")
}

func TestLease_GateAndMergeInsideSectionDoNotDeadlock(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1")
	h, engine := leaseEngine(t, r)

	text := leaseFlow("L", "30m", "gate(name = \"check\")\n    "+leaseHoldCommand)
	run := r.start(t, h, engine, "1", testProject, text)

	receive(t, r.entered["1"])
	close(r.free["1"])

	require.NoError(t, receive(t, run).err)
}

func TestLease_OtherNameRunsInParallel(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)

	r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, leaseFlow("M", "30m", leaseHoldCommand))
	receive(t, r.entered["2"])

	close(r.free["1"])
	close(r.free["2"])

	require.NoError(t, receive(t, second).err)
}

func TestLease_OtherProjectNotBlocked(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)
	flow := leaseFlow("L", "30m", leaseHoldCommand)

	r.start(t, h, engine, "1", testProject, flow)
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", "other", flow)
	receive(t, r.entered["2"])

	close(r.free["1"])
	close(r.free["2"])

	require.NoError(t, receive(t, second).err)
}

func TestLease_SameRunTakeTwiceRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := walkBody(t, h, "lease_take(lease = \"L\", name = \"a\")\nlease_take(lease = \"L\", name = \"b\")")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "already holds the lease")
}

func TestLease_ACancelEndsTheWaitOfATake(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, engine := leaseEngine(t, r)
	client := h.client(t, testVersion)
	flow := leaseFlow("L", "30m", leaseHoldCommand)

	first := r.start(t, h, engine, "1", testProject, flow)
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, flow)

	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(leaseHolderID(runID("2", 1), "L", 1)))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusEnqueued
	}))

	require.NoError(t, client.Cancel("2"))
	receive(t, second)

	assert.NotContains(t, r.events(), "in:2", "a canceled take never enters the section")

	close(r.free["1"])
	require.NoError(t, receive(t, first).err)
}

func TestLease_AStopOfTheEngineEndsTheHolder(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h := newHarness(t)
	h.commands.before = r.before

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	flow := leaseFlow("L", "30m", leaseHoldCommand)
	first := r.start(t, h, engine, "1", testProject, flow)
	receive(t, r.entered["1"])

	second := r.start(t, h, engine, "2", testProject, flow)

	waitOn(t, condition(func() bool {
		rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(leaseHolderID(runID("2", 1), "L", 1)))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusEnqueued
	}))

	require.NoError(t, engine.Shutdown())
	receive(t, first)
	receive(t, second)
}

func TestLease_ReleaseOfALeaseNotHeldIsRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := walkBody(t, h, "lease_release(lease = \"L\")")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not hold the lease")
}

func TestLease_ReleaseIsARecordedStep(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("lease_take(lease = \"L\", name = \"t\")\nlease_release(lease = \"L\", name = \"t\")")), modeOff())
	require.NoError(t, err)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, runID(testItem, 1))
	require.NoError(t, err)

	var names []string

	for _, step := range steps {
		names = append(names, step.StepName)
	}

	assert.Contains(t, names, "lease_take:t#1/deadline")
	assert.Contains(t, names, "lease_take:t#1/wait")
	assert.Contains(t, names, "lease_release:t#1/free")

	free := slices.IndexFunc(steps, isFreeMark)
	require.GreaterOrEqual(t, free, 0)
	assert.True(t, strings.HasSuffix(fmt.Sprint(steps[free].Output), leaseHolderID(runID(testItem, 1), "L", 1)+`"`) || strings.Contains(fmt.Sprint(steps[free].Output), "/lease/L/1"))
}

func TestLease_RewindTargetReadsTheInputOfTheHolder(t *testing.T) {
	t.Parallel()

	queue, partition, err := leaseRewindTarget(dbos.WorkflowStatus{ID: "h", Input: `{"run":"r","project":"p","lease":"L"}`})
	require.NoError(t, err)
	assert.Equal(t, leaseQueueName, queue)
	assert.Equal(t, "p/L", partition)

	_, _, err = leaseRewindTarget(dbos.WorkflowStatus{ID: "h", Input: "not json"})
	require.Error(t, err)
}

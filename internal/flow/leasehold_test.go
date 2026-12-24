package flow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"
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

// A cancel of the row of the run alone, with the library and not with the client, leaves the holder running. The holder reads the run as ended and frees the lease.
func TestLease_FreedWhenOnlyTheRowOfTheRunIsCanceled(t *testing.T) {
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

// timedOutTakeFlow takes the lease L with a timeout of one second, with the step name label or none, and then runs the command program whatever the take returned.
func timedOutTakeFlow(label, program string) string {
	name := ""
	if label != "" {
		name = fmt.Sprintf(", name = %q", label)
	}

	return fmt.Sprintf(`def main(item):
    got = lease_take(lease = "L", timeout = "1s"%s)
    command(name = "hold", run = [%q, item.id])
`, name, program)
}

// timedOutTakeLabels are the step names of the take of the tests of a take that timed out: one with a name and one with none.
func timedOutTakeLabels() map[string]string {
	return map[string]string{"named": "t", "unnamed": ""}
}

// holderStatus reads the state of the holder of the first take of the lease L by the first run of the item.
func holderStatus(t *testing.T, engine *Engine, item string) dbos.WorkflowStatusType {
	t.Helper()

	rows, err := engine.store().Exact(dbos.WithFilterWorkflowIDs(leaseHolderID(runID(item, 1), "L", 1)))
	require.NoError(t, err)
	require.Len(t, rows, 1)

	return rows[0].Status
}

// deadlineOf reads the recorded deadline of the first take of the first run of the item.
func deadlineOf(t *testing.T, engine *Engine, item string) string {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, runID(item, 1))
	require.NoError(t, err)

	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return strings.HasSuffix(step.StepName, leaseDeadlineMark) })
	require.GreaterOrEqual(t, at, 0)

	return fmt.Sprint(steps[at].Output)
}

// Run 1 holds L. The take of run 2 times out, run 2 enters its section and is canceled. The resume of run 2 resumes it where it stopped: the run lost no lease,
// and the holder that the take canceled at its timeout stays canceled.
func TestLease_AResumeOfACanceledRunLeavesTheHolderOfATakeThatTimedOut(t *testing.T) {
	t.Parallel()

	for name, label := range timedOutTakeLabels() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLeaseRig("1", "2")
			h, engine := leaseEngine(t, r)
			client := h.client(t, testVersion)

			first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
			receive(t, r.entered["1"])

			r.start(t, h, engine, "2", testProject, timedOutTakeFlow(label, "hold"))
			receive(t, r.entered["2"])
			require.Equal(t, dbos.WorkflowStatusCancelled, holderStatus(t, engine, "2"), "the take canceled its holder at the timeout")

			close(r.free["1"])
			require.NoError(t, receive(t, first).err)

			require.NoError(t, client.Cancel("2"))
			waitOn(t, condition(func() bool {
				row, err := client.row(runID("2", 1))

				return err == nil && row.Status == dbos.WorkflowStatusCancelled
			}))

			cut, err := client.leaseCut(runID("2", 1))
			require.NoError(t, err)
			assert.False(t, cut, "a run whose take timed out lost no lease")

			require.NoError(t, client.Resume("2"))
			receive(t, r.entered["2"])
			assert.Equal(t, dbos.WorkflowStatusCancelled, holderStatus(t, engine, "2"), "the resume leaves the holder of the take that timed out")

			close(r.free["2"])
		})
	}
}

// Run 1 holds L. The take of run 2 times out and its next command fails once. The resume of run 2 goes back to the failed command, not to the take:
// the take keeps its recorded deadline, and the holder that the take canceled at its timeout stays canceled.
func TestLease_AResumeOfAFailedRunLeavesTheHolderOfATakeThatTimedOut(t *testing.T) {
	t.Parallel()

	for name, label := range timedOutTakeLabels() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLeaseRig("1", "2")
			h, engine := leaseEngine(t, r)
			client := h.client(t, testVersion)

			first := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
			receive(t, r.entered["1"])

			second := r.start(t, h, engine, "2", testProject, timedOutTakeFlow(label, "boom"))
			receive(t, r.entered["2"])
			require.Error(t, receive(t, second).err)

			deadline := deadlineOf(t, engine, "2")

			require.NoError(t, client.Resume("2"))
			assert.Equal(t, dbos.WorkflowStatusCancelled, holderStatus(t, engine, "2"), "the resume leaves the holder of the take that timed out")

			receive(t, r.entered["2"])
			assert.Equal(t, deadline, deadlineOf(t, engine, "2"), "the resume does not take the lease again")

			close(r.free["2"])
			close(r.free["1"])
			require.NoError(t, receive(t, first).err)
		})
	}
}

// The design docs state the resume rule of a lease that the tests above and TestLease_TakenAgainOnResumeOfCanceledRun prove, and the delay of a free that
// TestLease_APollOfTheOwnerEndsTheHoldOnlyAfterTwoReadsOfAnEndedRun proves.
func TestLease_TheDesignDocsStateTheResumeRuleAndTheDelayOfAFree(t *testing.T) {
	t.Parallel()

	loopText, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "durable-loop.md"))
	require.NoError(t, err)

	filesText, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "workflow-files.md"))
	require.NoError(t, err)

	loop, files := string(loopText), string(filesText)

	assert.Contains(t, loop, "A resume never reopens the holder of a take that timed out.")
	assert.Contains(t, loop, "A resume of a canceled run does the same when the cancel ended the holder of a take that did not time out.")
	assert.Contains(t, files, "A resume of a canceled run does the same when the cancel ended the holder.")
	assert.Contains(t, files, "A holder that was released, or that a take canceled at its timeout, is never reopened.")
	assert.Contains(t, files, "frees its lease at most two polls late.")
	assert.NotContains(t, files, "within one poll")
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

	require.NoError(t, engine.Shutdown(t.Context()))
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

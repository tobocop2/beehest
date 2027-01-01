package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/review"
)

// refusedItem is the item of the round whose merge or command job the claim check refuses.
const refusedItem = "3"

// refusedResultPoll is the interval at which a run of a round reads the result of its child. A run reads once when it starts to wait, and then not
// again within the life of the test, so the round cancels the run of refusedItem before that run reads the refusal of its job.
const refusedResultPoll = time.Hour

// endedGates holds the forge read that a run makes after it queued a gate and before it waits for that gate, until the gate has ended.
// A run that waits for a gate at refusedResultPoll then finds its result at the first read.
type endedGates struct {
	forge
	rig *refusedRig
}

func (f endedGates) Pull(ctx context.Context, project, item string) (review.Standing, error) {
	if calledFrom("flow.(*Engine).stopSuperseded") {
		until(ctx, func() bool {
			rows, err := dbos.ListWorkflows(f.rig.engine.Load().ctx, dbos.WithFilterName(exclusiveName))

			return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusSuccess
		})
	}

	return f.forge.Pull(ctx, project, item)
}

// refusedRig is a workflow in which the claim of each run lapses before the job starts, so the claim check refuses the job.
// With no round the run of the test item makes the job and ends in error. In a round item 1 fails in its build first, then the claims lapse,
// and the round that lost its claim cancels the run of refusedItem, which made the job. That cancel comes before the run reads the refusal,
// or after it when readsFirst is set.
type refusedRig struct {
	t      *testing.T
	h      *harness
	deps   Deps
	clk    *leaseClock
	text   string
	round  bool
	merged func() []string
	engine atomic.Pointer[Engine]
	// refused is set when the store holds the refusal of the job and the round is over.
	refused atomic.Bool
	// readsFirst is set when the run of refusedItem reads the refusal before the round cancels it. read is set when it did.
	readsFirst bool
	read       atomic.Bool
	// runner is the id of the goroutine of the run of refusedItem. slept is set when that run slept in its wait for the result of the job.
	runner atomic.Value
	slept  atomic.Bool
}

// refusedKinds names, for each kind of job, the lines of the workflow that make it. The lines of a merge need the head of its pull request.
var refusedKinds = map[string]string{"a command with slots": slotJob, "a command with no slots": hostJob, "a merge": ""}

// refusedJob returns the merge or command job that the claim check refused, if the store holds one.
func refusedJob(engine *Engine) (string, bool) {
	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(exclusiveName, hostJobName), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	at := slices.IndexFunc(rows, func(row dbos.WorkflowStatus) bool {
		return waitsForItsRun(row) && strings.Contains(fmt.Sprint(row.Output), errClaimLost.Error())
	})

	if err != nil || at < 0 {
		return "", false
	}

	return rows[at].ID, true
}

// until waits until done reports true, for at most a minute or until ctx ends.
func until(ctx context.Context, done func() bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	for !done() && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
}

func newRefusedRig(t *testing.T, kind string, round bool) *refusedRig {
	t.Helper()

	batch := newBatchRig(t)
	rig := &refusedRig{t: t, h: batch.h, clk: &leaseClock{now: time.Unix(1_000_000, 0)}, round: round}
	rig.h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	batch.foldOf(refusedItem)
	pull := shipPull(t, batch.heads[refusedItem], map[string]any{"baseRefName": "main", "headRefName": refusedItem})
	world := &landWorld{shipWorld: &shipWorld{pull: pull}, repo: batch.repo}

	rig.deps = batch.deps()
	rig.deps.Batch = headIntents{repoHost: batch.host, heads: batch.heads}
	rig.deps.Merge = &forgeMerger{worlds: map[string]*landWorld{refusedItem: world}, lines: map[string][]string{}}
	rig.merged = func() []string { return world.writes }

	job, lapseAt := refusedKinds[kind], "build"
	if job == "" {
		lapseAt = "pre"
		// A gate of a pull request with a head makes the read that endedGates holds.
		rig.h.forge.heads = map[string]string{refusedItem: batch.heads[refusedItem]}
		job = `    g = gate(name = "g")
    command(name = "pre", run = ["pre"])
    merge(members = [struct(item = "` + refusedItem + `", head = "` + batch.heads[refusedItem] + `", closes = [])], base = "main", repo = "o/r", gate = g, own = {"logins": ["` + shipOwner + `"], "emails": ["` + shipMail + `"]}, name = "b")`
	}

	rig.text = "def main(item):\n    command(name = \"build\", run = [\"build\"])\n" + job + "\n"
	if round {
		rig.text = jobRound([]string{"1", refusedItem}, "", job)
	}

	rig.h.commands.before = rig.hook(lapseAt)

	return rig
}

// hook lets the claims lapse at the command lapseAt, keeps item 1 broken in its build, and keeps the command "hold" running until the job is refused.
func (r *refusedRig) hook(lapseAt string) func(context.Context, CommandRequest) error {
	var lapsed atomic.Bool

	breaks := brokenOnce([]string{"1"})

	return func(ctx context.Context, request CommandRequest) error {
		if request.Run[0] == lapseAt && (!r.round || request.Item == refusedItem) && !lapsed.Load() {
			r.runner.Store(goroutineID())
			r.lapse(ctx)
			lapsed.Store(true)
		}

		switch request.Run[0] {
		case "hold":
			until(ctx, r.mayCancel)
		case "build":
			return breaks(request)
		}

		return nil
	}
}

// mayCancel reports whether the round may go on to cancel the run of refusedItem.
func (r *refusedRig) mayCancel() bool {
	if r.refused.Load() {
		return true
	}

	if r.readsFirst {
		return r.read.Load()
	}

	_, found := refusedJob(r.engine.Load())

	return found
}

// holdTheRefusal returns the clock now, which holds the claim check of the job until the run of refusedItem sleeps in its wait for the result.
// The first read of that run then never finds the refusal.
func (r *refusedRig) holdTheRefusal(now func() time.Time) func() time.Time {
	return func() time.Time {
		if !r.slept.Load() && (calledFrom("flow.(*Engine).claimedCommand") || calledFrom("flow.(*Engine).claimedMerge")) {
			until(r.t.Context(), r.runSleeps)
			r.slept.Store(r.runSleeps())
		}

		return now()
	}
}

// runSleeps reports whether the run of refusedItem sleeps between two reads of a result.
func (r *refusedRig) runSleeps() bool {
	started := fmt.Sprintf(" in goroutine %v\n", r.runner.Load())

	return slices.ContainsFunc(strings.Split(string(goroutineStacks()), "\n\n"), func(stack string) bool {
		return holdsEvery(stack, []string{"time.Sleep(", ").AwaitWorkflowResult(", "flow.awaitResult[", started})
	})
}

// keepTheRunOpen holds the run of refusedItem in its release, which follows its read of the refusal, until the round canceled it.
func (r *refusedRig) keepTheRunOpen() {
	r.readsFirst = true

	var once sync.Once

	r.h.life.onRelease = func() {
		engine := r.engine.Load()
		if _, found := refusedJob(engine); !found {
			return
		}

		once.Do(func() {
			r.read.Store(true)
			until(r.t.Context(), func() bool {
				last, found, err := latestRun(viewOf(engine.ctx, engine.dir), refusedItem)

				return err == nil && found && stateOf(last.Status.Status) == runCancelled
			})
		})
	}
}

// recordedRefusal reports whether the run of refusedItem holds a step with the refusal of its job.
func (r *refusedRig) recordedRefusal(engine *Engine) bool {
	r.t.Helper()

	last, found, err := latestRun(viewOf(engine.ctx, engine.dir), refusedItem)
	require.NoError(r.t, err)
	require.True(r.t, found)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, last.Status.ID, dbos.WithStepsLoadOutput(true))
	require.NoError(r.t, err)

	return slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return strings.Contains(fmt.Sprint(step.Output), errClaimLost.Error()) })
}

// lapse ends the leases of all claims. In a round it first waits until the run of item 1 ended in error.
func (r *refusedRig) lapse(ctx context.Context) {
	if r.round {
		until(ctx, func() bool {
			engine := r.engine.Load()
			last, found, err := latestRun(viewOf(engine.ctx, engine.dir), "1")

			return err == nil && found && last.Status.Status == dbos.WorkflowStatusError
		})
	}

	r.clk.advance(trustLimit)
}

func (r *refusedRig) launch() *Engine {
	r.t.Helper()

	deps := r.deps
	r.clk.install(&deps.Clock)

	if r.round && !r.readsFirst && !r.refused.Load() {
		deps.Clock.Result = refusedResultPoll
		deps.Clock.Now = r.holdTheRefusal(deps.Clock.Now)
		deps.Forge = endedGates{forge: deps.Forge, rig: r}
	}

	engine, err := NewEngine(r.t.Context(), r.h.opts, deps)
	require.NoError(r.t, err)
	require.NoError(r.t, engine.Launch())
	r.engine.Store(engine)

	return engine
}

// refuse runs the workflow until it ended and the claim check refused the job, stops the engine and returns the id of the job.
func (r *refusedRig) refuse() string {
	r.t.Helper()

	engine := r.launch()
	// The call of RunFile reads the end of the run at the result interval, so the test reads the end from the store.
	runInBackground2(engine, writeFlow(r.t, r.text))
	acc933Last(r.t, engine, run.terminal)

	var id string

	waitOn(r.t, condition(func() bool {
		found := false
		id, found = refusedJob(engine)

		return found
	}))

	if r.round {
		waitOn(r.t, condition(func() bool { return childStatus(r.t, engine, refusedItem) == dbos.WorkflowStatusCancelled }))
		require.NotEqual(r.t, r.readsFirst, r.slept.Load(), "control: the claim check refused the job after the run slept in its wait, unless the test lets the run read first")
		require.Equal(r.t, r.readsFirst, r.recordedRefusal(engine), "control: the run of the job read the refusal before its cancel only when the test holds it open")
	}

	r.refused.Store(true)
	require.NoError(r.t, engine.Shutdown(r.t.Context()))
	require.Empty(r.t, r.merged(), "control: the merger wrote nothing")
	require.NotContains(r.t, r.h.commands.ran(), "job", "control: the command did not start")

	return id
}

// ends waits for the end of the run on a new engine and asserts that each item that makes the job does its work once: the test item,
// or in a round item 1 and refusedItem.
func (r *refusedRig) ends(kind string) {
	r.t.Helper()

	engine := r.launch()
	r.t.Cleanup(func() { require.NoError(r.t, engine.Shutdown(r.t.Context())) })

	last := acc933Last(r.t, engine, run.terminal)
	require.Equal(r.t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

	want := 1
	if r.round {
		want = 2
	}

	if kind == "a merge" {
		assert.Len(r.t, r.merged(), want, "each item asks the forge to merge once")

		return
	}

	assert.Len(r.t, slices.DeleteFunc(r.h.commands.ran(), func(call string) bool { return call != "job" }), want, "each item runs the command once")
}

func TestHostResult_AResumeParksARefusedJobForItsRun(t *testing.T) {
	t.Parallel()

	for kind := range refusedKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig := newRefusedRig(t, kind, false)
			id := rig.refuse()
			client := rig.h.client(t, testVersion)

			require.NoError(t, client.Resume(testItem))

			job, err := client.row(id)
			require.NoError(t, err)
			assert.Equal(t, dbos.WorkflowStatusCancelled, job.Status, "the job holds no place until its run reopens it")
			assert.Equal(t, heldQueueName, job.QueueName)

			rig.ends(kind)
		})
	}
}

func TestHostResult_ARoundThatLostEveryClaimEndsAfterOneResume(t *testing.T) {
	t.Parallel()

	for kind := range refusedKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig := newRefusedRig(t, kind, true)
			rig.refuse()

			require.NoError(t, rig.h.client(t, testVersion).Resume(testItem))

			rig.ends(kind)
		})
	}
}

func TestHostResult_AResumeAfterARunThatReadTheRefusalBeforeItsCancelEndsTheRound(t *testing.T) {
	t.Parallel()

	for kind := range refusedKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig := newRefusedRig(t, kind, true)
			rig.keepTheRunOpen()
			rig.refuse()

			require.NoError(t, rig.h.client(t, testVersion).Resume(testItem))

			rig.ends(kind)
		})
	}
}

func TestHostResult_AResumeFinishesAParkThatAnEarlierResumeLeftHalfDone(t *testing.T) {
	t.Parallel()

	const kind = "a command with slots"

	rig := newRefusedRig(t, kind, false)
	id := rig.refuse()
	client := rig.h.client(t, testVersion)

	// The first of the two writes of a park, with no second one: the job is queued where no engine takes it.
	require.NoError(t, client.reopen(id, dbos.WithRewindQueue(heldQueueName)))
	require.NoError(t, client.Resume(testItem))

	rig.ends(kind)
}

func TestHostResult_AResumeLeavesAJobThatWasCanceledByHandWhereItIs(t *testing.T) {
	t.Parallel()

	rig := newRefusedRig(t, "a command with slots", false)
	id := rig.refuse()
	client := rig.h.client(t, testVersion)

	require.NoError(t, client.reopen(id))
	require.NoError(t, dbos.CancelWorkflow(client.flow, id))

	before, err := client.row(id)
	require.NoError(t, err)

	reopens, err := client.reopenRow(before, nil)
	require.NoError(t, err)
	assert.False(t, reopens, "a job that was canceled by hand stays canceled")

	after, err := client.row(id)
	require.NoError(t, err)
	assert.Equal(t, dbos.WorkflowStatusCancelled, after.Status)
	assert.Equal(t, before.QueueName, after.QueueName, "the resume does not park it for its run")
}

func TestHostResult_AResumeOfARoundWithNoPlaceForARefusedJobEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxConcurrent = 2
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	var refused, blocking, freed atomic.Bool

	breaks := brokenOnce([]string{"21", "24"})
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		switch request.Run[0] {
		case "hold":
			until(ctx, refused.Load)
		case "build":
			if request.Item == "22" {
				until(ctx, blocking.Load)

				return nil
			}

			return breaks(request)
		case "job":
			if request.Item == "23" && !freed.Load() {
				blocking.Store(true)
				until(ctx, freed.Load)

				return ctx.Err()
			}
		}

		return nil
	}

	engine := h.engine(t)
	first := runInBackground2(engine, writeFlow(t, jobRound([]string{"21", "24", "23", "22"}, "", slotJob)))
	job := func() (dbos.WorkflowStatus, bool) {
		rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(hostJobName), dbos.WithFilterLoadOutput(true))
		require.NoError(t, err)

		at := slices.IndexFunc(rows, func(row dbos.WorkflowStatus) bool { return strings.HasPrefix(row.ID, runID("22", 1)) })
		if at < 0 {
			return dbos.WorkflowStatus{}, false
		}

		return rows[at], true
	}

	// The claim of item 22 is lost while its job waits behind the job of item 23. The run of 22 ends, then its job starts and the claim check refuses it.
	waitOn(t, condition(func() bool { row, ok := job(); return ok && row.Status == dbos.WorkflowStatusEnqueued }))
	loseClaim(engine, runID("22", 1), "a test lost the claim")
	waitOn(t, condition(func() bool { return childStatus(t, engine, "22") == dbos.WorkflowStatusError }))
	freed.Store(true)
	waitOn(t, condition(func() bool { row, ok := job(); return ok && row.Status == dbos.WorkflowStatusSuccess }))

	row, _ := job()
	require.Contains(t, fmt.Sprint(row.Output), errClaimLost.Error(), "control: the claim check refused the job of item 22")
	refused.Store(true)
	receive(t, first)

	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	assert.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
}

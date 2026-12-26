package flow

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// oneAgentFlow is an item with one agent step.
const oneAgentFlow = `def main(item):
    agent(model = "m", prompt = "prompts/a.md", name = "x")
`

// onePlaceOnEachStore runs the test on a harness of each database, with one place for items and one agent for each login.
func onePlaceOnEachStore(t *testing.T, test func(t *testing.T, h *harness)) {
	t.Helper()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newOn(t)
			h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 1, 1, 1
			test(t, h)
		})
	}
}

// releasedLimits gives each queue row the limits that a released version wrote: they count the started runs of every version in the database.
const releasedLimits = `UPDATE %s SET concurrency = worker_concurrency, worker_concurrency = NULL, partition_concurrency = partition_worker_concurrency, partition_worker_concurrency = NULL
	WHERE worker_concurrency IS NOT NULL OR partition_worker_concurrency IS NOT NULL`

// upgraded stops the engine, leaves the queues as a released version leaves them, and starts an engine of another build on the same store.
func upgraded(t *testing.T, h *harness, old *Engine) *Engine {
	t.Helper()

	require.NoError(t, old.Shutdown(t.Context()))

	h.opts.Database = reopened(t, h.opts.Database)
	h.opts.Version = otherBuild

	execOnStore(t, h, fmt.Sprintf(releasedLimits, libraryTable(h.opts.Database, "queues")))

	return h.engine(t)
}

// execOnStore runs a statement on the database of the workflow library.
func execOnStore(t *testing.T, h *harness, statement string) {
	t.Helper()

	if h.opts.Database.Postgres() {
		storetest.Exec(t, h.opts.Database, statement)

		return
	}

	execStopCost(t, h.opts.StateDir, statement)
}

// reopened is the database for the next engine: the shutdown of an engine closes the pool that it used.
func reopened(t *testing.T, database config.Database) config.Database {
	t.Helper()

	if !database.Postgres() {
		return database
	}

	return sameDatabase(t, database)
}

// stoppedInAnAgentStep starts an item whose agent runs, and returns the engine with the file of the item.
func stoppedInAnAgentStep(t *testing.T, h *harness, item string) (*Engine, string) {
	t.Helper()

	h.agents.gate = make(chan struct{})
	engine := h.engine(t)

	return engine, startAgentStep(t, h, engine, item)
}

// startAgentStep starts an item on the engine and returns its flow file when the agent of its step runs.
func startAgentStep(t *testing.T, h *harness, engine *Engine, item string) string {
	t.Helper()

	file := capFile(t, oneAgentFlow)

	startFile(engine, item, testProject, file)
	waitOn(t, condition(func() bool { return h.agents.running() == 1 }))

	return file
}

// letAgentsEnd stops the engine, so its agent does not finish, and makes each later agent end at once.
func letAgentsEnd(t *testing.T, h *harness, old *Engine) {
	t.Helper()

	require.NoError(t, old.Shutdown(t.Context()))
	close(h.agents.gate)
}

// agentStarts counts the starts of the agent of an item.
func agentStarts(h *harness, item string) int {
	starts := 0

	for _, request := range h.agents.seen() {
		if request.Item == item {
			starts++
		}
	}

	return starts
}

// loseEngineLock ends the connection that holds the engine lock of the database, and leaves the lock free. The engine goes on without it, as a released build does after a lost network.
// Another session waits for the lock during the cut and gets it, so an engine that asks for its lock again is refused. The lock is free only after such an engine gave up.
func loseEngineLock(t *testing.T, engine *Engine, database config.Database) {
	t.Helper()

	pool, err := sameDatabase(t, database).Pool(t.Context())
	require.NoError(t, err)

	other, err := pool.Acquire(t.Context())
	require.NoError(t, err)

	defer other.Release()

	taken := make(chan error, 1)

	go func() {
		_, err := other.Exec(t.Context(), `SELECT pg_advisory_lock($1)`, engineLockKey)
		taken <- err
	}()

	const sessions = ` FROM pg_locks WHERE locktype = 'advisory' AND objid = $1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`

	waitOn(t, condition(func() bool {
		waits := false
		err := pool.QueryRow(t.Context(), `SELECT count(*) = 1`+sessions+` AND NOT granted`, engineLockKey).Scan(&waits)

		return err == nil && waits
	}))
	storetest.Exec(t, database, `SELECT pg_terminate_backend(pid, 10000)`+sessions+` AND granted`, engineLockKey)
	require.NoError(t, receive(t, taken))

	if watch, ok := any(engine).(interface{ Lost() <-chan struct{} }); ok {
		receive(t, watch.Lost())
	}

	_, err = other.Exec(t.Context(), `SELECT pg_advisory_unlock($1)`, engineLockKey)
	require.NoError(t, err)
}

func TestOtherBuild_AnAgentStepThatAnOldBuildLeftOpenKeepsNoLoginFromANewItem(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		old, file := stoppedInAnAgentStep(t, h, "21")
		startFile(old, "23", testProject, file)
		waitOn(t, condition(func() bool {
			waiting, err := old.waitingPhases(t.Context())

			return err == nil && waiting == 1
		}))
		letAgentsEnd(t, h, old)

		next := upgraded(t, h, old)

		require.NoError(t, receive(t, startFile(next, "22", testProject, file)).err, "the old agent step holds the one place of the login")

		waiting, err := next.waitingPhases(t.Context())
		require.NoError(t, err)
		assert.Zero(t, waiting, "a step that this engine never starts is no demand for agents")

		last, found, err := latestRun(next.store(), "21")
		require.NoError(t, err)
		require.True(t, found)
		assert.False(t, last.terminal(), "the run of the old build stays open")
	})
}

func TestOtherBuild_ASpawnedItemThatAnOldBuildLeftOpenKeepsNoPlaceFromANewItem(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		p := placeRigOn(h, 1, "21")
		p.start(t, placeFlow(askText, nil, []string{"21"}))
		p.runsSoon(t, "21", "the place is free")
		p.stopTicks()

		next := upgraded(t, h, p.engine)

		free, err := next.freeSlots()
		require.NoError(t, err)
		assert.Equal(t, 1, free, "the old item takes no slot")

		busy, err := next.busyLogins(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, busy, "the old item holds no login")

		require.NoError(t, receive(t, startFile(next, "13", testProject, writeFlow(t, placeFlow(askText, nil, []string{"22"})))).err)
		assert.True(t, p.ran("22"))
	})
}

func TestOtherBuild_AGateAndItsBuildJobThatAnOldBuildLeftOpenLetTheNextGateRun(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		_, _, old, blocker := blockedProjectOn(t, h)
		require.Equal(t, dbos.WorkflowStatusPending, statusOf(t, old, blocker))
		require.NoError(t, old.Shutdown(t.Context()))

		h.commands.before = nil
		next := upgraded(t, h, old)

		queuedGate(t, next, ExclusiveInput{Kind: kindGate, Project: testProject, Item: "22", Request: CommandRequest{Project: testProject, Item: "22", Run: []string{"quick"}}}, priorityNormal)
		waitOn(t, condition(func() bool { return len(h.commands.ranBy("22")) == 1 }))
		assert.Equal(t, dbos.WorkflowStatusPending, statusOf(t, next, blocker), "no engine changes the gate of another build")
	})
}

func TestOtherBuild_ABuildJobThatAnOldBuildLeftOnAHostCountsForNoGate(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		jobs := newSlotJobs("blocker")
		h.commands.before = jobs.hold
		old := h.engine(t)
		on := func(item, program string) ExclusiveInput {
			return ExclusiveInput{Kind: kindGate, Project: testProject, Item: item, Request: CommandRequest{Project: testProject, Item: item, Run: []string{program}}}
		}

		queuedJob(t, old, on("21", "blocker"), priorityNormal)
		require.Equal(t, "blocker", receive(t, jobs.started))

		taken, err := old.gateJobs(old.store().List, 1, "box")
		require.NoError(t, err)
		require.Equal(t, 1, taken, "the job counts for its own build")
		require.NoError(t, old.Shutdown(t.Context()))

		h.commands.before = nil
		next := upgraded(t, h, old)

		taken, err = next.gateJobs(next.store().List, 1, "box")
		require.NoError(t, err)
		assert.Zero(t, taken)

		queuedJob(t, next, on("22", "quick"), priorityNormal)
		waitOn(t, condition(func() bool { return len(h.commands.ranBy("22")) == 1 }))
	})
}

func TestOtherBuild_AnItemOfAnOldBuildThatAsksAPersonAddsNoPlace(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.start(t, placeFlow(askText, []string{"21"}, nil))
	p.asksSoon(t, "21")
	p.stopTicks()

	next := upgraded(t, p.h, p.engine)

	assert.Equal(t, 1, storedLimit(next, itemsQueueName), "the old item gives its place back, so the limit is max_concurrent")
}

func TestOtherBuild_ALeaseThatAnOldBuildTookStaysTaken(t *testing.T) {
	t.Parallel()

	r := newLeaseRig("1", "2")
	h, old := leaseEngine(t, r)

	r.start(t, h, old, "1", testProject, leaseFlow("L", "30m", leaseHoldCommand))
	receive(t, r.entered["1"])

	next := upgraded(t, h, old)

	require.NoError(t, receive(t, r.start(t, h, next, "2", testProject, leaseFlow("L", "3s", leaseHoldCommand))).err)
	assert.Contains(t, r.events(), "lost:2", "the run of the old build is open and still holds the lease")
	assert.NotContains(t, r.events(), "in:2")
}

func TestOtherBuild_TheOldBuildFinishesItsRunWhenItStartsAgain(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		old, _ := stoppedInAnAgentStep(t, h, "21")
		letAgentsEnd(t, h, old)

		first := h.opts.Version
		next := upgraded(t, h, old)
		require.NoError(t, next.Shutdown(t.Context()))

		h.opts.Database = reopened(t, h.opts.Database)
		h.opts.Version = first
		again := h.engine(t)

		waitOn(t, condition(func() bool {
			last, found, err := latestRun(again.store(), "21")

			return err == nil && found && last.Status.Status == dbos.WorkflowStatusSuccess
		}))
	})
}

// releasedAgentsQueue is the name of the queue of agent steps in the released versions up to v0.1.0-alpha.13.
const releasedAgentsQueue = "agents"

// releasedStart makes the calls on the agents queue that a released version makes when it starts in adaptive mode with one agent for each login, and then raises the limit to 2.
func releasedStart(t *testing.T, h *harness) error {
	t.Helper()

	opts := h.opts
	opts.Version, opts.Database = "released", reopened(t, h.opts.Database)

	state, err := openStore(opts)
	require.NoError(t, err)

	defer func() { require.NoError(t, state.log.Close()) }()

	setup, err := engineConfig(t.Context(), opts, state, newLogger(state.log, runRedactor(nil)))
	require.NoError(t, err)

	program, err := dbos.NewContext(t.Context(), setup)
	require.NoError(t, err)

	defer func() { require.NoError(t, dbos.Shutdown(program, shutdownTimeout)) }()

	floor, raised := 1, 2

	_, err = dbos.RegisterQueue(program, releasedAgentsQueue, dbos.WithGlobalConcurrency(floor), dbos.WithPartitionConcurrency(1))
	require.NoError(t, err)
	require.NoError(t, dbos.Launch(program))

	queue, err := dbos.RetrieveQueue(program, releasedAgentsQueue)
	require.NoError(t, err)

	if err := queue.SetGlobalConcurrency(program, &floor); err != nil {
		return err
	}

	return queue.SetGlobalConcurrency(program, &raised)
}

// The engine of this build still runs when the released version starts, so nothing that a clean stop writes can help.
func TestOtherBuild_AReleasedVersionSetsItsAgentsLimitAgainAfterThisBuildRan(t *testing.T) {
	t.Parallel()

	for name, mode := range map[string]config.Concurrency{"adaptive and raised": config.ConcurrencyAdaptive, "fixed": config.ConcurrencyStatic} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
				t.Helper()

				h.opts.Concurrency, h.opts.MaxConcurrent = mode, 3
				h.adapt = make(chan time.Time)

				require.NoError(t, releasedStart(t, h), "the first start of the released version")

				engine := h.engine(t)
				if engine.adaptive() {
					require.NoError(t, engine.newController(engine.queue).set(3))
				}

				require.NoError(t, releasedStart(t, h), "the start after this build ran")

				own, err := dbos.RetrieveQueue(engine.ctx, queueName)
				require.NoError(t, err)
				assert.Equal(t, 3, orZero(own.GetWorkerConcurrency()), "the released version leaves the limit of this build alone")
				assert.Nil(t, own.GetGlobalConcurrency())
			})
		})
	}
}

func TestOtherBuild_AnAgentStepOnTheQueueOfAReleasedVersionRunsAgainAfterTheMove(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		old, _ := stoppedInAnAgentStep(t, h, "21")
		letAgentsEnd(t, h, old)

		h.opts.Database = reopened(t, h.opts.Database)
		execOnStore(t, h, fmt.Sprintf(`UPDATE %s SET queue_name = '%s' WHERE name = '%s'`, workflowTable(h.opts.Database), releasedAgentsQueue, phaseName))

		next := upgraded(t, h, old)

		expireLease(h)
		require.NoError(t, h.client(t, otherBuild).ResumeOnThisBuild("21"))
		waitOn(t, condition(func() bool {
			last, found, err := latestRun(next.store(), "21")

			return err == nil && found && last.Status.Status == dbos.WorkflowStatusSuccess
		}))
		assert.Equal(t, 2, agentStarts(h, "21"), "the agent starts once for each version")
	})
}

// The new engine does not pin the changed file, so the run needs both flags of the resume, which the refusal names.
func TestOtherBuild_ARunWhoseFileChangedMovesToTheNewBuildAndEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	old, file := stoppedInAnAgentStep(t, h, "21")
	letAgentsEnd(t, h, old)

	next := upgraded(t, h, old)
	client := h.client(t, otherBuild)

	require.NoError(t, os.WriteFile(file, []byte(oneAgentFlow+"    command(name = \"new\", run = [\"new\"])\n"), 0o600))
	expireLease(h)

	err := client.Resume("21")
	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "beehest resume 21 --on-this-build")
	require.ErrorContains(t, err, "Add --on-this-file when the workflow file or a library file has changed")
	require.Error(t, client.ResumeOnThisBuild("21"), "the file changed")

	require.NoError(t, client.ResumeOnThisBuildAndFile("21"))
	waitOn(t, condition(func() bool {
		last, found, err := latestRun(next.store(), "21")

		return err == nil && found && last.Status.Status == dbos.WorkflowStatusSuccess
	}))
	assert.Equal(t, []string{"new"}, h.commands.ranBy("21"))
}

// joinedHostJobs is a cutHostJobs whose later waits for the job of the cut item end only when the round has spawned again, so the item is open until then.
type joinedHostJobs struct {
	*cutHostJobs

	joined chan struct{}
}

func (h joinedHostJobs) Await(ctx context.Context, request CommandRequest, id model.JobID) (CommandOutput, error) {
	if request.Item == h.cut && h.job.runs.Load() > 0 {
		select {
		case <-h.joined:
		case <-ctx.Done():
			return CommandOutput{}, ctx.Err()
		}
	}

	return h.cutHostJobs.Await(ctx, request, id)
}

// newJoinedRig is a job rig whose item 22 has a job on a host. The later waits for that job end when the round comes to its command hold the second time.
func newJoinedRig(h *harness) (*jobRig, joinedHostJobs) {
	rig := newJobRig(h, 3, []string{"21"}, "22")
	jobs := joinedHostJobs{cutHostJobs: &cutHostJobs{cut: "22", job: rig.job, submits: map[string]int{}}, joined: make(chan struct{})}
	h.commands.jobs = jobs

	var holds atomic.Int32

	before := h.commands.before
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		if request.Run[0] == "hold" && holds.Add(1) == 2 {
			close(jobs.joined)
		}

		return before(ctx, request)
	}

	return rig, jobs
}

// movedInItsOwnRun checks that the item has the one run that the old version started, and that the run has the new version.
func movedInItsOwnRun(t *testing.T, engine *Engine, item string) {
	t.Helper()

	last, _, err := latestRun(engine.store(), item)
	require.NoError(t, err)
	assert.Equal(t, 1, attempts(t, engine, item), "item %s goes on in its own run", item)
	assert.Equal(t, applicationVersion(otherBuild), last.Status.ApplicationVersion, "item %s moved", item)
}

// A round of an old version spawned each item with a call of its own and failed while item 22 had a job on a host. After the move each spawn call gets back the
// run that it started, and no job goes to the host again. An open run does not move with a failed round, so a person moves it first.
func TestOtherBuild_ARoundOfAnOldBuildWithAPendingJobGoesOnWithItsOwnRunsAfterTheMove(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		gathers string
		left    dbos.WorkflowStatusType
		moves   []string
	}{
		"the raise canceled the job": {`    gather(a.runs + b.runs, fail = "raise", name = "fan")
`, dbos.WorkflowStatusCancelled, []string{testItem}},
		"the job is still open": {`    gather(a.runs, fail = "raise", name = "first")
    gather(b.runs, fail = "raise", name = "second")
`, dbos.WorkflowStatusPending, []string{"22", testItem}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
				t.Helper()

				rig, jobs := newJoinedRig(h)

				file := writeFlow(t, `def worker(item):
    command(name = "build", run = ["build"])
`+slotJob+`

def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22"], entry = "worker", name = "b")
    command(name = "hold", run = ["hold"])
`+c.gathers)
				old := h.engine(t)

				_, err := old.RunFile(testItem, testProject, file, modeOff())
				require.ErrorContains(t, err, "did not finish")
				require.Equal(t, c.left, childStatus(t, old, "22"))

				if c.left == dbos.WorkflowStatusCancelled {
					waitOn(t, condition(func() bool { h.tick(t); return rig.job.ended.Load() }))
				}

				next := upgraded(t, h, old)

				expireLease(h)

				for _, item := range c.moves {
					require.NoError(t, h.client(t, otherBuild).ResumeOnThisBuild(item))
				}

				rig.ends(t, next)
				assert.Equal(t, map[string]int{"21": 1, "22": 1}, jobs.submitted(), "each job goes to the host once")

				movedInItsOwnRun(t, next, "21")
				movedInItsOwnRun(t, next, "22")
			})
		})
	}
}

func TestOtherBuild_TheStartSaysThatRunsOfAnotherBuildAreOpen(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	old, _ := stoppedInAnAgentStep(t, h, "21")
	require.NoError(t, old.Shutdown(t.Context()))

	h.opts.Version = otherBuild

	var logged safeBuffer

	h.engineWith(t, func(engine *Engine) { engine.logger = newLogger(&logged, runRedactor(nil)) })
	assert.Contains(t, logged.String(), "beehest resume <item> --on-this-build")
}

func TestOwnRows_LeavesOutTheRowsOfOtherBuilds(t *testing.T) {
	t.Parallel()

	engine := &Engine{version: "new"}
	rows := []dbos.WorkflowStatus{{ID: "a", ApplicationVersion: "old"}, {ID: "b", ApplicationVersion: "new"}}

	assert.Equal(t, []dbos.WorkflowStatus{{ID: "b", ApplicationVersion: "new"}}, engine.ownRows(rows))
}

func TestOtherBuild_AnOldEngineThatLostItsLockStillRunsItsAgentOnce(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 1, 1, 1
	h.agents.gate = make(chan struct{})

	old, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := old.Shutdown(t.Context()); err != nil {
			assert.ErrorContains(t, err, "another engine took this database", "an engine may say at its stop that it lost the lock, and nothing else")
		}
	})
	require.NoError(t, old.Launch())

	file := startAgentStep(t, h, old, "21")

	loseEngineLock(t, old, h.opts.Database)

	h.opts.StateDir = t.TempDir() + "/state"
	h.opts.Database = sameDatabase(t, h.opts.Database)
	h.opts.Version = otherBuild
	next := h.engine(t)

	second := startFile(next, "22", testProject, file)
	waitOn(t, condition(func() bool { return agentStarts(h, "22") == 1 || agentStarts(h, "21") > 1 }))
	require.Equal(t, 1, agentStarts(h, "21"), "the old engine still executes the step")
	close(h.agents.gate)
	require.NoError(t, receive(t, second).err)

	waitOn(t, condition(func() bool {
		last, found, err := latestRun(old.store(), "21")

		return err == nil && found && last.Status.Status == dbos.WorkflowStatusSuccess
	}))
	assert.Equal(t, 1, agentStarts(h, "21"), "the old engine executes the step, so nothing starts it again")
}

// foreignRow is what the store holds of the run of another program.
func foreignRow(t *testing.T, database config.Database, id string) string {
	t.Helper()

	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	var row string

	require.NoError(t, pool.QueryRow(t.Context(), `SELECT row_to_json(w)::text FROM dbos.workflow_status w WHERE workflow_uuid = $1`, id).Scan(&row))

	return row
}

func TestOtherBuild_ARunOfAnotherProgramInTheDatabaseIsNeitherChangedNorCounted(t *testing.T) {
	t.Parallel()

	for name, version := range map[string]string{"with another version": "theirs", "with the version of this engine": applicationVersion(otherBuild)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := postgresHarness(t)
			h.opts.Version = otherBuild

			program, err := dbos.NewContext(t.Context(), dbos.Config{AppName: "another_program", DatabaseURL: h.opts.Database.URL(), ApplicationVersion: version, ExecutorID: executorName})
			require.NoError(t, err)

			started, end := make(chan struct{}), make(chan struct{})
			theirs := func(_ dbos.Context, login string) (string, error) {
				close(started)
				<-end

				return login, nil
			}

			dbos.RegisterWorkflow(program, theirs, dbos.WithWorkflowName(phaseName))
			queue, err := dbos.RegisterQueue(program, "their_queue", dbos.WithPartitionConcurrency(1))
			require.NoError(t, err)
			require.NoError(t, dbos.Launch(program))

			t.Cleanup(func() {
				close(end)
				require.NoError(t, dbos.Shutdown(program, shutdownTimeout))
			})

			handle, err := dbos.RunWorkflow(program, theirs, testLogin, dbos.WithQueue(queue), dbos.WithQueuePartitionKey(testLogin))
			require.NoError(t, err)
			receive(t, started)

			before := foreignRow(t, h.opts.Database, handle.GetWorkflowID())
			engine := h.engine(t)

			assert.JSONEq(t, before, foreignRow(t, h.opts.Database, handle.GetWorkflowID()))

			busy, err := engine.busyLogins(t.Context(), nil)
			require.NoError(t, err)
			assert.Empty(t, busy)

			waiting, err := engine.waitingPhases(t.Context())
			require.NoError(t, err)
			assert.Zero(t, waiting)
		})
	}
}

// The lease queue is not in the list: a lease that a run of another build took stays taken.
func TestOtherBuild_TheFirstStartAfterAnUpgradeWritesItsOwnLimitsOnEachQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 2, 1, 1
	old := h.engine(t)

	_, err := old.slotQueue("gpu", 3)
	require.NoError(t, err)

	h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 4, 3, 2
	next := upgraded(t, h, old)

	_, err = next.slotQueue("gpu", 3)
	require.NoError(t, err)

	for name, want := range map[string]struct{ all, partition int }{
		queueName: {all: 4, partition: 2}, reviewsQueueName: {all: 3, partition: 2}, itemsQueueOf(0): {all: 4}, itemsQueueName: {all: 4},
		exclusiveQueueName: {partition: 1}, slotQueueName("gpu", 3): {partition: 3},
	} {
		queue, err := dbos.RetrieveQueue(next.ctx, name)
		require.NoError(t, err)
		assert.Nil(t, queue.GetGlobalConcurrency(), name)
		assert.Nil(t, queue.GetPartitionConcurrency(), name)
		assert.Equal(t, want.all, orZero(queue.GetWorkerConcurrency()), name)
		assert.Equal(t, want.partition, orZero(queue.GetPartitionWorkerConcurrency()), name)
	}
}

// orZero is the limit, or 0 for a queue that has none.
func orZero(limit *int) int {
	if limit == nil {
		return 0
	}

	return *limit
}

// limitRunName is the name of the workflow of limitRuns.
const limitRunName = "test-limit-run"

// limitRuns is a workflow whose runs go on until the test closes end or the engine stops.
type limitRuns struct {
	running atomic.Int64
	end     chan struct{}
}

func (r *limitRuns) run(ctx dbos.Context, queue string) (string, error) {
	r.running.Add(1)
	defer r.running.Add(-1)

	select {
	case <-r.end:
		return queue, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// limitRunsOn counts the limit runs of each queue that have the status.
func limitRunsOn(t *testing.T, engine *Engine, status dbos.WorkflowStatusType) map[string]int {
	t.Helper()

	rows, err := engine.store().Exact(dbos.WithFilterName(limitRunName), dbos.WithFilterStatus(status))
	require.NoError(t, err)

	count := map[string]int{}
	for _, row := range rows {
		count[row.QueueName]++
	}

	return count
}

// The engine has more runs on each queue than the queue starts, so the start after the stop finds runs to recover and runs that wait.
func TestQueueLimits_ARestartOfTheSameBuildStartsNoMoreThanTheLimitOfEachQueue(t *testing.T) {
	t.Parallel()

	onePlaceOnEachStore(t, func(t *testing.T, h *harness) {
		t.Helper()

		h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 3, 2, 1
		held := &limitRuns{end: make(chan struct{})}
		start := func() *Engine {
			return h.engineWith(t, func(engine *Engine) {
				dbos.RegisterWorkflow(engine.ctx, held.run, dbos.WithWorkflowName(limitRunName))
			})
		}

		first := start()
		_, err := first.slotQueue("gpu", 2)
		require.NoError(t, err)

		// The keys are the partitions of the runs. An empty key is a run on a queue with no partitions.
		runs := map[string][]string{
			queueName: {"a", "a", "b"}, reviewsQueueName: {"a", "b", "c"}, itemsQueueOf(0): {"", "", "", ""}, itemsQueueName: {"", "", "", ""},
			exclusiveQueueName: {"p", "p"}, slotQueueName("gpu", 2): {"box", "box", "box"},
		}
		started := map[string]int{queueName: 2, reviewsQueueName: 2, itemsQueueOf(0): 3, itemsQueueName: 3, exclusiveQueueName: 1, slotQueueName("gpu", 2): 2}
		waiting := map[string]int{}
		all := int64(0)

		for name, keys := range runs {
			queue, err := dbos.RetrieveQueue(first.ctx, name)
			require.NoError(t, err)

			for _, key := range keys {
				options := []dbos.WorkflowOption{dbos.WithQueue(queue)}
				if key != "" {
					options = append(options, dbos.WithQueuePartitionKey(key))
				}

				_, err := dbos.RunWorkflow(first.ctx, held.run, name, options...)
				require.NoError(t, err)
			}

			waiting[name] = len(keys) - started[name]
			all += int64(started[name])
		}

		full := condition(func() bool { return held.running.Load() >= all })

		waitOn(t, full)
		assert.Equal(t, started, limitRunsOn(t, first, dbos.WorkflowStatusPending), "the first start")
		require.NoError(t, first.Shutdown(t.Context()))
		require.Zero(t, held.running.Load())

		h.opts.Database = reopened(t, h.opts.Database)
		second := start()

		waitOn(t, full)
		assert.Equal(t, started, limitRunsOn(t, second, dbos.WorkflowStatusPending), "the start with runs to recover")
		assert.Equal(t, waiting, limitRunsOn(t, second, dbos.WorkflowStatusEnqueued))

		close(held.end)
		waitOn(t, condition(func() bool {
			done := limitRunsOn(t, second, dbos.WorkflowStatusSuccess)

			return len(done) == len(runs) && done[itemsQueueName] == len(runs[itemsQueueName]) && len(limitRunsOn(t, second, dbos.WorkflowStatusEnqueued)) == 0 && len(limitRunsOn(t, second, dbos.WorkflowStatusPending)) == 0
		}))
	})
}

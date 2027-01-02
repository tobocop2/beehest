package flow

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const laneRound = "round/main"

// spawnLanesFlow spawns the lanes of the items in main. Each lane runs the command work.
func spawnLanesFlow(spawnArgs string) string {
	return `def lane(item):
    command(name = "work", run = ["work"])

def main(item):
    for r in gather(spawn(entry = "lane", ` + spawnArgs + `), failure = "return").results:
        if not r.ok:
            fail(r.error)
`
}

// gapHarness is a harness whose project has the start limit gap.
func gapHarness(t *testing.T, gap time.Duration) *harness {
	t.Helper()

	h := newHarness(t)
	h.facts = func(string) model.Project { return model.Project{LaneStartGap: gap} }

	return h
}

// failsOnce is a reply to commands whose first run of the program fails.
func failsOnce(program string) func(CommandRequest) (CommandOutput, error) {
	var failed atomic.Bool

	return func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == program && failed.CompareAndSwap(false, true) {
			return CommandOutput{}, errFake
		}

		return CommandOutput{}, nil
	}
}

// startRowsOf lists the starts in the store, oldest first.
func startRowsOf(t *testing.T, engine *Engine) []dbos.WorkflowStatus {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(laneStartName))
	require.NoError(t, err)
	slices.SortFunc(rows, func(a, b dbos.WorkflowStatus) int { return a.CreatedAt.Compare(b.CreatedAt) })

	return rows
}

// startsAre reports whether the store holds exactly the given number of starts in each status.
func startsAre(t *testing.T, engine *Engine, want map[dbos.WorkflowStatusType]int) bool {
	t.Helper()

	got := map[dbos.WorkflowStatusType]int{}
	for _, row := range startRowsOf(t, engine) {
		got[row.Status]++
	}

	for status, count := range want {
		if got[status] != count {
			return false
		}
	}

	return len(got) == len(want)
}

// waitingLane returns the id of the one lane whose start is queued.
func waitingLane(t *testing.T, engine *Engine) string {
	t.Helper()

	for _, row := range startRowsOf(t, engine) {
		if row.Status == dbos.WorkflowStatusEnqueued {
			return row.ParentWorkflowID
		}
	}

	require.FailNow(t, "no start is queued")

	return ""
}

func infoOf(t *testing.T, client *Client, id string) RunInfo {
	t.Helper()

	infos, err := client.Status()
	require.NoError(t, err)

	at := slices.IndexFunc(infos, func(info RunInfo) bool { return info.ID == id })
	require.GreaterOrEqual(t, at, 0, "status lists the run %s", id)

	return infos[at]
}

// oneStartedOneWaits is the starts of two lanes of which one waits.
func oneStartedOneWaits() map[dbos.WorkflowStatusType]int {
	return map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusSuccess: 1, dbos.WorkflowStatusEnqueued: 1}
}

func TestLaneStart_TheSecondLaneStartsOneGapAfterTheFirst(t *testing.T) {
	t.Parallel()

	const gap = 2 * time.Second

	h := gapHarness(t, gap)
	engine := h.engine(t)

	_, err := engine.RunFile(laneRound, testProject, writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`)), modeOff())
	require.NoError(t, err)

	starts := startRowsOf(t, engine)
	require.Len(t, starts, 2, "each lane took one start")
	assert.GreaterOrEqual(t, starts[1].StartedAt.Sub(starts[0].StartedAt).Abs(), gap, "the second start waited for the gap")
	assert.Equal(t, []string{"work"}, h.commands.ranBy("21"))
	assert.Equal(t, []string{"work"}, h.commands.ranBy("22"))
}

func TestLaneStart_ARunWithNoLimitAndASpawnOutsideARoundTakeNoStart(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		gap  time.Duration
		item string
	}{"no limit": {0, laneRound}, "no round": {time.Hour, testItem}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := gapHarness(t, test.gap)
			engine := h.engine(t)

			_, err := engine.RunFile(test.item, testProject, writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`)), modeOff())

			require.NoError(t, err)
			assert.Empty(t, startRowsOf(t, engine))
		})
	}
}

func TestLaneStart_ARetryOfALaneTakesAStartOfItsOwn(t *testing.T) {
	t.Parallel()

	const gap = 2 * time.Second

	h := gapHarness(t, gap)
	h.commands.reply = failsOnce("work")
	engine := h.engine(t)

	_, err := engine.RunFile(laneRound, testProject, writeFlow(t, spawnLanesFlow(`items = ["21"], retries = 1`)), modeOff())
	require.NoError(t, err)

	starts := startRowsOf(t, engine)
	require.Len(t, starts, 2, "the attempt that failed and its retry")
	assert.GreaterOrEqual(t, starts[1].StartedAt.Sub(starts[0].StartedAt), gap)
}

func TestLaneStart_AResumeOfALaneThatStartedTakesNoSecondStart(t *testing.T) {
	t.Parallel()

	h := gapHarness(t, time.Hour)
	h.commands.reply = failsOnce("work")
	engine := h.engine(t)

	_, err := engine.RunFile(laneRound, testProject, writeFlow(t, spawnLanesFlow(`items = ["21"]`)), modeOff())
	require.Error(t, err)

	require.NoError(t, h.client(t, testVersion).Resume("21"))

	waitOn(t, condition(func() bool { return len(h.commands.ranBy("21")) == 2 }))
	assert.Len(t, startRowsOf(t, engine), 1, "the resume replays the start of the lane")
}

func TestLaneStart_TwoRoundsAndARestartShareTheLimitAndStatusSaysWhenALaneCanStart(t *testing.T) {
	t.Parallel()

	h := gapHarness(t, time.Hour)
	engine := h.engine(t)
	first := writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`))
	running := make(chan error, 2)

	go func() {
		_, err := engine.RunFile(laneRound, testProject, first, modeOff())
		running <- err
	}()

	waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))

	started := startRowsOf(t, engine)[0].StartedAt
	waiting := waitingLane(t, engine)
	client := h.client(t, testVersion)

	info := infoOf(t, client, waiting)
	require.NotNil(t, info.StartWait)
	assert.Equal(t, time.Hour, info.StartWait.Gap)
	assert.WithinDuration(t, started.Add(time.Hour), info.StartWait.CanStartAt, time.Second)
	assert.Contains(t, info.Notes(), "waits for the start limit of 1h0m0s, can start at "+info.StartWait.CanStartAt.Format(time.RFC3339))

	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, running), "the engine stopped under the run")

	engine = h.engine(t)
	second := writeFlow(t, spawnLanesFlow(`items = ["23"]`))

	go func() {
		_, err := engine.RunFile("round/other", testProject, second, modeOff())
		running <- err
	}()

	twoWait := map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusSuccess: 1, dbos.WorkflowStatusEnqueued: 2}
	waitOn(t, condition(func() bool { return startsAre(t, engine, twoWait) }))

	last := startRowsOf(t, engine)[2].ParentWorkflowID
	behind := infoOf(t, h.client(t, testVersion), last)
	require.NotNil(t, behind.StartWait)
	assert.WithinDuration(t, started.Add(2*time.Hour), behind.StartWait.CanStartAt, time.Second, "one start waits ahead of this one")
	assert.Len(t, startRowsOf(t, engine), 3, "the restart queued no second start for a lane")
}

func TestLaneStart_ACancelTakesTheWaitingStartWithItAndAResumeQueuesItAgain(t *testing.T) {
	t.Parallel()

	h := gapHarness(t, time.Hour)
	engine := h.engine(t)
	file := writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`))
	running := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(laneRound, testProject, file, modeOff())
		running <- err
	}()

	waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))

	lane := waitingLane(t, engine)
	info := infoOf(t, h.client(t, testVersion), lane)
	client := h.client(t, testVersion)

	require.NoError(t, client.Cancel(info.Item))

	canceled := map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusSuccess: 1, dbos.WorkflowStatusCancelled: 1}
	require.True(t, startsAre(t, engine, canceled), "the cancel of the lane cancels its queued start")
	assert.Empty(t, h.commands.ranBy(info.Item))

	require.NoError(t, client.Resume(info.Item))

	waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))
	assert.Empty(t, h.commands.ranBy(info.Item), "the resumed lane still waits for the limit")
}

func TestLaneStart_AGapThatTheOwnerChangesAppliesToTheLanesThatWait(t *testing.T) {
	t.Parallel()

	var gap atomic.Int64

	gap.Store(int64(time.Hour))

	h := newHarness(t)
	h.facts = func(string) model.Project { return model.Project{LaneStartGap: time.Duration(gap.Load())} }
	engine := h.engine(t)
	file := writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`))
	running := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(laneRound, testProject, file, modeOff())
		running <- err
	}()

	waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, running), "the engine stopped under the run")

	gap.Store(0)
	engine = h.engine(t)

	both := map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusSuccess: 2}
	waitOn(t, condition(func() bool { return startsAre(t, engine, both) }))
}

func TestLaneStart_AMoveToAnotherBuildTakesTheQueuedStartWithTheLane(t *testing.T) {
	t.Parallel()

	h := gapHarness(t, time.Hour)
	engine := h.engine(t)
	file := writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`))
	running := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(laneRound, testProject, file, modeOff())
		running <- err
	}()

	waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))

	lane := waitingLane(t, engine)
	item := infoOf(t, h.client(t, testVersion), lane).Item
	require.NoError(t, h.client(t, testVersion).Cancel(item))
	require.NoError(t, h.client(t, otherBuild).ResumeOnThisBuild(item))

	start := startRowsOf(t, engine)[1]
	assert.Equal(t, dbos.WorkflowStatusEnqueued, start.Status)
	moved, err := h.client(t, otherBuild).row(lane)
	require.NoError(t, err)
	assert.Equal(t, moved.ApplicationVersion, start.ApplicationVersion, "a build takes only the starts of its own version")
	assert.Contains(t, start.ApplicationVersion, otherBuild)
	assert.Equal(t, laneStartQueueName(testProject), start.QueueName)
}

func TestLaneStart_AStartThatCannotBeQueuedFailsTheLane(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	err = engine.awaitStart(engine.ctx, ItemInput{Item: testItem, Project: testProject, StartLimited: true})
	require.ErrorContains(t, err, "register the start queue of project "+testProject)

	require.ErrorContains(t, engine.pollStart(t.Context(), "none", "q"), "read the start none")
}

func TestLaneStart_TheWaitReportsAFailedReadAndAMissingOrFailedStart(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	done, err := engine.startGate(failingView(engine, 1, false), "none", "q", false)
	require.ErrorContains(t, err, "read the start none")
	assert.True(t, done)

	done, err = engine.startGate(engine.store(), "none", "q", false)
	require.ErrorIs(t, err, errNoRow)
	assert.True(t, done)

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(`fail("no start")`)), modeOff())
	require.Error(t, err)

	done, err = engine.startGate(engine.store(), runID(testItem, 1), "q", false)
	require.ErrorContains(t, err, "the start "+runID(testItem, 1)+" failed")
	assert.True(t, done)

	done, err = engine.requeueStart("none", "q")
	require.ErrorContains(t, err, "queue the start none again")
	assert.True(t, done)
}

func TestLaneStart_AStartWhoseIDIsTakenFailsTheLane(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	// Outside a run the id of the start is the suffix alone, so a run of another workflow with that id stands in for a taken id.
	_, err := dbos.RunWorkflow(engine.ctx, engine.leaseHold, LeaseInput{Project: testProject}, dbos.WithWorkflowID(laneStartSuffix))
	require.NoError(t, err)

	err = engine.awaitStart(engine.ctx, ItemInput{Item: testItem, Project: testProject, StartLimited: true})
	require.ErrorContains(t, err, "queue the start of item "+testItem)
}

func TestLaneStart_StatusReportsAStoreThatCannotBeListed(t *testing.T) {
	t.Parallel()

	client, err := OpenClient(t.Context(), newHarness(t).opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	_, err = client.startWait("item-1-r1", ItemInput{Project: testProject, StartLimited: true}, time.Now())
	require.ErrorContains(t, err, "list the starts of project "+testProject)
}

func TestLaneStart_ACanStartTimeIsNeverBeforeNow(t *testing.T) {
	t.Parallel()

	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	own := dbos.WorkflowStatus{Status: dbos.WorkflowStatusEnqueued, CreatedAt: now}
	old := dbos.WorkflowStatus{Status: dbos.WorkflowStatusSuccess, StartedAt: now.Add(-3 * time.Hour)}

	assert.Equal(t, now, canStartAt([]dbos.WorkflowStatus{old, own}, own, time.Hour, now))
}

func TestLaneStart_TheGapOfAQueueIsReadFromTheStore(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := client.startGap(testProject)
	require.ErrorContains(t, err, "read the start queue of project "+testProject)

	_, err = engine.laneStartQueue(testProject)
	require.NoError(t, err)

	gap, err := client.startGap(testProject)
	require.NoError(t, err)
	assert.Zero(t, gap, "a project with no gap has a queue with no limit")

	_, err = dbos.Enqueue[LaneStartOutput](client.flow, laneStartQueueName("other"), laneStartName, LaneStartInput{Project: "other"}, dbos.WithEnqueueWorkflowID("x"+laneStartSuffix))
	require.NoError(t, err)
	_, err = client.startWait("x", ItemInput{Project: "other", StartLimited: true}, time.Now())
	require.ErrorContains(t, err, "read the start queue of project other", "a start on a queue that no engine registered")
}

func TestLaneStart_ARetryAfterTheKeyWasSetTakesAStart(t *testing.T) {
	t.Parallel()

	var gap atomic.Int64

	h := newHarness(t)
	h.facts = func(string) model.Project { return model.Project{LaneStartGap: time.Duration(gap.Load())} }
	fails := failsOnce("work")
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		out, err := fails(request)
		if err != nil {
			gap.Store(int64(time.Second))
		}

		return out, err
	}
	engine := h.engine(t)

	_, err := engine.RunFile(laneRound, testProject, writeFlow(t, spawnLanesFlow(`items = ["21"], retries = 1`)), modeOff())
	require.NoError(t, err)
	require.Equal(t, []string{"work", "work"}, h.commands.ranBy("21"), "the lane failed and ran again")
	assert.Len(t, startRowsOf(t, engine), 1, "the key was set before the retry")
}

func TestLaneStart_AResumeQueuesAGivenUpStartAgain(t *testing.T) {
	t.Parallel()

	for name, resume := range map[string]func(t *testing.T, client *Client, lane string){
		"of the lane": func(t *testing.T, client *Client, lane string) {
			t.Helper()
			require.NoError(t, client.Resume(lane))
		},
		"of the round": func(t *testing.T, client *Client, _ string) {
			t.Helper()
			require.NoError(t, client.Resume(laneRound))
		},
		"of the lane after a cancel": func(t *testing.T, client *Client, lane string) {
			t.Helper()
			require.NoError(t, client.Cancel(lane))
			require.NoError(t, client.Resume(lane))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onStoreCases(t, func(t *testing.T) *harness { t.Helper(); return gapHarness(t, time.Hour) }, func(t *testing.T, c *storeCase) {
				t.Helper()

				engine := c.start(t)
				file := writeFlow(t, spawnLanesFlow(`items = ["21", "22"]`))
				ended := make(chan error, 1)

				go func() {
					_, err := engine.RunFile(laneRound, testProject, file, modeOff())
					ended <- err
				}()

				waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))

				c.beside(t)
				client := c.client(t, testVersion)
				lane := infoOf(t, client, waitingLane(t, engine))

				c.exec(t, "UPDATE %sworkflow_status SET status = 'MAX_RECOVERY_ATTEMPTS_EXCEEDED' WHERE workflow_uuid = '"+lane.ID+laneStartSuffix+"'")
				require.ErrorContains(t, receive(t, ended), givenUpCause)

				resume(t, client, lane.Item)

				waitOn(t, condition(func() bool { return startsAre(t, engine, oneStartedOneWaits()) }))
				assert.Equal(t, lane.ID, waitingLane(t, engine), "the start of the resumed lane waits for the limit again")
				assert.Empty(t, c.commands.ranBy(lane.Item))
			})
		})
	}
}

func TestLaneStart_AGivenUpStartSaysThatTheEngineGaveItUp(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		engine := c.engine(t)
		c.agents.err = errFake
		_, err := engine.Run(testItem, testProject)
		require.Error(t, err)
		c.exec(t, "UPDATE %sworkflow_status SET status = 'MAX_RECOVERY_ATTEMPTS_EXCEEDED', error = NULL WHERE workflow_uuid = '"+testRun+"'")

		done, err := engine.startGate(engine.store(), testRun, "q", false)

		assert.True(t, done)
		assert.EqualError(t, err, "the start "+testRun+" failed: the engine started its run too many times and gave it up")
	})
}

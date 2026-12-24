package flow

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"
)

// idleQueue is a queue that no engine registers, so a start on it stays queued.
const idleQueue = "starts-that-nothing-runs"

// queuedStart puts a start with the id on the queue.
func queuedStart(t *testing.T, client *Client, queue, id string) {
	t.Helper()

	_, err := dbos.Enqueue[LaneStartOutput](client.flow, queue, laneStartName, LaneStartInput{Project: testProject},
		dbos.WithEnqueueWorkflowID(id))
	require.NoError(t, err)
}

// endsAfterReads is a context that ends when its Done channel is asked for the given number of times. The wait asks once in each turn of its loop.
type endsAfterReads struct {
	left int
	done chan struct{}
}

func newEndsAfterReads(reads int) *endsAfterReads {
	return &endsAfterReads{left: reads, done: make(chan struct{})}
}

func (c *endsAfterReads) Deadline() (time.Time, bool) { return time.Time{}, false }

func (c *endsAfterReads) Value(any) any { return nil }

func (c *endsAfterReads) Done() <-chan struct{} {
	if c.left--; c.left == 0 {
		close(c.done)
	}

	return c.done
}

func (c *endsAfterReads) Err() error {
	if c.left > 0 {
		return nil
	}

	return context.Canceled
}

func TestLaneStart_StatusShowsNoStartLimitForARunWhoseStartIsNotQueued(t *testing.T) {
	t.Parallel()

	h := gapHarness(t, time.Hour)
	working, release := make(chan struct{}, 1), make(chan struct{})
	h.commands.reply = func(CommandRequest) (CommandOutput, error) {
		working <- struct{}{}

		<-release

		return CommandOutput{}, nil
	}
	engine := h.engine(t)
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish) // before the shutdown of the engine, which waits for the command
	file := writeFlow(t, spawnLanesFlow(`items = ["21"]`))
	running := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(laneRound, testProject, file, modeOff())
		running <- err
	}()

	// The command of the lane runs, so its start has left the queue and the run is still open.
	receive(t, working)

	lane := startRowsOf(t, engine)[0].ParentWorkflowID
	client := h.client(t, testVersion)

	info := infoOf(t, client, lane)
	assert.Nil(t, info.StartWait, "the start of the run is not queued")
	assert.NotContains(t, info.Notes(), "start limit")

	// A run with no start row has no wait either, also while another start of its project is queued.
	queuedStart(t, client, laneStartQueueName(testProject), "other"+laneStartSuffix)

	wait, err := client.startWait("item-99-r1", ItemInput{Project: testProject, StartLimited: true}, time.Now())
	require.NoError(t, err)
	assert.Nil(t, wait)

	finish()
	require.NoError(t, receive(t, running))
}

func TestLaneStart_TheWaitReadsAQueuedStartAgainUntilItsContextEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engineWith(t, func(e *Engine) { e.deps.Clock.Poll = 10 * time.Millisecond })
	queuedStart(t, h.client(t, testVersion), idleQueue, "waits"+laneStartSuffix)

	ctx := newEndsAfterReads(3)

	require.ErrorIs(t, engine.pollStart(ctx, "waits"+laneStartSuffix, idleQueue), context.Canceled)
	// A tick that is ready with the end of the context can give one more turn, so left can go below 0.
	assert.LessOrEqual(t, ctx.left, 0, "the wait read the start again until its context ended")
}

func TestLaneStart_OnlyTheFirstReadPutsACanceledStartBackOnItsQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	start := "canceled" + laneStartSuffix
	queuedStart(t, h.client(t, testVersion), idleQueue, start)
	require.NoError(t, dbos.CancelWorkflow(engine.ctx, start))

	for _, read := range []struct {
		first bool
		want  dbos.WorkflowStatusType
	}{{false, dbos.WorkflowStatusCancelled}, {true, dbos.WorkflowStatusEnqueued}} {
		done, err := engine.startGate(engine.store(), start, idleQueue, read.first)
		require.NoError(t, err)
		assert.False(t, done)

		row, err := startRow(engine.store(), start)
		require.NoError(t, err)
		assert.Equal(t, read.want, row.Status)
	}
}

func TestLaneStart_ACancelOfAWaitingLaneEndsTheLane(t *testing.T) {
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

	client := h.client(t, testVersion)
	lane := waitingLane(t, engine)
	item := infoOf(t, client, lane).Item
	require.NoError(t, client.Cancel(item))
	// The queue decides which lane waits, and the flow reads the result of one lane only, so the round can pass or fail.
	t.Log("the round ended:", receive(t, running))

	assert.Equal(t, runCancelled, infoOf(t, client, lane).State)
	assert.Empty(t, h.commands.ranBy(item), "the lane ended before its first step")
}

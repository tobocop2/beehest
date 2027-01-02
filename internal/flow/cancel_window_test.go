package flow

import (
	"bytes"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// frameCancelWrite and frameBeginTx are the frames of a store cancel that waits to begin its write transaction.
	frameCancelWrite = "sysdb.(*SysDB).CancelWorkflows"
	frameBeginTx     = "database/sql.(*DB).BeginTx"
	// frameOwnersLock, frameMarkWrite and frameAttributeWrite are the frames of a cancel mark that waits for the store under the owners lock.
	frameOwnersLock     = "flow.underOwners("
	frameMarkWrite      = "flow.markCancel("
	frameAttributeWrite = "(*dbosContext).SetWorkflowAttributes"
)

var errNoOldGate = errors.New("the stop of the old gates canceled no gate")

// goroutineID reads the id of the calling goroutine from the first line of its stack.
func goroutineID() string {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	fields := bytes.Fields(buf)

	return string(fields[1])
}

// waitsForTheStoreLock is true when the stack of the goroutine with this id holds every one of these frames.
func waitsForTheStoreLock(id string, frames ...string) func() bool {
	return func() bool {
		for _, stack := range strings.Split(string(goroutineStacks()), "\n\n") {
			if strings.HasPrefix(stack, "goroutine "+id+" [") {
				return holdsEvery(stack, frames)
			}
		}

		return false
	}
}

// holdsEvery is true when the stack holds each of the frames. No frame at all is false, so a wait that names none never ends.
func holdsEvery(stack string, frames []string) bool {
	for _, frame := range frames {
		if !strings.Contains(stack, frame) {
			return false
		}
	}

	return len(frames) > 0
}

// startJobDuringCancel starts a build job under parent while cancel runs, and returns the status of the job after the cancel.
// The job row commits while the cancel waits for the write lock of the store, with the frames of frozen on its stack, so the row is not visible to any read that the cancel made before that write.
func startJobDuringCancel(t *testing.T, h *harness, parent string, frozen []string, cancel func() error) dbos.WorkflowStatusType {
	t.Helper()

	ctx := t.Context()
	conn, err := sqlOf(t, h).Conn(ctx)
	require.NoError(t, err)

	defer func() { require.NoError(t, conn.Close()) }()

	_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
	require.NoError(t, err)

	job := parent + "-job-in-the-cancel"
	_, err = conn.ExecContext(ctx, "INSERT INTO workflow_status (workflow_uuid, status, name, parent_workflow_id) VALUES (?, ?, ?, ?)",
		job, string(dbos.WorkflowStatusPending), hostJobName, parent)
	require.NoError(t, err)

	ids := make(chan string, 1)
	canceled := make(chan error, 1)

	go func() {
		ids <- goroutineID()
		canceled <- cancel()
	}()

	waitOn(t, condition(waitsForTheStoreLock(receive(t, ids), frozen...)))

	_, err = conn.ExecContext(ctx, "COMMIT")
	require.NoError(t, err)

	require.NoError(t, receive(t, canceled))

	var status string

	require.NoError(t, conn.QueryRowContext(ctx, "SELECT status FROM workflow_status WHERE workflow_uuid = ?", job).Scan(&status))

	return dbos.WorkflowStatusType(status)
}

// openItemRun starts the test item on an engine whose agent never ends, and returns the engine, the client and the id of the open run.
func openItemRun(t *testing.T) (*harness, *Engine, *Client, string, <-chan runOutcome) {
	t.Helper()

	h := newHarness(t)
	h.agents.gate = make(chan struct{})
	engine := h.engine(t)
	client := h.client(t, testVersion)

	done := runInBackground(engine, testItem)
	waitOn(t, waiting[struct{}]{what: "the agent of the open run to start", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, h.agents.running() == 1, nil }})

	return h, engine, client, mustNewest(t, client).Status.ID, done
}

// endsAfterTheCancel ticks the engine once and waits for the canceled run to end.
func endsAfterTheCancel(t *testing.T, h *harness, done <-chan runOutcome) {
	t.Helper()

	h.tick(t)

	require.Error(t, receive(t, done).err)
}

// endsMarked asserts that the run is canceled and still holds its cancel mark, which the next tick of the engine gives back.
func endsMarked(t *testing.T, client *Client, run string) {
	t.Helper()

	assert.Equal(t, dbos.WorkflowStatusCancelled, mustNewest(t, client).Status.Status, "the cancel ended the run")
	assert.True(t, markedOn(t, client.flow, run), "the run holds the mark that the cancel set before it canceled")
}

func TestCancel_ABuildJobThatStartsDuringTheCancelOfItsRunIsCanceledWithIt(t *testing.T) {
	t.Parallel()

	h, _, client, run, done := openItemRun(t)

	status := startJobDuringCancel(t, h, run, []string{frameCancelWrite, frameBeginTx}, func() error { return client.cancelTree(run) })

	assert.Equal(t, dbos.WorkflowStatusCancelled, status, "beehest cancel reached the job that started while it listed the children of the run")
	endsAfterTheCancel(t, h, done)
}

func TestCancel_ABuildJobThatStartsDuringTheMarkOfItsRunIsCanceledWithIt(t *testing.T) {
	t.Parallel()

	h, _, client, run, done := openItemRun(t)

	status := startJobDuringCancel(t, h, run, []string{frameOwnersLock, frameMarkWrite, frameAttributeWrite}, func() error { return client.Cancel(testItem) })

	assert.Equal(t, dbos.WorkflowStatusCancelled, status, "beehest cancel marked the run under the owners lock before it canceled the run and the job that started during the mark")
	endsMarked(t, client, run)
	endsAfterTheCancel(t, h, done)
}

// The swarm cancels each open run with this call when a run of the swarm fails under failure="raise".
func TestSwarm_ABuildJobThatStartsDuringTheCancelOfAnOpenRunIsCanceledWithIt(t *testing.T) {
	t.Parallel()

	h, engine, _, run, done := openItemRun(t)

	status := startJobDuringCancel(t, h, run, []string{frameCancelWrite, frameBeginTx}, func() error { return engine.cancelTree(run) })

	assert.Equal(t, dbos.WorkflowStatusCancelled, status, "the cancel of a swarm reached the job that started while it listed the children of the run")
	endsAfterTheCancel(t, h, done)
}

func TestSwarm_ABuildJobThatStartsDuringTheMarkOfAnOpenRunIsCanceledWithIt(t *testing.T) {
	t.Parallel()

	h, engine, client, run, done := openItemRun(t)

	status := startJobDuringCancel(t, h, run, []string{frameOwnersLock, frameMarkWrite, frameAttributeWrite}, func() error { return engine.cancelRun(testProject, spawnedRun{Item: testItem, Run: run}) })

	assert.Equal(t, dbos.WorkflowStatusCancelled, status, "the cancel of a swarm marked the run under the owners lock before it canceled the run and the job that started during the mark")
	endsMarked(t, client, run)
	endsAfterTheCancel(t, h, done)
}

func TestSuperseded_ABuildJobThatStartsDuringTheCancelOfTheOldGateIsCanceledWithIt(t *testing.T) {
	t.Parallel()

	gated := newSupersedeGate("")
	h, engine := supersedeEngine(t, gated, "A")

	old := queueHostGate(engine, testProject, testItem, "A", "box")

	waitOn(t, startsOfRun(t, engine, gated, 1))
	setHead(h, "B")

	gates, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(exclusiveName), dbos.WithFilterStatus(dbos.WorkflowStatusPending))
	require.NoError(t, err)
	require.Len(t, gates, 1, "only the gate of the old head runs")

	stop := func() error {
		if stopped := engine.stopSuperseded(t.Context(), ExclusiveInput{Kind: kindGate, Project: testProject, Item: testItem, Tip: "B"}); len(stopped) != 1 {
			return errNoOldGate
		}

		return nil
	}

	status := startJobDuringCancel(t, h, gates[0].ID, []string{frameCancelWrite, frameBeginTx}, stop)

	assert.Equal(t, dbos.WorkflowStatusCancelled, status, "the cancel of the old gate reached the job that started while it listed the children of the gate")
	require.ErrorIs(t, endsAfterTicks(t, h, old).err, errSuperseded)
	close(gated.release)
}

func TestGoroutineID_IsTheNumberOnTheFirstLineOfTheStack(t *testing.T) {
	t.Parallel()

	id := goroutineID()

	_, err := strconv.Atoi(id)
	require.NoError(t, err)
	assert.False(t, waitsForTheStoreLock(id, frameCancelWrite, frameBeginTx)(), "this goroutine runs no cancel")
}

package flow

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// handCanceledChild runs a parent whose command fails after the user canceled child 23 by hand. It returns a client that is not
// in a move, and the id of the canceled child.
func handCanceledChild(t *testing.T) (*Client, string) {
	t.Helper()

	h := newHarness(t)

	var (
		failing atomic.Bool
		once    sync.Once
	)

	failing.Store(true)

	held := make(chan struct{})

	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		switch {
		case request.Item == "23" && failing.Load():
			once.Do(func() { close(held) })
			receive(t, ctx.Done())

			return ctx.Err()
		case request.Item == testItem && failing.Load():
			return errFake
		}

		return nil
	}

	engine := h.engine(t)
	client := h.client(t, testVersion)

	canceled := make(chan error, 1)

	go func() {
		receive(t, held)
		canceled <- handCancel(client, "23")
	}()

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, afterFails), modeOff())
	require.ErrorIs(t, err, errFake)
	require.NoError(t, receive(t, canceled))

	last, found, err := latestRun(viewOf(engine.ctx, engine.dir), "23")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, dbos.WorkflowStatusCancelled, last.Status.Status)

	failing.Store(false)

	return client, last.Status.ID
}

func TestReopenChild_APlainResumeLeavesAHandCanceledItemRunCanceled(t *testing.T) {
	t.Parallel()

	client, id := handCanceledChild(t)

	reopened, err := client.reopenChild(id, nil, nil)
	require.NoError(t, err)
	assert.False(t, reopened, "a resume without a move keeps a run that the user canceled")

	row, err := client.row(id)
	require.NoError(t, err)
	assert.Equal(t, dbos.WorkflowStatusCancelled, row.Status)
}

func TestReopenChild_AMoveGoesBackToAHandCanceledItemRunAndLeavesItToTheRun(t *testing.T) {
	t.Parallel()

	client, id := handCanceledChild(t)

	reopened, err := client.reopenChild(id, nil, nil, dbos.WithRewindApplicationVersion(testVersion))
	require.NoError(t, err)
	assert.True(t, reopened, "a move goes back to the step of every canceled item run")

	row, err := client.row(id)
	require.NoError(t, err)
	assert.Equal(t, dbos.WorkflowStatusCancelled, row.Status, "the run opens the item run where it starts it")
}

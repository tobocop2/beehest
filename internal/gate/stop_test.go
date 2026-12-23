package gate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// endedContext is a context that ended with the cause.
func endedContext(cause error) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)

	return ctx
}

func TestRun_ACanceledHostGateStopsItsHostJobWithAContextThatStillWorks(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{stopOnContext: true}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(endedContext(gate.ErrCanceled), hostRequest(hostProject()))

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []model.JobID{"job-7"}, remote.canceled)
	require.NoError(t, remote.cancelCtxErr, "the stop must not run under the context that ended")
}

func TestRun_AHostJobThatCannotBeStoppedIsNamedInTheError(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{stopOnContext: true, cancelErr: errors.New("ssh down")}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(endedContext(gate.ErrCanceled), hostRequest(hostProject()))

	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "job-7")
	require.ErrorContains(t, err, "ssh down")
}

func TestRun_AContextThatEndsWithNoCancelLeavesTheHostJob(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{stopOnContext: true}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(endedContext(nil), hostRequest(hostProject()))

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, remote.canceled)
}

func TestRun_AFailedJobWhoseLogReadIsCutGivesNoVerdict(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{state: model.JobFailed}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(endedContext(nil), hostRequest(hostProject()))

	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "read the log of the gate")
}

func TestRun_AHostGateThatEndsOnItsOwnStopsNoJob(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{state: model.JobSucceeded, stopOnContext: true}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(context.Background(), hostRequest(hostProject()))

	require.NoError(t, err)
	assert.Empty(t, remote.canceled)
}

func TestSubmit_TheKeyOfTheHostJobHoldsTheCallTheHeadAndTheGate(t *testing.T) {
	t.Parallel()

	keyOf := func(change func(*gate.Request), head string) string {
		remote := &fakeRemote{}
		request := hostRequest(hostProject())
		request.JobKey = "run-1:4"
		change(&request)

		_, err := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(head)}}, remote).Submit(context.Background(), request)
		require.NoError(t, err)
		require.Len(t, remote.submitted, 1)

		return remote.submitted[0].Key
	}
	same := func(*gate.Request) {}
	first := keyOf(same, headA)

	assert.Equal(t, first, keyOf(same, headA), "the same call for the same gate at the same head finds its job")
	assert.Equal(t, first, keyOf(func(r *gate.Request) { r.Dir = "/other" }, headA), "a gate with a digest does not depend on the folder")
	assert.NotEqual(t, first, keyOf(same, headB), "another head gets a job of its own")
	assert.NotEqual(t, first, keyOf(func(r *gate.Request) { r.JobKey = "run-1:5" }, headA), "another call gets a job of its own")
	assert.NotEqual(t, first, keyOf(func(r *gate.Request) { r.Project.Gate = "make other" }, headA), "another command gets a job of its own")
	assert.NotEqual(t, first, keyOf(func(r *gate.Request) { r.BaseSHA = headB }, headA), "another base commit gets a job of its own")
	assert.Empty(t, keyOf(func(r *gate.Request) { r.JobKey = "" }, headA), "a call with no key starts a new job each time")
}

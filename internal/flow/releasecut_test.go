package flow

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// freedBeats answers a renewal of a claim that the lifecycle already released as the claim store does: the holder holds no claim.
type freedBeats struct {
	*fakeBeats
	life *fakeLifecycle
}

func (b freedBeats) Beat(ctx context.Context, project, owner string) (string, error) {
	b.life.mu.Lock()
	freed := slices.Contains(b.life.released, owner)
	b.life.mu.Unlock()

	if freed {
		return "heartbeat for " + owner + " failed: the holder holds no claim", nil
	}

	return b.fakeBeats.Beat(ctx, project, owner)
}

func TestRelease_ARunWhoseWorktreeRemovalFailedAndWhoseReleaseWasCutFinishesOnTheNextEngine(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.trees.err = errFake
	deps := h.deps()
	deps.Beats = freedBeats{fakeBeats: h.beats, life: h.life}

	first, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, first.Launch())
	t.Cleanup(func() { require.NoError(t, first.Shutdown(t.Context())) })

	// The removal of the worktree fails and records its error, then the stop cuts the release that follows it.
	h.life.onRelease = sync.OnceFunc(func() {
		go func() { assert.NoError(t, first.Shutdown(t.Context())) }()

		<-first.ctx.Done()
	})

	done := runInBackground(first, testItem)

	require.Error(t, receive(t, done).err)
	require.NoError(t, first.Shutdown(t.Context()))

	second := engineOn(t, h, deps)
	handle, err := dbos.RetrieveWorkflow[ItemResult](second.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, handle)

	assert.NotContains(t, fmt.Sprint(err), errClaimLost.Error(), "a failed removal is a recorded step: the replay renews no claim")
	assert.Len(t, h.life.released, 2, "the second engine releases the claim again after the failed removal")
}

func TestRelease_AStoreThatCannotBeReadEndsTheRunAndSkipsNoRenewal(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	a := &attempt{id: "item-12-r1", in: ItemInput{Item: testItem, Project: testProject}}

	released, err := engine.reachedRelease(a, claimTake{owner: testOwner + testItem})
	require.ErrorContains(t, err, "read the steps of item-12-r1")
	assert.False(t, released, "a read that failed does not say the run reached its release")

	err = engine.trustClaim(t.Context(), a, claimTake{owner: testOwner + testItem})
	require.ErrorContains(t, err, "read the steps of item-12-r1", "the run reports the failure and starts no replay")
	assert.Empty(t, h.beats.calls, "the failed read starts no renewal either")
}

func TestRelease_ATickDuringTheReplayOfAFreedClaimRenewsNothingAndLosesNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	a := &attempt{id: "item-12-r1", in: ItemInput{Item: testItem, Project: testProject}, cancel: func() {}}

	forget := engine.holds.hold(a, testProject, testOwner+testItem)
	defer forget()

	engine.holds.freed(a)
	engine.trust(a, engine.deps.Clock.now(), engine.deps.Clock.wall())

	engine.beatClaims()

	assert.Empty(t, h.beats.calls, "the tick does not renew a claim that its own release freed")

	_, _, reason, _ := engine.holds.distrust(a.id, engine.deps.Clock)
	assert.Empty(t, reason, "the run still trusts the claim for the replay")
}

func TestRelease_ARunWhoseReleaseWasCutByAnEngineStopFinishesOnTheNextEngine(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	deps := h.deps()
	deps.Beats = freedBeats{fakeBeats: h.beats, life: h.life}

	first, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, first.Launch())
	t.Cleanup(func() { require.NoError(t, first.Shutdown(t.Context())) })

	// The engine stops inside the release: the claim is freed, and the library records no result for the cut step.
	h.life.onRelease = sync.OnceFunc(func() {
		go func() { assert.NoError(t, first.Shutdown(t.Context())) }()

		<-first.ctx.Done()
	})

	done := runInBackground(first, testItem)

	require.Error(t, receive(t, done).err, "the stopped engine ends the call and leaves the run open")
	require.NoError(t, first.Shutdown(t.Context()))

	second := engineOn(t, h, deps)
	handle, err := dbos.RetrieveWorkflow[ItemResult](second.ctx, testRun)
	require.NoError(t, err, "the launch of the second engine recovers the open run")

	_, err = resultOfHandle(t, handle)

	require.NoError(t, err, "the run does not renew a claim that its own release freed")
	assert.Len(t, h.life.released, 2, "the second engine releases again: the first release has no record")
}

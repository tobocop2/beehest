package flow

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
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

	_, err = resultOfHandle(t, second.ctx, handle)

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

	_, err = resultOfHandle(t, second.ctx, handle)

	require.NoError(t, err, "the run does not renew a claim that its own release freed")
	assert.Len(t, h.life.released, 2, "the second engine releases again: the first release has no record")
}

// removeHook runs before the git calls that remove a worktree.
type removeHook struct {
	proc.Runner
	before func(ctx context.Context)
}

func (h removeHook) Run(ctx context.Context, args []string) model.CommandResult {
	if len(args) > 1 && args[0] == "worktree" && args[1] == "remove" {
		h.before(ctx)
	}

	return h.Runner.Run(ctx, args)
}

// hookedTrees runs before as the git call that removes the worktree starts.
type hookedTrees struct {
	fakeTrees
	before func(ctx context.Context)
}

func (h hookedTrees) Git(dir string) proc.Runner {
	return removeHook{Runner: h.fakeTrees.Git(dir), before: h.before}
}

// waitingTrees holds the clone lock of the worktree for a caller that waits until its context ends.
type waitingTrees struct {
	*fakeTrees
	waiting chan struct{}
}

func (w waitingTrees) WithTree(ctx context.Context, _, _ string, _ func(dir string)) error {
	close(w.waiting)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(releaseSlack):
		return errFake
	}
}

func TestRelease_AStopOfTheEngineAsTheWorktreeGoesDoesNotCutTheRemoval(t *testing.T) {
	t.Parallel()

	r := newRepos(t)
	h := newHarness(t)
	h.trees.dir = r.tree

	var first *Engine

	deps := h.deps()
	deps.Trees = hookedTrees{fakeTrees: *h.trees, before: func(ctx context.Context) {
		go func() { assert.NoError(t, first.Shutdown(context.WithoutCancel(ctx))) }()

		<-first.ctx.Done()
	}}

	first, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, first.Launch())
	t.Cleanup(func() { require.NoError(t, first.Shutdown(t.Context())) })

	_ = receive(t, runInBackground(first, testItem))

	assert.NoDirExists(t, r.tree, "the stop reached the engine before git worktree remove ran, and the removal still went through")
}

func TestRelease_AStopOfTheEngineWhileTheCloneLockIsWaitedForEndsTheWaitAndShutdownSucceeds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	waiting := make(chan struct{})
	deps := h.deps()
	deps.Trees = waitingTrees{fakeTrees: h.trees, waiting: waiting}

	engine := engineOn(t, h, deps)
	done := runInBackground(engine, testItem)

	receive(t, waiting)

	require.NoError(t, engine.Shutdown(t.Context()), "the wait for the clone lock ends at the stop, and the engine stops with no open workflow")
	require.Error(t, receive(t, done).err)
}

// boundSeeingTrees records the deadline of the context that reads the branches of the remote, which is the bounded context of the release.
type boundSeeingTrees struct {
	hookedTrees
	bound *time.Time
}

func (b boundSeeingTrees) Heads(ctx context.Context, project string) (string, error) {
	*b.bound, _ = ctx.Deadline()

	return b.hookedTrees.Heads(ctx, project)
}

func TestRemoveTree_TheRemovalOutlivesTheCancelAndKeepsTheDeadlineOfTheBoundedContext(t *testing.T) {
	t.Parallel()

	r := newRepos(t)
	ctx, cancel := context.WithCancel(t.Context())

	var (
		bound, removal time.Time
		seen           error
		hasDeadline    bool
	)

	trees := boundSeeingTrees{bound: &bound, hookedTrees: hookedTrees{fakeTrees: fakeTrees{dir: r.tree}, before: func(c context.Context) {
		cancel()

		seen = c.Err()
		removal, hasDeadline = c.Deadline()
	}}}

	kept, err := ReleaseDeps{Trees: trees}.removeTree(ctx, testProject, testItem, noOtherRun)

	require.NoError(t, err)
	assert.Empty(t, kept)
	assert.NoDirExists(t, r.tree)
	require.NoError(t, seen, "the cancel reached the git call that removes the worktree")
	require.True(t, hasDeadline, "the git call that removes the worktree has no limit")
	assert.True(t, bound.Equal(removal), "the limit of the removal is not the limit of the release: %v against %v", removal, bound)
}

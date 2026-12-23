package flow

import (
	"context"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// checkedTrees runs a function of the test one time inside the git checks of a give-back: when the give-back reads the branches of the remote.
type checkedTrees struct {
	*fakeTrees

	during atomic.Pointer[func()]
}

func (c *checkedTrees) Heads(ctx context.Context, project string) (string, error) {
	if during := c.during.Swap(nil); during != nil {
		(*during)()
	}

	return c.fakeTrees.Heads(ctx, project)
}

// failedRig is an item whose run failed and gave its claim back. Its worktree stayed, because its last commit was on no remote branch then. The commit is pushed now,
// so a give-back removes the worktree. The workflow file has one more step now, so a resume on this file runs the failed agent step again. That agent waits until the
// test ends, so the resumed run stays open.
type failedRig struct {
	h      *harness
	engine *Engine
	client *Client
	trees  *checkedTrees
	tree   string
}

func newFailedRig(t *testing.T, database config.Database) *failedRig {
	t.Helper()

	r := newRepos(t)
	commitIn(t, r.tree, "late")

	h := newHarness(t)
	h.opts.Database = database

	if database.Postgres() {
		h.fresh(t)
	}

	h.trees.dir = r.tree
	h.agents.err = errFake

	rig := &failedRig{h: h, trees: &checkedTrees{fakeTrees: h.trees}, tree: r.tree}

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)

	engine.deps.Trees = rig.trees
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	_, err = engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "fake failure")
	require.DirExists(t, r.tree, "control: the failed run keeps a worktree with a commit that is on no remote branch")
	require.Equal(t, []string{testOwner + testItem}, h.life.releasedBy(), "control: the failed run gave its claim back")

	gitIn(t, r.tree, "push", "origin", "item-12")
	h.flowIs(t, defaultFlow+"    now()\n")

	gate := make(chan struct{})

	h.agents.mu.Lock()
	h.agents.err, h.agents.gate = nil, gate
	h.agents.mu.Unlock()
	t.Cleanup(func() { close(gate) })

	rig.engine, rig.client = engine, h.client(t, testVersion)

	return rig
}

// inChecks sets the function that runs inside the git checks of the next give-back.
func (r *failedRig) inChecks(during func()) { r.trees.during.Store(&during) }

// giveBackEnds sends ticks until the run holds no cancel mark: a give-back clears it last.
func (r *failedRig) giveBackEnds(t *testing.T) {
	t.Helper()

	waitOn(t, condition(func() bool {
		r.h.tick(t)

		return !markedOn(t, r.client.flow, testRun)
	}))
}

// requireResumedRunHoldsItsWorktree asserts that the resumed run has its worktree and its claim, and that it goes on to its agent.
func (r *failedRig) requireResumedRunHoldsItsWorktree(t *testing.T) {
	t.Helper()

	require.DirExists(t, r.tree, "the give-back removed the worktree of the open run")
	waitOn(t, conditionOf(runOfClient(t, r.client), func() bool { return r.h.agents.running() == 1 }))
	assert.DirExists(t, r.tree, "the agent of the resumed run works in the worktree")
	assert.NotContains(t, r.h.life.releasedBy(), testOwner+testItem+"#2", "the give-back released the claim of the resumed run")
}

// giveBackCases are the two ways that a tick finds a canceled run: as a run that this engine executed, and by its cancel mark only.
func giveBackCases() map[string]func(t *testing.T, r *failedRig) {
	return map[string]func(t *testing.T, r *failedRig){
		"a_run_that_this_engine_executed": func(*testing.T, *failedRig) {},
		"a_run_that_this_engine_did_not_execute": func(t *testing.T, r *failedRig) {
			t.Helper()
			r.h.tick(t)
			require.Empty(t, r.engine.cancels.attempts(), "a tick drops the attempt of a run that ended")
		},
	}
}

func TestGiveBack_AResumeDuringItsGitChecksKeepsTheWorktreeOfTheOpenRun(t *testing.T) {
	t.Parallel()

	for name, prepare := range giveBackCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				r := newFailedRig(t, database)
				prepare(t, r)

				resumed := make(chan error, 1)
				r.inChecks(func() { resumed <- r.client.ResumeOnThisFile(testItem) })

				require.NoError(t, r.client.Cancel(testItem))
				r.h.tick(t)
				require.NoError(t, receive(t, resumed), "the claim of a failed run is free, so the resume takes the item")

				r.giveBackEnds(t)
				r.requireResumedRunHoldsItsWorktree(t)
			})
		})
	}
}

func TestGiveBack_APlainResumeDuringItsGitChecksKeepsTheWorktreeOfTheRunThatFailsAgain(t *testing.T) {
	t.Parallel()

	r := newFailedRig(t, config.Database{})

	resumed := make(chan error, 1)
	r.inChecks(func() { resumed <- r.client.Resume(testItem) })

	require.NoError(t, r.client.Cancel(testItem))
	r.h.tick(t)
	require.NoError(t, receive(t, resumed))

	r.giveBackEnds(t)
	waitForFailed(t, r.client, testRun)
	assert.DirExists(t, r.tree, "the replay of the recorded failure ends the run again, and a failed run keeps its worktree for the next resume")
}

func TestGiveBack_ACanceledRunThatNobodyResumesGivesItsWorktreeBack(t *testing.T) {
	t.Parallel()

	for name, prepare := range giveBackCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newFailedRig(t, config.Database{})
			prepare(t, r)

			require.NoError(t, r.client.Cancel(testItem))
			r.giveBackEnds(t)

			assert.NoDirExists(t, r.tree)
			assert.Equal(t, []string{testOwner + testItem, testOwner + testItem}, r.h.life.releasedBy(), "the failed run and the give-back each release the claim once")
		})
	}
}

func TestGiveBack_ALaterCancelInItsGitChecksLeavesTheWorktreeToTheNextGiveBack(t *testing.T) {
	t.Parallel()

	r := newFailedRig(t, config.Database{})

	again := make(chan error, 2)
	r.inChecks(func() {
		again <- r.client.ResumeOnThisFile(testItem)

		again <- r.client.Cancel(testItem)
	})

	require.NoError(t, r.client.Cancel(testItem))

	cut := r.engine.cancels.cancel(r.engine.cancels.attempts())
	require.Len(t, cut, 1)
	r.engine.giveBackWhenEnded(cut[0], nil)

	require.NoError(t, receive(t, again), "the resume")
	require.NoError(t, receive(t, again), "the later cancel")
	assert.DirExists(t, r.tree, "the give-back of the first cancel leaves the worktree of the resumed run")

	mark, set := markOn(t, r.client.flow, testRun)
	require.True(t, set, "the mark of the later cancel stays")
	require.Equal(t, testOwner+testItem+"#2", mark.Owner)

	r.giveBackEnds(t)
	assert.NoDirExists(t, r.tree, "the give-back of the later cancel removes the worktree")
	assert.Contains(t, r.h.life.releasedBy(), testOwner+testItem+"#2", "the give-back of the later cancel releases its claim")
}

// stopInChecks cancels the run and ends its give-back inside the git checks, with no step after it, as a hard stop of the engine does. Then the engine is gone.
func (r *failedRig) stopInChecks(t *testing.T) {
	t.Helper()

	require.NoError(t, r.client.Cancel(testItem))

	cut := r.engine.cancels.cancel(r.engine.cancels.attempts())
	require.Len(t, cut, 1)

	r.inChecks(runtime.Goexit)

	stopped := make(chan struct{})

	go func() {
		defer close(stopped)

		r.engine.giveBackWhenEnded(cut[0], nil)
	}()

	receive(t, stopped)
	require.NoError(t, r.engine.Shutdown(t.Context()))
	require.DirExists(t, r.tree, "control: the give-back stopped before the removal")
	require.True(t, markedOn(t, r.client.flow, testRun), "control: the cancel mark outlives the engine")
}

func TestGiveBack_AnEngineThatStoppedInItsGitChecksGivesTheWorktreeBackAtTheNextStart(t *testing.T) {
	t.Parallel()

	r := newFailedRig(t, config.Database{})
	r.stopInChecks(t)

	r.h.engine(t)

	assert.NoDirExists(t, r.tree)
	assert.False(t, markedOn(t, r.client.flow, testRun), "the start clears the mark")
	assert.Equal(t, []string{testOwner + testItem, testOwner + testItem}, r.h.life.releasedBy(), "the failed run and the start each release the claim once")
}

func TestGiveBack_AResumeAfterAnEngineStoppedInItsGitChecksKeepsTheWorktreeAtTheNextStart(t *testing.T) {
	t.Parallel()

	r := newFailedRig(t, config.Database{})
	r.stopInChecks(t)
	require.NoError(t, r.client.ResumeOnThisFile(testItem))

	r.h.engine(t)

	r.requireResumedRunHoldsItsWorktree(t)
	assert.False(t, markedOn(t, r.client.flow, testRun), "the start drops the mark of a resumed run")
}

func TestGiveBack_ARunThatEndsOnAReplayMismatchGivesItsOwnWorktreeBack(t *testing.T) {
	t.Parallel()

	r := newRepos(t)
	h := newHarness(t)
	h.trees.dir = r.tree
	file := onThisFileRun(t, h, guardFlow)

	acc933Write(t, file, strings.Replace(guardFlow, "def main(item):\n", "def main(item):\n    now()\n", 1))
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))
	require.DirExists(t, r.tree, "control: the run that waits keeps its worktree")

	last := acc933Last(t, h.engine(t), func(r run) bool { return r.terminal() })

	require.ErrorContains(t, last.Status.Error, "does not fit the finished steps", "control: the run ended on the mismatch")
	assert.NoDirExists(t, r.tree, "the run is open while it gives its own worktree back, and it is no other user of it")
}

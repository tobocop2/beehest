package flow

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tobocop2/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// errNoTree is the error of the agent runner of the CLI for an item with no worktree.
var errNoTree = errors.New("the item has no worktree to run the agent in")

// drop removes the worktree, as the release of a failed run removes a clean and pushed one.
func (l *lateFolder) drop() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.made = false
}

// resumeOrder sets which of the resumed run and its reopened phase reaches the worktree first, once armed is set.
// With phaseFirst, an Ensure of the run waits until the agent returned. Without it, the agent and an Ensure of the phase wait until the run made the tree.
type resumeOrder struct {
	run        string
	late       *lateFolder
	phaseFirst bool
	armed      atomic.Bool
	agentDone  chan struct{}
	runMade    chan struct{}
	doneOnce   sync.Once
	madeOnce   sync.Once
}

func newResumeOrder(run string, late *lateFolder, phaseFirst bool) *resumeOrder {
	return &resumeOrder{run: run, late: late, phaseFirst: phaseFirst, agentDone: make(chan struct{}), runMade: make(chan struct{})}
}

// fromRun reports whether ctx is the context of the item run, and not of one of its phases.
func fromRun(ctx context.Context, run string) bool {
	step, ok := ctx.(dbos.Context)

	return ok && workflowID(step) == run
}

// ensure is the hook of the Ensure calls of the fake trees.
func (o *resumeOrder) ensure(ctx context.Context) error {
	if !o.armed.Load() {
		return nil
	}

	switch run := fromRun(ctx, o.run); {
	case o.phaseFirst && run:
		return waitClosed(ctx, o.agentDone)
	case run:
		// The fake makes the tree after the hook, so the hook makes it first and the side that waits finds it.
		o.late.make()
		o.madeOnce.Do(func() { close(o.runMade) })
	case !o.phaseFirst:
		return waitClosed(ctx, o.runMade)
	}

	return nil
}

// waitClosed waits until ch is closed or ctx ends.
func waitClosed(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// treeAgents looks the worktree of the item up before the agents of the harness run, and fails with no worktree, as the agent runner of the CLI does.
type treeAgents struct {
	inner *fakeAgents
	trees *fakeTrees
	order *resumeOrder
}

func (a *treeAgents) Run(ctx context.Context, request AgentRequest) (agent.Result, error) {
	if a.order.armed.Load() {
		defer a.order.doneOnce.Do(func() { close(a.order.agentDone) })

		if !a.order.phaseFirst {
			if err := waitClosed(ctx, a.order.runMade); err != nil {
				return agent.Result{}, err
			}
		}
	}

	dir, err := a.trees.Path(ctx, request.Project, request.Item)
	if err != nil {
		return agent.Result{}, err
	}

	if dir == "" {
		return agent.Result{}, errNoTree
	}

	return a.inner.Run(ctx, request)
}

func TestResume_APhaseWhoseWorktreeTheReleaseRemovedRunsItsAgentInAWorktreeInEitherOrder(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		phaseFirst bool
	}{
		{name: "the_phase_starts_before_the_run", phaseFirst: true},
		{name: "the_run_starts_before_the_phase", phaseFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			late := &lateFolder{dir: harness.trees.dir}
			order := newResumeOrder(runID(testItem, 1), late, tc.phaseFirst)
			harness.trees = &fakeTrees{late: late, ensureHook: order.ensure}
			harness.agents.err = errFake
			engine := launchedWith(t, harness, func(deps *Deps) {
				deps.Agents = &treeAgents{inner: harness.agents, trees: harness.trees, order: order}
			})

			_, err := engine.Run(testItem, testProject)
			require.ErrorContains(t, err, errFake.Error())

			started := len(harness.agents.seen())

			harness.agents.mu.Lock()
			harness.agents.err = nil
			harness.agents.mu.Unlock()

			late.drop()
			order.armed.Store(true)

			result, err := resultOfHandle(t, resumeRun(t, engine, harness.client(t, testVersion)))

			require.NoError(t, err, "the reopened phase found the worktree of the item")
			assert.Equal(t, ItemResult{Item: testItem}, result)
			assert.Greater(t, len(harness.agents.seen()), started, "the agent of the reopened phase ran in the worktree")
		})
	}
}

func TestPhase_AWorktreeThatCannotBeMadeEndsThePhaseBeforeTheAgentStarts(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.trees.ensureHook = func(ctx context.Context) error {
		if fromRun(ctx, runID(testItem, 1)) {
			return nil
		}

		return errFake
	}

	_, err := harness.engine(t).Run(testItem, testProject)

	require.ErrorContains(t, err, "find the folder of item "+testItem)
	require.ErrorContains(t, err, errFake.Error())
	assert.Empty(t, harness.agents.seen(), "the phase asked for the worktree before the agent")
}

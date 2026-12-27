package flow

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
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

// resumeOrder makes the agent and an Ensure of the phase wait until the resumed run made the worktree, once armed is set.
// With hold, an Ensure of the run closes held and waits until the test closes goOn.
type resumeOrder struct {
	run      string
	late     *lateFolder
	hold     bool
	armed    atomic.Bool
	held     chan struct{}
	goOn     chan struct{}
	runMade  chan struct{}
	heldOnce sync.Once
	madeOnce sync.Once
}

func newResumeOrder(run string, late *lateFolder, hold bool) *resumeOrder {
	return &resumeOrder{run: run, late: late, hold: hold, held: make(chan struct{}), goOn: make(chan struct{}), runMade: make(chan struct{})}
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

	if !fromRun(ctx, o.run) {
		return waitClosed(ctx, o.runMade)
	}

	if o.hold {
		o.heldOnce.Do(func() { close(o.held) })

		if err := waitClosed(ctx, o.goOn); err != nil {
			return err
		}
	}

	// The fake makes the tree after the hook, so the hook makes it first and the side that waits finds it.
	o.late.make()
	o.madeOnce.Do(func() { close(o.runMade) })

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
		if err := waitClosed(ctx, a.order.runMade); err != nil {
			return agent.Result{}, err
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

func TestResume_APhaseWhoseWorktreeTheReleaseRemovedRunsItsAgentInTheWorktreeThatTheRunMakesFirst(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		hold bool
	}{
		{name: "the_run_is_slow_to_make_it", hold: true},
		{name: "the_run_makes_it_at_once", hold: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			late := &lateFolder{dir: harness.trees.dir}
			order := newResumeOrder(runID(testItem, 1), late, tc.hold)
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

			handle := resumeRun(t, engine, harness.client(t, testVersion))

			if tc.hold {
				receive(t, order.held)
				assert.Zero(t, phaseCount(t, engine, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusPending), "the run queues no phase before it has its worktree")
				close(order.goOn)
			}

			result, err := resultOfHandle(t, engine.ctx, handle)

			require.NoError(t, err, "the new phase found the worktree of the item")
			assert.Equal(t, ItemResult{Item: testItem}, result)
			assert.Greater(t, len(harness.agents.seen()), started, "the agent of the new phase ran in the worktree")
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

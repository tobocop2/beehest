package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/claim"
)

// realTree gives the item of the harness a real worktree that a give-back removes.
func realTree(t *testing.T, h *harness) string {
	t.Helper()

	r := newRepos(t)
	h.trees.dir = r.tree

	return r.tree
}

// leaveAgent records a process that runs as an agent of the test item that an earlier engine left, and returns its id and its row.
func leaveAgent(t *testing.T, stateDir string) (int, groupRow) {
	t.Helper()

	pid := startSleeper(t)
	row := leftRow(t, pid)
	row.item = testItem

	require.NoError(t, (&groups{path: groupsFile(stateDir), rows: []groupRow{row}}).write())

	return pid, row
}

// stopAgent kills the process and waits for its end.
func stopAgent(t *testing.T, pid int) {
	t.Helper()

	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))
	requireDies(t, pid)
}

// stores makes a harness for each store of the workflow runs.
func stores() map[string]func(*testing.T) *harness {
	return map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness}
}

// openRunWithNoEngine leaves the test item with an open run that holds its claim, and no engine.
func openRunWithNoEngine(t *testing.T, h *harness) {
	t.Helper()

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	startOpenRun(t, h, engine, testItem, testProject)
	waitOn(t, condition(func() bool { return asks(engine, testRun) }))
	require.NoError(t, engine.Shutdown(t.Context()))
}

// deafEngine is an engine whose agents ignore the end of their context, so each one lives until the test calls the function that it returns.
func deafEngine(t *testing.T, h *harness) (*Engine, func()) {
	t.Helper()

	gate := make(chan struct{})
	h.agents.gate = gate
	engine := launchedWith(t, h, func(deps *Deps) {
		deps.Agents = agentFunc(func(ctx context.Context, request AgentRequest) (agent.Result, error) {
			return h.agents.Run(context.WithoutCancel(ctx), request)
		})
	})
	end := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(end)

	return engine, end
}

func TestCancel_TheItemStaysWhileTheAgentOfTheCanceledRunStillRuns(t *testing.T) {
	t.Parallel()

	shown := &safeBuffer{}
	h := newHarness(t)
	h.opts.Progress = shown
	h.jobStop = time.Second
	tree := realTree(t, h)
	engine, endAgent := deafEngine(t, h)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)
	waitOn(t, waiting[struct{}]{what: "the agent to start", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, h.agents.running() == 1, nil }})

	require.NoError(t, client.Cancel(testItem))
	h.tick(t)
	require.Error(t, receive(t, done).err)

	assert.Never(t, func() bool { return countOf(h.life.seen(), "release") > 0 }, 3*time.Second, 20*time.Millisecond, "the claim stays while the agent runs")
	require.Equal(t, 1, h.agents.running(), "the agent lives past the stop limit")
	assert.DirExists(t, tree)
	assert.True(t, markedOn(t, client.flow, testRun), "the mark of the cancel stays, so the item goes back later")
	assert.NotEmpty(t, h.beats.seen(), "the claim of the held run is renewed")

	told := "run item-12-r1 is canceled, and the agent of item 12 in run item-12-r1 still runs. The worktree and the claim of item 12 stay until that process ends. Stop the process of that agent"
	assert.Equal(t, 1, strings.Count(shown.String(), told), "the terminal says it once: %s", shown.String())

	endAgent()

	waitOn(t, condition(func() bool { return !markedOn(t, client.flow, testRun) }))
	assert.Equal(t, []string{"owner-12"}, h.life.releasedBy())
	assert.NoDirExists(t, tree)
}

func TestSweepCancels_TheItemOfALeftAgentGoesBackAfterTheAgentEnds(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			shown := &safeBuffer{}
			h := open(t)
			h.opts.Progress = shown
			tree := realTree(t, h)
			cancelAndStop(t, h, testItem)

			engine := h.opened(t)
			pid, row := leaveAgent(t, engine.dir)
			engine.procs.rows = []groupRow{row}
			told := fmt.Sprintf("run item-12-r1 is canceled, and an agent of item 12 that an earlier start of beehest left still runs. The worktree and the claim of item 12 stay until that process ends. Stop the process of that agent (process %d) to free them", pid)
			mark, set := markOn(t, engine.ctx, testRun)
			require.True(t, set)

			engine.sweepOne(t.Context(), mark.attempt(testRun), false)
			engine.sweepOne(t.Context(), mark.attempt(testRun), false)

			assert.Equal(t, 1, strings.Count(shown.String(), told), "a tick says it once: %s", shown.String())
			assert.Empty(t, h.life.releasedBy())
			assert.DirExists(t, tree)

			engine.sweepCancels()

			assert.Equal(t, 2, strings.Count(shown.String(), told), "a start says it again")

			stopAgent(t, pid)
			engine.sweepCancels()

			assert.Equal(t, []string{"owner-12"}, h.life.releasedBy())
			assert.NoDirExists(t, tree)
			assert.False(t, markedOn(t, engine.ctx, testRun))
		})
	}
}

func TestSweepCancels_TheClaimOfAHeldRunGoesBackAlsoAfterANewerRunStarted(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	cancelAndStop(t, h, testItem)

	engine := h.engine(t)
	waitOn(t, condition(func() bool { return len(h.life.releasedBy()) == 1 }))

	h.agents.gate = make(chan struct{})
	done := runInBackground(engine, testItem)
	t.Cleanup(func() {
		close(h.agents.gate)
		receive(t, done)
	})
	waitOn(t, condition(func() bool { return h.agents.running() == 1 }))

	held := itemMark()
	held.Held = true
	require.NoError(t, markCancel(engine.ctx, testRun, held))

	engine.sweepCancels()

	assert.False(t, markedOn(t, engine.ctx, testRun))
	assert.Equal(t, []string{"owner-12", "owner-12"}, h.life.releasedBy(), "the claim of the older run goes back")
	assert.Equal(t, 1, h.agents.running(), "the agents of the newer run keep running")
}

func TestCancel_WithNoEngineTheItemOfALeftAgentStays(t *testing.T) {
	t.Parallel()

	for store, open := range stores() {
		t.Run(store, func(t *testing.T) {
			t.Parallel()

			shown := &safeBuffer{}
			h := open(t)
			h.opts.Progress = shown
			tree := realTree(t, h)
			openRunWithNoEngine(t, h)

			client := h.client(t, testVersion)
			pid, _ := leaveAgent(t, client.dir)

			require.NoError(t, client.Cancel(testItem))

			assert.Contains(t, shown.String(), fmt.Sprintf("Stop the process of that agent (process %d) to free them. The next beehest run stops that process if it can, and gives them back", pid))
			assert.Empty(t, h.life.releasedBy())
			assert.DirExists(t, tree)
			assert.NotEmpty(t, h.beats.seen())
			mark, set := markOn(t, client.flow, testRun)
			require.True(t, set)
			assert.True(t, mark.Held)

			stopAgent(t, pid)
			h.engine(t)

			waitOn(t, condition(func() bool { return !markedOn(t, client.flow, testRun) }))
			assert.Equal(t, []string{"owner-12"}, h.life.releasedBy())
			assert.NoDirExists(t, tree)
		})
	}
}

func TestCancel_WithNoEngineAProcessFileThatCannotBeReadKeepsTheItem(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	openRunWithNoEngine(t, h)

	client := h.client(t, testVersion)
	require.NoError(t, os.RemoveAll(groupsFile(client.dir)))
	require.NoError(t, os.Mkdir(groupsFile(client.dir), 0o750))

	require.ErrorContains(t, client.Cancel(testItem), "read the agent process file")
	assert.Empty(t, h.life.releasedBy())
}

func TestResume_AHeldClaimNamesTheProcessOfTheAgent(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	cancelAndStop(t, h, testItem)

	client := h.client(t, testVersion)
	pid, _ := leaveAgent(t, client.dir)
	h.life.failing["claim"] = true
	h.life.failErr = &claim.Error{Code: claim.CodeHeld, Message: "item 12 is claimed"}

	require.ErrorContains(t, client.Resume(testItem), fmt.Sprintf("item 12 is claimed. An agent of item 12 runs, and a canceled run keeps its item until its agent ends. Stop the process of that agent (process %d)", pid))
}

func TestRun_AHeldClaimNamesTheProcessOfTheAgent(t *testing.T) {
	t.Parallel()

	held := &claim.Error{Code: claim.CodeHeld, Message: "item 12 is claimed"}
	tests := map[string]struct {
		left    bool
		refused error
		named   bool
	}{
		"a held claim with a left agent":       {left: true, refused: held, named: true},
		"a held claim with no agent":           {refused: held},
		"a refusal that ends with a full stop": {left: true, refused: &claim.Error{Code: claim.CodeHeld, Message: "Do not touch it."}, named: true},
		"another refusal":                      {left: true, refused: errors.New("the store is away")},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			engine := h.engine(t)
			h.life.failing["claim"] = true
			h.life.failErr = tt.refused

			if tt.left {
				_, row := leaveAgent(t, engine.dir)
				engine.procs.rows = []groupRow{row}
			}

			_, err := engine.Run(testItem, testProject)

			require.ErrorContains(t, err, tt.refused.Error())
			assert.Equal(t, tt.named, strings.Contains(err.Error(), "An agent of item 12 runs"), err.Error())
			assert.NotContains(t, err.Error(), "..")
		})
	}
}

func TestRun_ANewRunOfTheItemWaitsForTheAgentOfTheCanceledRun(t *testing.T) {
	t.Parallel()

	// The give-back follows the end of the agent by up to one poll of the engine, so only a run that no give-back can reach has a short release time.
	tests := map[string]struct {
		limit, release time.Duration
		refused        bool
	}{
		"before the stop limit": {limit: 20 * time.Second},
		"after the stop limit":  {limit: 300 * time.Millisecond, release: 200 * time.Millisecond, refused: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			shown := &safeBuffer{}
			h := newHarness(t)
			h.opts.Progress = shown
			h.jobStop = tt.limit
			life := &freshLife{fakeLifecycle: h.life, claims: sharedClaims(t, "x")[0]}
			gate := make(chan struct{})
			h.agents.gate = gate
			engine := launchedWith(t, h, func(deps *Deps) {
				deps.Lifecycle = life
				deps.Clock.Release = tt.release
				deps.Agents = agentFunc(func(ctx context.Context, request AgentRequest) (agent.Result, error) {
					return h.agents.Run(context.WithoutCancel(ctx), request)
				})
			})
			endAgent := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(endAgent)
			first := runInBackground(engine, testItem)
			waitOn(t, condition(func() bool { return h.agents.running() == 1 }))
			client := h.client(t, testVersion)
			require.NoError(t, client.Cancel(testItem))
			h.tick(t)
			require.Error(t, receive(t, first).err)

			if tt.refused {
				time.Sleep(2 * tt.limit) // the agent passes the stop limit
			}

			second := runInBackground(engine, testItem)

			if tt.refused {
				require.ErrorContains(t, receive(t, second).err, "An agent of item 12 runs")
				endAgent()
				waitOn(t, condition(func() bool { return !markedOn(t, client.flow, testRun) })) // the give-back writes in the state folder

				return
			}

			told := "Run item-12-r2 of the item waits for its end before it takes the item"
			waitOn(t, condition(func() bool { return strings.Contains(shown.String(), told) || len(second) > 0 }))
			require.Empty(t, second, "the new run waits for the agent of the canceled run")
			assert.Equal(t, 1, life.claimsTaken(), "the new run made no take yet")

			endAgent()

			require.NoError(t, receive(t, second).err)
			assert.Equal(t, 2, life.claimsTaken(), "the new run took the item")
		})
	}
}

func TestRun_ANewRunOfTheItemWaitsForALeftAgentOnlyUpToTheStopLimit(t *testing.T) {
	t.Parallel()

	const next = "item-12-r2"

	input := itemMark().ItemInput
	leftOpened := func(t *testing.T, limit time.Duration) (*harness, *Engine) {
		t.Helper()

		h := newHarness(t)
		h.jobStop = limit
		cancelAndStop(t, h, testItem)
		engine := h.opened(t)
		_, row := leaveAgent(t, engine.dir)
		engine.procs.rows = []groupRow{row}

		return h, engine
	}

	t.Run("the stop limit ends the wait", func(t *testing.T) {
		t.Parallel()

		limit := 300 * time.Millisecond
		_, engine := leftOpened(t, limit)
		began := time.Now()

		require.NoError(t, engine.awaitOldAgent(t.Context(), input.Project, input.Item, next))

		assert.GreaterOrEqual(t, time.Since(began), limit, "the new run waited for the agent")
	})

	t.Run("the end of the run ends the wait with no take", func(t *testing.T) {
		t.Parallel()

		h, engine := leftOpened(t, time.Minute)
		takes := countOf(h.life.seen(), "claim")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		began := time.Now()

		_, _, err := engine.take(ctx, input, next)

		require.ErrorIs(t, err, context.Canceled)
		assert.Less(t, time.Since(began), time.Minute, "the wait for the agent ends before its limit")
		assert.Equal(t, takes, countOf(h.life.seen(), "claim"))
	})
}

func TestSweepCancels_AGiveBackThatAnotherHolderRefusesEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	tree := realTree(t, h)
	cancelAndStop(t, h, testItem)
	h.life.failing["release"] = true
	h.life.failErr = &claim.Error{Code: claim.CodeHeld, Message: "item 12 is claimed"}
	engine := h.opened(t)

	engine.sweepCancels()
	engine.sweepCancels()

	assert.False(t, markedOn(t, engine.ctx, testRun), "the mark of a claim that another holder has is gone")
	assert.Equal(t, []string{"owner-12"}, h.life.releasedBy(), "the give-back does not repeat")
	assert.NoDirExists(t, tree)
}

func TestAwaitAgentEnd_AStopOfTheEngineEndsTheWaitForAnAgentThatRuns(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.opened(t)
	_, row := leaveAgent(t, engine.dir)
	engine.procs.rows = []groupRow{row}
	stop := make(chan struct{})
	close(stop)
	ended := make(chan bool, 1)

	go func() {
		ended <- engine.awaitAgentEnd(t.Context(), itemMark().attempt(testRun), stop)
	}()

	assert.False(t, receive(t, ended))
}

func TestSweepCancels_AStoreFailureStillKeepsTheItemOfALeftAgent(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		broken func(*testing.T, *harness, *Engine)
		noted  bool
	}{
		"the claim cannot be renewed": {
			broken: func(_ *testing.T, h *harness, _ *Engine) {
				h.beats.failFor, h.beats.err = "owner-12", errors.New("the claim store is away")
			},
			noted: true,
		},
		"the cancel mark cannot be read": {
			broken: func(t *testing.T, _ *harness, engine *Engine) {
				t.Helper()

				require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, map[string]any{cancelAttribute: "x"}, dbos.WithMergeAttributes()))
			},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			cancelAndStop(t, h, testItem)
			engine := h.opened(t)
			_, row := leaveAgent(t, engine.dir)
			engine.procs.rows = []groupRow{row}
			mark, set := markOn(t, engine.ctx, testRun)
			require.True(t, set)
			tt.broken(t, h, engine)

			agent, first := engine.heldForAgent(t.Context(), mark.attempt(testRun))

			assert.NotNil(t, agent)
			assert.Equal(t, tt.noted, first)
			assert.Empty(t, h.life.releasedBy())
		})
	}
}

func TestRenewHeld_AClaimThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).opened(t)
	client := &Client{flow: &failingRead{Context: engine.ctx, at: 1}}
	unnamed := itemMark().attempt(testRun)

	require.ErrorContains(t, client.renewHeld(t.Context(), unnamed), "read the steps of item-12-r1")
}

func TestAgentSlots_OfRunGivesTheAgentThatKeepsARun(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		slot agentSlot
		want bool
	}{
		"an agent of the run":             {slot: agentSlot{project: testProject, item: testItem, run: testRun}, want: true},
		"an agent of a newer run":         {slot: agentSlot{project: testProject, item: testItem, run: "item-12-r2"}},
		"a newer agent that did not stop": {slot: agentSlot{project: testProject, item: testItem, run: "item-12-r2", stuck: true}, want: true},
		"an agent of another item":        {slot: agentSlot{project: testProject, item: "13", run: testRun}},
		"an agent of another project":     {slot: agentSlot{project: "q", item: testItem, run: testRun}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			slots := &agentSlots{running: map[*agentSlot]bool{&tt.slot: true}}

			assert.Equal(t, tt.want, slots.ofRun(testProject, testItem, testRun) != nil)
		})
	}
}

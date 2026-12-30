package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
)

// stuckRig is an engine whose agents of the items in hold ignore the end of their context, until the test releases them.
type stuckRig struct {
	h      *harness
	engine *Engine
	client *Client
	file   string
	shown  *safeBuffer
	free   map[string]func()
}

// newStuckRig builds the engine with the change of set, and holds the agent of each item of hold.
func newStuckRig(t *testing.T, newOn func(*testing.T) *harness, set func(*harness), hold ...string) stuckRig {
	t.Helper()

	rig := stuckRig{h: newOn(t), shown: &safeBuffer{}, free: map[string]func(){}}
	rig.h.opts.MaxConcurrent, rig.h.opts.MaxReviewConcurrent, rig.h.opts.PerLogin = 1, 1, 1
	rig.h.opts.Progress = rig.shown
	rig.h.jobStop = 2 * time.Second
	set(rig.h)

	held := map[string]chan struct{}{}

	for _, item := range hold {
		ch := make(chan struct{})
		held[item], rig.free[item] = ch, sync.OnceFunc(func() { close(ch) })
	}

	rig.h.agents.talk = func(_ context.Context, request AgentRequest) {
		if ch := held[request.Item]; ch != nil {
			<-ch
		}
	}

	rig.engine = rig.h.engine(t)
	rig.client = rig.h.client(t, testVersion)
	rig.file = capFile(t, oneAgentFlow)

	// The store stays open until each agent has returned.
	t.Cleanup(func() {
		for _, free := range rig.free {
			free()
		}

		waitOn(t, condition(func() bool { return heldAgents(rig.engine) == 0 }))
	})

	return rig
}

func (r stuckRig) start(item string) <-chan runOutcome {
	return startFile(r.engine, item, testProject, r.file)
}

// agents waits until n agents have started.
func (r stuckRig) agents(t *testing.T, n int) {
	t.Helper()

	waitOn(t, condition(func() bool { return len(r.h.agents.seen()) == n }))
}

// cancelAndName cancels the item and waits for the notice that its agent still runs.
func (r stuckRig) cancelAndName(t *testing.T, item string, first <-chan runOutcome) {
	t.Helper()

	require.NoError(t, r.client.Cancel(item))
	waitOn(t, condition(func() bool {
		r.h.tick(t)

		return strings.Contains(r.shown.String(), "the agent of item "+item+" in run item-"+item+"-r1 was told to stop and still runs")
	}))
	require.Error(t, receive(t, first).err)
}

// ended waits until the run of the item has ended in the state, and returns its error.
func (r stuckRig) ended(t *testing.T, item string, state RunState) string {
	t.Helper()

	var failure string

	waitOn(t, condition(func() bool {
		rows, err := r.client.store().List(dbos.WithFilterWorkflowIDs("item-"+item+"-r1"), dbos.WithFilterLoadOutput(true))
		if err != nil || len(rows) != 1 || stateOf(rows[0].Status) != state {
			return false
		}

		failure = fmt.Sprint(rows[0].Error)

		return true
	}))

	return failure
}

// stuckRefusal is the error of a step of item 22 behind the agent of item 21.
const stuckRefusal = "the agent of item 21 in run item-21-r1 was told to stop, did not stop within 2s and still runs, so this agent step does not start beside it. Stop the process of that agent. Run beehest resume 22 "

// A canceled agent that ignores its cancel fills its login. The step behind it ends with an error at the stop limit, and a resume runs it once the agent has stopped.
func TestPhase_AStepBehindACanceledAgentThatDoesNotStopEndsWithAnErrorThatNamesIt(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newStuckRig(t, newOn, func(h *harness) { h.opts.MaxConcurrent = 5 }, "21")
			first := rig.start("21")
			rig.agents(t, 1)
			rig.cancelAndName(t, "21", first)

			require.ErrorContains(t, receive(t, rig.start("22")).err, stuckRefusal)
			assert.Len(t, rig.h.agents.seen(), 1, "no agent starts beside the one that still runs")

			require.NoError(t, rig.client.Resume("22"), "a resume while the agent still runs")
			assert.Contains(t, rig.ended(t, "22", runFailed), stuckRefusal)
			assert.Len(t, rig.h.agents.seen(), 1)

			rig.free["21"]()
			waitOn(t, condition(func() bool { return heldAgents(rig.engine) == 0 }))
			require.NoError(t, rig.client.Resume("22"), "a resume after the agent stopped")
			rig.ended(t, "22", runDone)
			assert.Len(t, rig.h.agents.seen(), 2)
		})
	}
}

// An agent that did not stop fills the limit of all logins too. Below that limit another login starts.
func TestPhase_ACanceledAgentThatDoesNotStopCountsForTheLimitOfAllLogins(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		set    func(*harness)
		flow   string
		starts bool
	}{
		"one place in all": {set: func(h *harness) { h.opts.MaxConcurrent = 1 }},
		"a second place":   {set: func(h *harness) { h.opts.MaxConcurrent = 2 }, starts: true},
		"one place in the ceiling of the adaptive limit": {set: func(h *harness) {
			h.opts.MaxConcurrent, h.opts.Concurrency = 1, config.ConcurrencyAdaptive
		}},
		"one place in all for reviews": {
			set:  func(h *harness) { h.opts.MaxConcurrent = 2 },
			flow: "def main(item):\n    agent(model = \"m\", prompt = \"prompts/a.md\", name = \"x\", edits = False)\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newStuckRig(t, newHarness, func(h *harness) {
				h.logins = fakeLogins{byItem: map[string]string{"21": "one", "22": "two"}}
				c.set(h)
			}, "21")
			if c.flow != "" {
				rig.file = capFile(t, c.flow)
			}

			first := rig.start("21")
			rig.agents(t, 1)
			rig.cancelAndName(t, "21", first)

			second := receive(t, rig.start("22"))

			if c.starts {
				require.NoError(t, second.err)
				assert.Len(t, rig.h.agents.seen(), 2)

				return
			}

			require.ErrorContains(t, second.err, stuckRefusal)
			assert.Len(t, rig.h.agents.seen(), 1)
		})
	}
}

// While a working agent fills the rest of the limit, the step waits for it, however long, and starts after its end.
func TestPhase_AStepBehindAWorkingAgentAndOneThatDoesNotStopWaitsForTheWorkingOne(t *testing.T) {
	t.Parallel()

	sameLogin := map[string]string{}
	ownLogins := map[string]string{"21": "one", "22": "two", "23": "three"}

	for name, c := range map[string]struct {
		all      int
		logins   map[string]string
		canceled bool
	}{
		"the limit of the login":      {all: 5, logins: sameLogin},
		"the limit of all logins":     {all: 2, logins: ownLogins},
		"the waiting run is canceled": {all: 5, logins: sameLogin, canceled: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newStuckRig(t, newHarness, func(h *harness) {
				h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = c.all, c.all, 2
				h.logins = fakeLogins{login: testLogin, byItem: c.logins}
				h.jobStop = 100 * time.Millisecond
			}, "21", "23")
			first := rig.start("21")
			rig.agents(t, 1)
			working := rig.start("23")
			rig.agents(t, 2)
			rig.cancelAndName(t, "21", first)

			second := rig.start("22")

			// The library starts the step of item 22 only when the step of item 21 gave its place back.
			waitOn(t, condition(func() bool {
				rows, err := rig.client.store().List(dbos.WithFilterWorkflowIDPrefix("item-22-r1-"), dbos.WithFilterName(phaseName), dbos.WithFilterStatus(dbos.WorkflowStatusPending))

				return err == nil && len(rows) == 1
			}))
			assert.Never(t, func() bool { return len(rig.h.agents.seen()) > 2 }, time.Second, 50*time.Millisecond, "no third agent starts")
			require.Empty(t, second, "the step waits and does not end")

			if c.canceled {
				require.NoError(t, rig.client.Cancel("22"))
				waitOn(t, condition(func() bool { rig.h.tick(t); return len(second) == 1 }))
				require.Error(t, receive(t, second).err)
				rig.free["23"]()
				require.NoError(t, receive(t, working).err)
				assert.Len(t, rig.h.agents.seen(), 2)

				return
			}

			rig.free["23"]()
			require.NoError(t, receive(t, working).err)
			require.NoError(t, receive(t, second).err)
			assert.Len(t, rig.h.agents.seen(), 3)
		})
	}
}

func TestPhase_ACanceledAgentThatStopsInTimeOrWithTheEngineGetsNoNotice(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]func(t *testing.T, engine *Engine, ended func()){
		"the agent stopped in time": func(_ *testing.T, _ *Engine, ended func()) { ended() },
		"the engine stopped": func(t *testing.T, engine *Engine, ended func()) {
			t.Helper()
			t.Cleanup(ended)
			require.NoError(t, engine.Shutdown(t.Context()))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var shown safeBuffer

			h := newHarness(t)
			h.opts.Progress = &shown
			// The notice comes after a tenth of this time.
			h.jobStop = 5 * time.Second
			engine := h.opened(t)

			canceled, cancel := context.WithCancel(t.Context())
			ended := engine.noticeAgentStop(canceled, PhaseInput{Item: testItem, Run: testRun})

			cancel()
			end(t, engine, ended)
			assert.Never(t, func() bool { return shown.String() != "" }, time.Second, 50*time.Millisecond, "the terminal says nothing")
		})
	}
}

// tickUntil steps the controller of the adaptive limit until check is true.
func (r stuckRig) tickUntil(t *testing.T, check func() bool) {
	t.Helper()

	n := 0

	waitOn(t, condition(func() bool {
		n++

		select {
		case r.h.adapt <- tickAt(n):
		default:
		}

		return check()
	}))
}

// markedStuck waits until the engine has marked one agent that did not stop.
func (r stuckRig) markedStuck(t *testing.T) {
	t.Helper()

	waitOn(t, condition(func() bool { return stuckAgents(r.engine) == 1 }))
}

// Below the ceiling of the adaptive limit a stuck agent refuses no step: the step waits, the controller counts it, and the limit rises.
func TestPhase_TheAdaptiveLimitRisesForAStepThatWaitsBehindAnAgentThatDoesNotStop(t *testing.T) {
	t.Parallel()

	for name, working := range map[string]bool{"a stuck agent fills the limit": false, "a stuck and a working agent fill the limit": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newStuckRig(t, newHarness, func(h *harness) {
				h.opts.MaxConcurrent, h.opts.Concurrency = 3, config.ConcurrencyAdaptive
				h.logins = fakeLogins{byItem: map[string]string{"21": "one", "22": "two", "23": "three"}, room: true}
				h.adapt = make(chan time.Time, 1)
			}, "21", "23")
			first := rig.start("21")
			rig.agents(t, 1)

			running := 1
			if working {
				rig.start("23")
				rig.tickUntil(t, func() bool { return len(rig.h.agents.seen()) == 2 })

				running = 2
			}

			rig.cancelAndName(t, "21", first)
			rig.markedStuck(t)

			second := rig.start("22")
			// The step asks for its slot before the first tick: a tick while its phase is still in the queue would raise the limit for it.
			rig.phasePending(t, "22")
			require.Never(t, func() bool { return len(second) == 1 }, time.Second, 50*time.Millisecond, "the step waits below the ceiling")
			rig.tickUntil(t, func() bool { return len(second) == 1 || len(rig.h.agents.seen()) == running+1 })
			require.NoError(t, receive(t, second).err)
			assert.Len(t, rig.h.agents.seen(), running+1)
		})
	}
}

// waitingBehind builds two agents of one login, one that did not stop and one that works, and a third run of the login whose step waits.
func waitingBehind(t *testing.T, set func(*harness)) (stuckRig, <-chan runOutcome, <-chan runOutcome) {
	t.Helper()

	rig := newStuckRig(t, newHarness, func(h *harness) {
		h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 5, 5, 2
		h.jobStop = 100 * time.Millisecond
		set(h)
	}, "21", "23")
	first := rig.start("21")
	rig.agents(t, 1)
	working := rig.start("23")
	rig.agents(t, 2)
	rig.cancelAndName(t, "21", first)
	rig.markedStuck(t)

	second := rig.start("22")
	rig.phasePending(t, "22")

	return rig, working, second
}

// phasePending waits until the phase of the first run of the item left the queue and has not ended.
func (r stuckRig) phasePending(t *testing.T, item string) {
	t.Helper()

	waitOn(t, condition(func() bool {
		rows, err := r.client.store().List(dbos.WithFilterWorkflowIDPrefix("item-"+item+"-r1-"), dbos.WithFilterName(phaseName), dbos.WithFilterStatus(dbos.WorkflowStatusPending))

		return err == nil && len(rows) == 1
	}))
}

// The step looks at the caps after its wait, so a cap that is passed during the wait stops it before it spends.
func TestPhase_ACapPassedWhileAStepWaitsForASlotStopsTheStep(t *testing.T) {
	t.Parallel()

	rig, working, second := waitingBehind(t, func(h *harness) {
		h.opts.MaxWeekBudget = 5
		h.agents.result = func(request AgentRequest) agent.Result {
			if request.Item == "23" {
				return costing(10)
			}

			return costing(0.01)
		}
	})

	rig.free["23"]()
	require.NoError(t, receive(t, working).err)

	held := func() bool {
		steps, err := dbos.GetWorkflowSteps(rig.engine.ctx, "item-22-r1")

		return err == nil && slices.ContainsFunc(listedStepNames(steps), func(name string) bool { return strings.Contains(name, "/budget") })
	}
	waitOn(t, condition(func() bool { return held() || len(rig.h.agents.seen()) > 2 }))
	assert.Len(t, rig.h.agents.seen(), 2, "no agent starts past the cap")

	require.NoError(t, rig.client.Cancel("22"))
	waitOn(t, condition(func() bool { rig.h.tick(t); return len(second) == 1 }))
}

// A step that only waited leaves no start mark, so the next engine does not tell its agent about a lost step.
func TestPhase_AnEngineThatStopsWhileAStepWaitsForASlotRecordsNoLostStart(t *testing.T) {
	t.Parallel()

	rig, _, second := waitingBehind(t, func(*harness) {})

	stopped := make(chan error, 1)

	go func() { stopped <- rig.engine.Shutdown(context.Background()) }()

	waitOn(t, condition(func() bool { return rig.engine.ctx.Err() != nil }))
	rig.free["23"]()
	rig.free["21"]()
	require.NoError(t, receive(t, stopped))
	require.Error(t, receive(t, second).err)

	asked := func() []AgentRequest {
		return slices.DeleteFunc(rig.h.agents.seen(), func(request AgentRequest) bool { return request.Item != "22" })
	}
	require.Empty(t, asked(), "no agent of item 22 started before the stop")

	rig.h.engine(t)
	waitOn(t, condition(func() bool { return len(asked()) == 1 }))
	assert.NotContains(t, asked()[0].Prompt, "ran before")
	assert.Nil(t, asked()[0].Lost)
	rig.ended(t, "22", runDone)
}

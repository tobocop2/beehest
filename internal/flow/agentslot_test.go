package flow

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldAgents is the number of agents that the engine runs.
func heldAgents(engine *Engine) int {
	engine.slots.mu.Lock()
	defer engine.slots.mu.Unlock()

	return len(engine.slots.running)
}

// stuckAgents is the number of agents of the engine that did not stop.
func stuckAgents(engine *Engine) int {
	engine.slots.mu.Lock()
	defer engine.slots.mu.Unlock()

	n := 0

	for a := range engine.slots.running {
		if a.stuck {
			n++
		}
	}

	return n
}

// slotProcesses lists the process numbers of the agents that the engine runs.
func slotProcesses(engine *Engine) []int {
	engine.slots.mu.Lock()
	defer engine.slots.mu.Unlock()

	var pids []int
	for a := range engine.slots.running {
		pids = append(pids, a.pid)
	}

	return pids
}

// The errors of an agent that did not stop name its process, in the step of that agent and in a step behind it.
func TestPhase_TheErrorOfAnAgentThatDidNotStopNamesItsProcess(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.jobStop = 10 * time.Millisecond
	engine := h.opened(t)
	engine.perLogin = 1
	stuck := &agentSlot{queue: agentQueueName(false), login: testLogin, item: "21", run: "item-21-r1", pid: 4242, stuck: true}
	engine.slots.list(stuck)

	_, err := engine.takeAgentSlot(t.Context(), PhaseInput{Login: testLogin, Item: "22", Run: "item-22-r1"})
	require.ErrorContains(t, err, "Stop the process of that agent (process 4242)")

	told, cancel := context.WithCancel(t.Context())
	cancel()

	release := make(chan struct{})
	own := &agentSlot{item: "23", run: "item-23-r1", pid: 4243}

	_, err = engine.endOrStopLimit(told, own, func() (PhaseOutput, error) {
		<-release

		return PhaseOutput{}, nil
	})
	close(release)
	require.ErrorContains(t, err, "Stop the process of that agent (process 4243)")
}

// An engine that stops waits for the agent past the stop limit, so the step gets the end of its agent and records no failure of the limit.
func TestPhase_AnEngineThatStopsWaitsForTheAgentPastTheStopLimit(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.jobStop = 10 * time.Millisecond
	engine := h.opened(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	told, cancel := context.WithCancel(t.Context())
	cancel()

	release := make(chan struct{})
	ended := make(chan error, 1)

	go func() {
		_, err := engine.endOrStopLimit(told, &agentSlot{}, func() (PhaseOutput, error) {
			<-release

			return PhaseOutput{}, nil
		})
		ended <- err
	}()

	assert.Never(t, func() bool { return len(ended) > 0 }, time.Second, 50*time.Millisecond, "the stop limit does not end the wait")
	close(release)
	require.NoError(t, receive(t, ended))
}

// A step that waits for a working agent ends when its run is canceled.
func TestPhase_AStepThatWaitsForAWorkingAgentEndsWhenItsRunIsCanceled(t *testing.T) {
	t.Parallel()

	engine := &Engine{perLogin: 1, maxConcurrent: 1, procs: newGroups(t)}
	engine.slots.list(&agentSlot{queue: agentQueueName(false), login: testLogin, item: "21"})

	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)

	go func() {
		_, err := engine.takeAgentSlot(ctx, PhaseInput{Login: testLogin, Item: "22"})
		ended <- err
	}()

	assert.Never(t, func() bool { return len(ended) > 0 }, time.Second, 50*time.Millisecond, "the step waits while the agent works")
	cancel()
	require.ErrorIs(t, receive(t, ended), context.Canceled)
	assert.Equal(t, 1, heldAgents(engine), "the canceled step took no slot")
	assert.Zero(t, engine.slots.waitingIn(agentQueueName(false)), "the canceled step waits no more")
}

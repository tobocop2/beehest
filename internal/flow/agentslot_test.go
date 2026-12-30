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

	engine := &Engine{perLogin: 1, maxConcurrent: 1}
	engine.slots.list(&agentSlot{queue: agentQueueName(false), login: testLogin})

	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)

	go func() {
		_, err := engine.takeAgentSlot(ctx, PhaseInput{Login: testLogin})
		ended <- err
	}()

	assert.Never(t, func() bool { return len(ended) > 0 }, time.Second, 50*time.Millisecond, "the step waits while the agent works")
	cancel()
	require.ErrorIs(t, receive(t, ended), context.Canceled)
	assert.Equal(t, 1, heldAgents(engine), "the canceled step took no slot")
}

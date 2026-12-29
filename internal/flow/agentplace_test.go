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
	engine.places.mu.Lock()
	defer engine.places.mu.Unlock()

	return len(engine.places.running)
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
		_, err := engine.endOrStopLimit(told, &agentPlace{}, func() (PhaseOutput, error) {
			<-release

			return PhaseOutput{}, nil
		})
		ended <- err
	}()

	assert.Never(t, func() bool { return len(ended) > 0 }, time.Second, 50*time.Millisecond, "the stop limit does not end the wait")
	close(release)
	require.NoError(t, receive(t, ended))
}

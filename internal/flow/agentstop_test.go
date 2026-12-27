package flow

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A canceled agent that ignores its cancel keeps its slot. The terminal says so, and the agent of the next item starts after its end.
func TestPhase_ACanceledAgentThatDoesNotStopIsNamedOnTheTerminalWhileTheNextAgentWaits(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var shown safeBuffer

			h := newOn(t)
			h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 1, 1, 1
			h.opts.Progress = &shown
			h.jobStop = 2 * time.Second

			stuck := make(chan struct{})
			release := sync.OnceFunc(func() { close(stuck) })

			h.agents.talk = func(_ context.Context, request AgentRequest) {
				if request.Item == "21" {
					<-stuck
				}
			}

			engine := h.engine(t)
			t.Cleanup(release)

			file := capFile(t, oneAgentFlow)
			first := startFile(engine, "21", testProject, file)

			waitOn(t, condition(func() bool { return len(h.agents.seen()) == 1 }))
			require.NoError(t, h.client(t, testVersion).Cancel("21"))

			const notice = "the agent of item 21 in run item-21-r1 was told to stop and still runs. The agent steps behind it wait for its end, and this wait has no limit"

			waitOn(t, condition(func() bool { h.tick(t); return strings.Contains(shown.String(), notice) }))
			require.Error(t, receive(t, first).err)

			second := startFile(engine, "22", testProject, file)

			waitOn(t, condition(func() bool { return strings.Contains(shown.String(), "item-22-r1 step agent:") }))
			assert.Never(t, func() bool { return len(h.agents.seen()) > 1 }, 2*time.Second, 50*time.Millisecond, "the next agent does not start beside the one that still runs")

			release()
			require.NoError(t, receive(t, second).err)
			assert.Len(t, h.agents.seen(), 2)
			assert.Equal(t, 1, strings.Count(shown.String(), "was told to stop"), "an agent that ends gets no notice")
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

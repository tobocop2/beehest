package flow

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordText returns the process file of the engine.
func recordText(t *testing.T, engine *Engine) string {
	t.Helper()

	data, err := os.ReadFile(engine.procs.path)
	require.NoError(t, err)

	return string(data)
}

// resumedState waits until the run of the item ends in one of the states or a second agent starts, and returns the state.
func (r stuckRig) resumedState(t *testing.T, item string, states ...RunState) RunState {
	t.Helper()

	var state RunState

	waitOn(t, condition(func() bool {
		rows, err := r.client.store().List(dbos.WithFilterWorkflowIDs("item-" + item + "-r1"))
		if err != nil || len(rows) != 1 {
			return false
		}

		state = stateOf(rows[0].Status)

		for _, want := range states {
			if state == want {
				return true
			}
		}

		return r.h.agents.running() > 1
	}))

	return state
}

// The agent of a canceled run goes on. A resume of its item starts no second agent, its record stays, and the command of the error works after its end.
func TestPhase_AResumeOfAnItemWhoseAgentStillRunsStartsNoSecondAgent(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		for _, perLogin := range []int{1, 2} {
			t.Run(name+", per_login "+strconv.Itoa(perLogin), func(t *testing.T) {
				t.Parallel()

				pid := startSleeper(t)
				rig := newStuckRig(t, newOn, func(h *harness) {
					h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 5, 5, perLogin
					h.agents.pid = pid
				}, "21")
				first := rig.start("21")
				rig.agents(t, 1)
				rig.cancelAndName(t, "21", first)
				rig.markedStuck(t)
				assert.True(t, strings.HasPrefix(recordText(t, rig.engine), strconv.Itoa(pid)+rowSeparator), "the record stays while the agent runs")

				require.NoError(t, rig.client.Resume("21"))
				waitOn(t, condition(func() bool {
					return strings.Contains(rig.shown.String(), "the work of run item-21-r1 has ended, and the agent of item 21 in run item-21-r1 still runs") || rig.h.agents.running() > 1
				}))
				assert.Len(t, rig.h.agents.seen(), 1, "no second agent starts beside the first one")

				rig.free["21"]()

				failure := rig.ended(t, "21", runFailed)
				require.Contains(t, failure, "the agent of item 21 in run item-21-r1 was told to stop, did not stop within 2s and still runs, so this agent step does not start beside it. Stop the process of that agent")
				assert.Len(t, rig.h.agents.seen(), 1)

				commands := namedCommands(errors.New(failure))
				require.Equal(t, []string{"resume 21"}, commands)

				waitOn(t, condition(func() bool { return heldAgents(rig.engine) == 0 }))
				assert.Empty(t, recordText(t, rig.engine), "the record goes with the end of the agent")

				follow(t, rig.engine, rig.client, "21", rig.file, commands)
				assert.Equal(t, runDone, rig.resumedState(t, "21", runDone))
				assert.Len(t, rig.h.agents.seen(), 2)
			})
		}
	}
}

// An agent that takes a while to stop is waited for: the resumed step starts after its end and not before.
func TestPhase_AResumeWaitsForTheAgentOfItsItemThatStopsInTime(t *testing.T) {
	t.Parallel()

	rig := newStuckRig(t, newHarness, func(h *harness) {
		h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.PerLogin = 5, 5, 2
		h.jobStop = time.Minute
	}, "21")
	first := rig.start("21")
	rig.agents(t, 1)
	require.NoError(t, rig.client.Cancel("21"))
	waitOn(t, condition(func() bool { rig.h.tick(t); return len(first) == 1 }))
	require.Error(t, receive(t, first).err)

	require.NoError(t, rig.client.Resume("21"))

	resumed := runOfClient(t, rig.client)
	resumed.id = "item-21-r1"
	waitOn(t, conditionOf(resumed, func() bool {
		return strings.Contains(rig.shown.String(), "in run item-21-r1, waits for its end") || len(rig.h.agents.seen()) > 1
	}))
	require.Len(t, rig.h.agents.seen(), 1, "no second agent starts beside the first one")

	rig.free["21"]()
	assert.Equal(t, runDone, rig.resumedState(t, "21", runDone, runFailed))
	assert.Len(t, rig.h.agents.seen(), 2)
}

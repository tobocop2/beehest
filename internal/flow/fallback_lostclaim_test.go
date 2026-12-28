package flow

import (
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// stopsFirst makes the first agent run until its context ends. The runner then reports the run as stopped.
func (r *accRig) stopsFirst() {
	answer, first := r.h.agents.result, true
	r.h.agents.hangAt = 1
	r.h.agents.result = func(q AgentRequest) agent.Result {
		if first {
			first = false

			return agent.Result{Outcome: agent.OutcomeCancelled}
		}

		return answer(q)
	}
}

// lostRow is one row: the run lost its claim in its gate after the call finished, or while the agent of the call ran. The resume goes on with the change c.
func (r *accRig) lostRow(t *testing.T, flow, end string, c accChange) {
	t.Helper()

	gate := newWritingGate(t)
	engine, clk := lostEngine(t, r.h, gate)
	r.engine, r.client, r.file = engine, r.h.client(t, testVersion), flowFile(t, flow, againPrompt)

	if end == accKilled {
		r.stopsFirst()
	}

	run := runInBackground2(engine, r.file)

	if end == accKilled {
		waitOn(t, conditionOf(runOfEngine(t, engine), func() bool { return r.h.agents.running() == 1 }))
	} else {
		receive(t, gate.started)
	}

	claimLosses["another engine took it"](r.h, clk)
	r.h.tick(t)
	require.ErrorIs(t, receive(t, run).err, errClaimLost)
	require.Equal(t, accFree, ranOn(r.h.agents.seen()), "the starts before the resume")
	// The run ends before its stopped agent does, and a resume in that gap would wait for the old agent.
	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		return phaseCount(t, engine, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusPending) == 0
	}))

	r.h.beats.fail("", "", nil)
	gate.pass.Store(true)
	r.costs(map[string]float64{"oc-free": 0.7, "oc-go": 1})

	if c.room {
		r.logins.standing = nil
	}

	err := r.goOn(t, c.text(flow))
	starts, refusal := c.after(end)

	assert.Equal(t, accFree+starts, ranOn(r.h.agents.seen()), "ACC-STARTS")

	endsAs(t, err, false, refusal)
}

// A run that lost its claim cancels its gates, and a resume goes back to that cancel. The runner of a call follows the same rule after that as after any other stop.
func TestAcceptance_AResumeAfterALostClaimKeepsTheRule(t *testing.T) {
	t.Parallel()

	flow := strings.Replace(accShape{}.flow(), `command(run = ["child"])`, `gate(name = "check")`, 1)

	for _, end := range []string{accFinished, accKilled} {
		for _, c := range accChanges {
			t.Run(end+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					newAccRig(t, base).lostRow(t, flow, end, c)
				})
			})
		}
	}
}

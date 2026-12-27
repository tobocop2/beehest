package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// resumeFlow runs a call with a fallback and then a call that resumes its session and names no fallback, as the note step of a capped call does.
const resumeFlow = `def main(item):
    first = agent(name = "c0", prompt = "prompts/a.md", model = "paid", ` + fallbackArg + `)
    agent(name = "c1", prompt = "prompts/a.md", model = "paid", resume = first.session)
`

func runResumeFlow(t *testing.T, logins *spentPool, onFirst func()) []AgentRequest {
	t.Helper()

	rig := newAgentRig(t)
	logins.clock.set(fallbackStart)
	rig.h.wall = logins.clock.now
	rig.h.picker = logins
	rig.h.agents.result = func(AgentRequest) agent.Result {
		onFirst()

		return agent.Result{Outcome: agent.OutcomeExited, Session: "s1"}
	}

	_, err := rig.run(t, resumeFlow, "Do the work.\n")
	require.NoError(t, err)

	return rig.h.agents.seen()
}

func TestAgentStep_AResumedSessionOfTheFallbackStaysOnIt(t *testing.T) {
	t.Parallel()

	logins := spentForAnHour()
	reqs := runResumeFlow(t, logins, func() { logins.clock.set(fallbackStart.Add(2 * time.Hour)) })

	require.Equal(t, "oc-free/free-model,oc-free/free-model", ranOn(reqs), "the window is open again, and the session still belongs to the CLI of the fallback")
	assert.Equal(t, "s1", reqs[1].Resume)
}

func TestAgentStep_AResumedSessionOfTheOwnRunnerStaysOnIt(t *testing.T) {
	t.Parallel()

	logins := &spentPool{clock: &fallbackClock{}}
	reqs := runResumeFlow(t, logins, func() {})

	assert.Equal(t, "alice/paid,alice/paid", ranOn(reqs))
}

func TestLimitWait_OnlyALimitThatDoesNotBackOffMovesTheStep(t *testing.T) {
	t.Parallel()

	in := PhaseInput{Login: "alice", FallbackRunner: "oc-free"}
	reset := fallbackStart.Add(time.Hour)

	for name, tc := range map[string]struct {
		limit agent.Limit
		moves bool
	}{
		"a rate limit":                      {agent.Limit{Kind: agent.LimitRate, ResetsAt: reset}, true},
		"a rate limit with no reset":        {agent.Limit{Kind: agent.LimitRate}, true},
		"a spend limit":                     {agent.Limit{Kind: agent.LimitSpend, ResetsAt: reset}, true},
		"a provider limit with a reset":     {agent.Limit{Kind: agent.LimitProvider, ResetsAt: reset}, true},
		"a provider limit with no reset":    {agent.Limit{Kind: agent.LimitProvider}, false},
		"a provider that is overloaded now": {agent.Limit{Kind: agent.LimitOverload}, false},
	} {
		assert.Equal(t, tc.moves, in.movesToFallback(tc.limit), name)
	}
}

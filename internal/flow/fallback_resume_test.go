package flow

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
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

// turningPool gives alice at its first pick and bob at each later one, as a pool does once another run holds a login or its usage moved.
type turningPool struct {
	*spentPool

	picks atomic.Int32
}

func (p *turningPool) Pick(context.Context, string, string, []string, bool) (string, error) {
	if p.picks.Add(1) == 1 {
		return "alice", nil
	}

	return "bob", nil
}

// The second resume resumes the session of the first resume, which no call with a fallback made directly.
func TestAgentStep_AResumedSessionOfAPickStaysOnItsLogin(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	clock := &fallbackClock{}
	clock.set(fallbackStart)
	rig.h.wall = clock.now
	rig.h.picker = &turningPool{spentPool: &spentPool{clock: clock}}

	var sessions atomic.Int32

	rig.h.agents.result = func(AgentRequest) agent.Result {
		return agent.Result{Outcome: agent.OutcomeExited, Session: fmt.Sprintf("s%d", sessions.Add(1))}
	}

	_, err := rig.run(t, resumeFlow+`    third = agent(name = "c2", prompt = "prompts/a.md", model = "paid", resume = "s2")
`, "Do the work.\n")

	require.NoError(t, err)
	assert.Equal(t, "alice/paid,alice/paid,alice/paid", ranOn(rig.h.agents.seen()))
}

// joinRig is a rig whose call names the runner oc-go. Only the standing of that runner changes, so the items that the flow spawns always get a login from the pool.
// No run reports a cost.
func joinRig(t *testing.T, base *agentRig) (*againRig, *spentPool) {
	t.Helper()

	rig := newAgainRig(t, base, nil)
	logins := &spentPool{clock: &fallbackClock{}}
	logins.clock.set(fallbackStart)
	rig.h.wall = logins.clock.now
	rig.h.picker = logins
	rig.h.agents.result = func(q AgentRequest) agent.Result {
		out := rig.answer(q)
		out.Cost = 0

		return out
	}
	rig.childFails["21"] = 1

	return rig, logins
}

// TestResumePlace_AKeptRunKeepsItsRunnerWhenTheResumePicksAgain resumes a run whose walk reaches the pick of a finished call again, after the usage of its runner changed.
// The kept result, the session and the cost check of that call stay on the runner that made the run.
func TestResumePlace_AKeptRunKeepsItsRunnerWhenTheResumePicksAgain(t *testing.T) {
	t.Parallel()

	spent := map[string]Standing{"oc-go": {State: StandingSpent, Reset: fallbackStart.Add(24 * time.Hour)}}

	for name, c := range map[string]struct {
		model         string
		before, after map[string]Standing
		ranOn         string
	}{
		"the runner of the call has room again":    {"free-model", spent, nil, "oc-free/free-model"},
		"the fallback names the model of the call": {"paid", spent, nil, "oc-free/paid"},
		"the runner of the call is spent now":      {"free-model", nil, spent, "oc-go/paid"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig, logins := joinRig(t, base)
				logins.standing = c.before
				call := `v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", outputs = ["verdict"], name = "a", fallback = {"model": "` + c.model + `", "runner": "oc-free", "free": True})` +
					"\n" + `command(run = ["show", "p1", v.text, v.verdict])` + "\n"
				flow := twoChildFlow(call) + `    agent(model = "paid", prompt = "prompts/a.md", resume = v.session, name = "b")` + "\n"
				engine, client, _ := rig.fails(t, flow, againFails)
				first := rig.shownAt("p1")
				logins.standing = c.after

				_, err := resumeAndJoin(t, engine, client)

				require.NoError(t, err)
				assert.Equal(t, c.ranOn+","+c.ranOn, ranOn(rig.h.agents.seen()), "the finished call runs once, and its session stays on its runner")
				assert.Equal(t, first, rig.shownAt("p1"), "the call keeps its result")
			})
		})
	}
}

// TestResumePlace_ACallWhoseFallbackChangedRunsAgain resumes a file that names another fallback runner with the same model, so the kept result answers another question.
func TestResumePlace_ACallWhoseFallbackChangedRunsAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, logins := joinRig(t, base)
		logins.standing = map[string]Standing{"oc-go": {State: StandingSpent, Reset: fallbackStart.Add(24 * time.Hour)}}
		flow := twoChildFlow(`agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", name = "a", ` + fallbackArg + `)` + "\n")
		engine, client, file := rig.fails(t, flow, againFails)
		require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(flow, `"oc-free"`, `"oc-other"`)), 0o600))
		require.NoError(t, client.ResumeOnThisFile(testItem))

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)

		require.NoError(t, err)
		assert.Equal(t, "oc-free/free-model,oc-other/free-model", ranOn(rig.h.agents.seen()))
	})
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

// TestAgentStep_AResumeKeepsTheLoginAndTheModelOnEachSideOfASwitch kills the engine after the first of two calls ran and before its result is read.
// The pool changes while the engine is down. The first call keeps its record, and only the second call picks anew.
func TestAgentStep_AResumeKeepsTheLoginAndTheModelOnEachSideOfASwitch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		before, after time.Duration
		want          string
	}{
		{"killed on the fallback, the pool has room at the resume", time.Hour, 0, "oc-free/free-model,alice/paid"},
		{"killed on the pick, the pool is spent at the resume", 0, time.Hour, "alice/paid,oc-free/free-model"},
	}

	// Each case has a database of its own: one database holds one engine at a time.
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				rig := newAgentRig(t)
				rig.h.opts.Database = database
				logins := &spentPool{clock: &fallbackClock{}}
				logins.clock.set(fallbackStart)

				if c.before > 0 {
					logins.until = fallbackStart.Add(c.before)
				}

				rig.h.wall = logins.clock.now
				rig.h.picker = logins
				rig.reply("", exited)

				call := `agent(name = "%s", prompt = "prompts/a.md", model = "paid", ` + fallbackArg + `)`
				file := flowFile(t, "def main(item):\n    "+fmt.Sprintf(call, "c0")+"\n    "+fmt.Sprintf(call, "c1")+"\n", "Do the work.\n")

				rig.crashAfterThePhaseEnded(t, file)

				// The pool is now the other way round: room for the first case, spent for the second.
				logins.clock.set(fallbackStart.Add(2 * time.Hour))

				if c.after > 0 {
					logins.until = logins.clock.now().Add(c.after)
				}

				_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

				require.NoError(t, err)
				assert.Equal(t, c.want, ranOn(rig.h.agents.seen()), "no call runs twice, and the finished call keeps its login and its model")
				assert.Equal(t, 2, logins.pickCount, "the resume picks no login for the finished call")
			})
		})
	}
}

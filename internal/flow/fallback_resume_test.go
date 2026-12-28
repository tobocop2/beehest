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

// changedFallback runs a call on the fallback oc-free and then resumes its run over a file that was edited.
// From the edit on, each start on oc-free reports a cost: the file no longer says that this runner is free, or says nothing new.
type changedFallback struct {
	*againRig

	logins *spentPool
	edited atomic.Bool
}

func newChangedFallback(t *testing.T, base *agentRig, ends map[string][]string) *changedFallback {
	t.Helper()

	rig, logins := joinRig(t, base)
	rig.ends = ends
	c := &changedFallback{againRig: rig, logins: logins}
	logins.standing = map[string]Standing{"oc-go": {State: StandingSpent, Reset: fallbackStart.Add(24 * time.Hour)}}
	rig.h.agents.result = func(q AgentRequest) agent.Result {
		out := rig.answer(q)
		out.Cost = 0

		if q.Login == "oc-free" && c.edited.Load() {
			out.Cost = 0.7
		}

		return out
	}

	return c
}

var changedFallbackFlow = bodyFlow(`v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", outputs = ["verdict"], output_tries = 1, name = "a", ` + fallbackArg + `)
agent(model = "paid", prompt = "prompts/a.md", resume = v.session, name = "b")
`)

// edit writes the file that the resume reads.
func (c *changedFallback) edit(t *testing.T, file, old, with string) {
	t.Helper()

	require.Contains(t, changedFallbackFlow, old)
	require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(changedFallbackFlow, old, with)), 0o600))
	c.edited.Store(true)
}

// TestResumePlace_APickOfAFallbackThatTheFileNamesNoMoreIsPickedAgain resumes a call over a file that names another fallback, or none of the old one.
// A new try of the call must not run on a runner that the file names nowhere, because nothing then checks that the run costs nothing.
func TestResumePlace_APickOfAFallbackThatTheFileNamesNoMoreIsPickedAgain(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		old, with string
		room      bool
		ranOn     string
		refused   string
	}{
		"another fallback":                        {`"oc-free"`, `"oc-other"`, false, "oc-free/free-model,oc-other/free-model,oc-other/free-model", ""},
		"another fallback, the own runner is free": {`"oc-free"`, `"oc-other"`, true, "oc-free/free-model,oc-go/paid,oc-go/paid", ""},
		"a comment, the pick still holds":         {"def main(item):", "# edited\ndef main(item):", false, "oc-free/free-model,oc-free/free-model", "declared free"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newChangedFallback(t, base, map[string][]string{"12 a": {endNone}})
				engine, client, file := rig.fails(t, changedFallbackFlow, "output")
				t.Log("recorded after the failure:", stepNamesOf(t, engine, testRun))
				rig.edit(t, file, c.old, c.with)

				if c.room {
					rig.logins.standing = nil
				}

				require.NoError(t, client.ResumeOnThisFile(testItem))

				handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, engine.ctx, handle)
				t.Log("recorded after the resume:", stepNamesOf(t, engine, testRun))

				if c.refused == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, c.refused)
				}

				assert.Equal(t, c.ranOn, ranOn(rig.h.agents.seen()))
			})
		})
	}
}

// TestResumePlace_AnOpenPickOfAFallbackThatTheFileNamesNoMoreIsPickedAgain stops the engine while the first call runs on the fallback.
func TestResumePlace_AnOpenPickOfAFallbackThatTheFileNamesNoMoreIsPickedAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newChangedFallback(t, base, nil)
		rig.h.agents.hangAt = 1
		file := flowFile(t, changedFallbackFlow, againPrompt)

		stopCtx, stop := context.WithCancel(t.Context())
		first, err := NewEngine(stopCtx, rig.h.opts, rig.h.deps())
		require.NoError(t, err)
		require.NoError(t, first.Launch())

		in, err := pinnedInput(first.checker, testItem, testProject, file, modeOff())
		require.NoError(t, err)

		go func() { _, _ = first.run(in) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

		waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return rig.h.agents.running() == 1 }))
		stop()
		require.NoError(t, first.Shutdown(context.WithoutCancel(t.Context())))
		expireLease(rig.h)

		rig.h.agents.hangAt = 0
		rig.edit(t, file, `"oc-free"`, `"oc-other"`)
		require.NoError(t, rig.h.client(t, testVersion).ResumeOnThisFile(testItem))

		engine := rig.h.engine(t)
		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)
		t.Log("recorded after the resume:", stepNamesOf(t, engine, testRun))

		require.NoError(t, err)
		assert.Equal(t, "oc-free/free-model,oc-other/free-model,oc-other/free-model", ranOn(rig.h.agents.seen()))
	})
}

// TestResumePlace_ASessionOfAFallbackThatTheFileNamesNoMoreKeepsItsModelAndItsPromise resumes a run after its first call ran on the fallback, over a file that names another one.
// The record of the first call stands. Its session lives in the CLI of oc-free, so the next call goes there with the model of that run, and it must cost nothing.
func TestResumePlace_ASessionOfAFallbackThatTheFileNamesNoMoreKeepsItsModelAndItsPromise(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newChangedFallback(t, base, nil)
		flow := bodyFlow(`v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", name = "a", ` + fallbackArg + `)
command(run = ["child", "21"])
agent(model = "paid", prompt = "prompts/a.md", resume = v.session, name = "b")
`)
		engine, client, file := rig.fails(t, flow, errFake.Error())
		require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(flow, `"oc-free"`, `"oc-other"`)), 0o600))
		rig.edited.Store(true)
		require.NoError(t, client.ResumeOnThisFile(testItem))

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)

		require.ErrorContains(t, err, "declared free")
		assert.Equal(t, "oc-free/free-model,oc-free/free-model", ranOn(rig.h.agents.seen()))
	})
}

// TestResumePlace_AKeptRunOfAnotherModelDoesNotKeepItsPick resumes a file that names another model for a call that ran on its own runner.
// The kept run answers another question, so the call picks as it would without it: its runner is spent, and it takes the fallback.
func TestResumePlace_AKeptRunOfAnotherModelDoesNotKeepItsPick(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, logins := joinRig(t, base)
		call := `v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", outputs = ["verdict"], name = "a", ` + fallbackArg + `)` +
			"\n" + `command(run = ["show", "p1", v.text, v.verdict])` + "\n"
		flow := twoChildFlow(call)
		engine, client, file := rig.fails(t, flow, againFails)
		require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(flow, `model = "paid", runner`, `model = "paid2", runner`)), 0o600))
		logins.standing = map[string]Standing{"oc-go": {State: StandingSpent, Reset: fallbackStart.Add(24 * time.Hour)}}
		require.NoError(t, client.ResumeOnThisFile(testItem))

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)

		require.NoError(t, err)
		assert.Equal(t, "oc-go/paid,oc-free/free-model", ranOn(rig.h.agents.seen()))
	})
}

// noUsageRead is a pool whose usage read for the reset of a limit fails.
type noUsageRead struct{ *spentPool }

func (noUsageRead) Reset(context.Context, string, string) (time.Time, bool, error) {
	return time.Time{}, false, errFake
}

// A limit with no reset time moves the step to the fallback before the pool reads its usage or fails the phase for the missing time.
func TestLimitWait_ARateLimitWithNoResetMovesWithNoUsageRead(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	logins := &spentPool{clock: &fallbackClock{}}
	logins.clock.set(fallbackStart)
	rig.h.wall = logins.clock.now
	rig.h.picker = noUsageRead{logins}

	var count atomic.Int32

	rig.h.agents.result = func(AgentRequest) agent.Result {
		if count.Add(1) == 1 {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate}}
		}

		return exited
	}

	_, err := rig.run(t, "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/a.md\", model = \"paid\", "+fallbackArg+")\n", "Do the work.\n")

	require.NoError(t, err)
	assert.Equal(t, "alice/paid,oc-free/free-model", ranOn(rig.h.agents.seen()))
}

// The limit of the own runner had a passed reset time. The first such limit of the fallback still gets its wait.
func TestLimitWait_AMoveDoesNotCountThePassedResetOfTheOwnRunner(t *testing.T) {
	t.Parallel()

	passed := func(_ AgentRequest, n int) agent.Result {
		if n <= 2 {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, ResetsAt: fallbackStart.Add(-time.Hour)}}
		}

		return exited
	}

	reqs, err := runPoolCalls(t, &spentPool{clock: &fallbackClock{}}, fallbackStart, passed, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "alice/paid,oc-free/free-model,oc-free/free-model", ranOn(reqs))
}

func TestResumePlace_TheRewindOnANewFileTakesThePickOfTheUnfinishedCallOnly(t *testing.T) {
	t.Parallel()

	const (
		ofCall = `{"login":"oc-free","fallback":true,"of_call":true}`
		ofRun  = `{"login":"alice"}`
	)

	for name, c := range map[string]struct {
		steps []string
		pick  string
		want  int
	}{
		"a call that was read":                      {[]string{"claim", "login#1", "agent:a#1/start", "agent:a#1/render", "phase", "DBOS.getResult", "agent:a#1/read1"}, ofCall, 1},
		"a call that was stopped in its phase":      {[]string{"claim", "login#1", "agent:a#1/render", "agent/caps", "phase"}, ofCall, 1},
		"a committed call":                          {[]string{"claim", "login#1", "agent:a#1/render", "agent:a#1/read1", "agent:a#1/commit"}, ofCall, 5},
		"a step after the call":                     {[]string{"claim", "login#1", "agent:a#1/read1", "command:child#1"}, ofCall, 4},
		"a call with no pick after one that has it": {[]string{"claim", "login#1", "agent:a#1/read1", "agent:b#2/render"}, ofCall, 4},
		"the pick of the run":                       {[]string{"claim", "login#1", "agent:a#1/render"}, ofRun, 3},
		"a run that broke the free promise":         {[]string{"claim", "login#1", "agent:a#1/render", "phase", "DBOS.getResult"}, ofCall, 5},
	} {
		steps := make([]dbos.StepInfo, len(c.steps))
		for i, step := range c.steps {
			steps[i] = dbos.StepInfo{StepID: i, StepName: step}
			if step == "login#1" {
				steps[i].Output = c.pick
			}

			if name == "a run that broke the free promise" && step == "DBOS.getResult" {
				steps[i].Output = `{"paid_on_free":{"login":"oc-free","model":"m","dollars":0.7}}`
			}
		}

		assert.Equal(t, c.want, unfinishedPick(steps, len(steps)), name)
		assert.Equal(t, 0, unfinishedPick(steps, 0), name+", with no step before the rewind")
	}
}

// The try after a try that moved to the fallback is on the fallback too, so it must cost nothing.
func TestLimitWait_ATryAfterAMoveMustCostNothing(t *testing.T) {
	t.Parallel()

	paidRetry := func(q AgentRequest, n int) agent.Result {
		out := limitOnce(q, n)
		if n == 3 {
			out.Cost = 0.7
		}

		return out
	}

	_, err := runPoolCalls(t, &spentPool{clock: &fallbackClock{}}, fallbackStart, paidRetry, `, outputs = ["verdict"], output_tries = 2, `+fallbackArg)

	require.ErrorContains(t, err, "declared free")
}

// A call that is on its fallback does not move again, and neither does a call whose pool picked the runner that is the fallback.
func TestLimitWait_ARunOnTheFallbackRunnerDoesNotMove(t *testing.T) {
	t.Parallel()

	limit := agent.Limit{Kind: agent.LimitRate, ResetsAt: fallbackStart.Add(time.Hour)}

	assert.False(t, PhaseInput{Login: "oc-free", FallbackRunner: "oc-free", OnFallback: true}.movesToFallback(limit))
	assert.False(t, PhaseInput{Login: "oc-free", FallbackRunner: "oc-free"}.movesToFallback(limit))
}

// The promise is a fact of the run: a run that the pool put on the fallback runner as its own runner made none.
func TestAgentStep_OnlyARunOnTheFallbackBreaksTheFreePromise(t *testing.T) {
	t.Parallel()

	in := PhaseInput{Login: "oc-free", Model: "paid", FallbackRunner: "oc-free"}
	assert.Nil(t, in.brokenPromise(costing(1)), "the pool picked the runner for the model of the call")

	in.OnFallback = true
	assert.Equal(t, &freeRunCost{Login: "oc-free", Model: "paid", Dollars: 1}, in.brokenPromise(costing(1)))
}

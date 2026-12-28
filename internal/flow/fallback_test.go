package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/workflow"
)

const fallbackArg = `fallback = {"model": "free-model", "runner": "oc-free", "free": True}`

// fallbackClock is the fake wall clock of a case.
type fallbackClock struct{ ns atomic.Int64 }

func (c *fallbackClock) now() time.Time { return time.Unix(0, c.ns.Load()).UTC() }

func (c *fallbackClock) set(at time.Time) { c.ns.Store(at.UnixNano()) }

// spentPool is a pool pick of Claude Code logins. It refuses, with the reset time or with none, while the clock is before until and for its first refusals. Otherwise it picks alice.
type spentPool struct {
	noReset

	clock *fallbackClock
	until time.Time
	// refusals is the number of first picks that are refused with the reset time resetAt, whatever the clock says.
	refusals  int
	resetAt   time.Time
	undated   bool
	standing  map[string]Standing
	mu        sync.Mutex
	pickCount int
}

func (l *spentPool) Pick(_ context.Context, _, _ string, _ []string, _ bool) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.pickCount++

	byCount := l.refusals > 0
	refused := byCount || (!l.until.IsZero() && l.clock.now().Before(l.until))

	if byCount {
		l.refusals--
	}

	if !refused {
		return "alice", nil
	}

	reset := l.until
	if byCount {
		reset = l.resetAt
	}

	if l.undated {
		reset = time.Time{}
	}

	return "", &capRefusal{text: "no claude runner is under both caps", reset: reset}
}

// Standing answers for the fallback runner of a pool case: room unless the case says otherwise.
func (l *spentPool) Standing(_ context.Context, _, login string) (Standing, error) {
	if standing, found := l.standing[login]; found {
		return standing, nil
	}

	return Standing{State: StandingRoom}, nil
}

func (l *spentPool) picks() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.pickCount
}

// countedLogins answers the standing of each login from a list: the nth ask gets the nth answer, and the last answer repeats. It stands for runners that report no usage.
type countedLogins struct {
	noReset

	mu       sync.Mutex
	answer   map[string][]Standing
	asked    map[string]int
	standErr error
	// failFor holds the logins whose standing cannot be read, and the error of each.
	failFor map[string]error
}

func (l *countedLogins) Pick(context.Context, string, string, []string, bool) (string, error) {
	return "alice", nil
}

func (l *countedLogins) Standing(_ context.Context, _, login string) (Standing, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.asked == nil {
		l.asked = map[string]int{}
	}

	list := l.answer[login]
	index := min(l.asked[login], len(list)-1)
	l.asked[login]++

	if l.standErr != nil {
		return Standing{}, l.standErr
	}

	if failure := l.failFor[login]; failure != nil {
		return Standing{}, failure
	}

	if len(list) == 0 {
		return Standing{State: StandingRoom}, nil
	}

	return list[index], nil
}

func (l *countedLogins) count(login string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.asked[login]
}

// runPoolCalls runs a flow of agent calls over a pool pick and returns the requests that the fake agent saw and the error of the run.
func runPoolCalls(t *testing.T, logins *spentPool, start time.Time, answer func(req AgentRequest, n int) agent.Result, calls ...string) ([]AgentRequest, error) {
	t.Helper()

	rig := newAgentRig(t)
	logins.clock.set(start)
	rig.h.wall = logins.clock.now
	rig.h.picker = logins

	var count atomic.Int32

	rig.h.agents.result = func(req AgentRequest) agent.Result {
		return answer(req, int(count.Add(1)))
	}

	var flow strings.Builder

	flow.WriteString("def main(item):\n")

	for i, call := range calls {
		fmt.Fprintf(&flow, "    agent(name = \"c%d\", prompt = \"prompts/a.md\", model = \"paid\"%s)\n", i, call)
	}

	_, err := rig.run(t, flow.String(), "Do the work.\n")

	return rig.h.agents.seen(), err
}

// runNamedCall runs one agent call that names the runner oc-go over a pick that answers standings.
func runNamedCall(t *testing.T, logins *countedLogins, start time.Time, call string) ([]AgentRequest, error) {
	t.Helper()

	rig := newAgentRig(t)
	clock := &fallbackClock{}
	clock.set(start)
	rig.h.wall = clock.now
	rig.h.picker = logins

	rig.reply("", exited)

	flow := "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/a.md\", model = \"paid\", runner = \"oc-go\"" + call + ")\n"
	_, err := rig.run(t, flow, "Do the work.\n")

	return rig.h.agents.seen(), err
}

func doneAnswer(AgentRequest, int) agent.Result { return exited }

// ranOn lists the login and the model of each request, as login/model.
func ranOn(reqs []AgentRequest) string {
	parts := make([]string, 0, len(reqs))
	for _, req := range reqs {
		parts = append(parts, req.Login+"/"+req.Model)
	}

	return strings.Join(parts, ",")
}

var fallbackStart = time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

// spentForAnHour is a pool that refuses with a reset time one hour after the start of the case.
func spentForAnHour() *spentPool {
	return &spentPool{clock: &fallbackClock{}, until: fallbackStart.Add(time.Hour)}
}

func TestLoginStep_ACallWithAFallbackRunsOnThePickWhileThePoolHasRoom(t *testing.T) {
	t.Parallel()

	logins := &spentPool{clock: &fallbackClock{}}
	reqs, err := runPoolCalls(t, logins, fallbackStart, doneAnswer, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "alice/paid", ranOn(reqs))
}

func TestLoginStep_ACallWithAFallbackRunsOnItWhileThePoolIsRefusedWithAReset(t *testing.T) {
	t.Parallel()

	logins := spentForAnHour()
	reqs, err := runPoolCalls(t, logins, fallbackStart, doneAnswer, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "oc-free/free-model", ranOn(reqs))
	assert.Equal(t, 1, logins.picks(), "the call sleeps nothing: the pool is read once")
}

func TestLoginStep_TheNextCallAfterTheResetGoesBackToThePick(t *testing.T) {
	t.Parallel()

	logins := spentForAnHour()
	reqs, err := runPoolCalls(t, logins, fallbackStart, func(req AgentRequest, _ int) agent.Result {
		if req.Login == "oc-free" {
			logins.clock.set(fallbackStart.Add(time.Hour + time.Second))
		}

		return exited
	}, ", "+fallbackArg, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "oc-free/free-model,alice/paid", ranOn(reqs))
}

func TestLoginStep_ARefusalWithNoResetDoesNotSwitch(t *testing.T) {
	t.Parallel()

	logins := spentForAnHour()
	logins.undated = true
	reqs, err := runPoolCalls(t, logins, fallbackStart, doneAnswer, ", "+fallbackArg)

	require.ErrorContains(t, err, "under both caps")
	assert.Empty(t, reqs, "a pool with an unknown reset is never spent, so nothing runs on the fallback")
}

func TestLoginStep_ACallWithNoFallbackKeepsThePickAndTheWaitOfThePool(t *testing.T) {
	t.Parallel()

	room := &spentPool{clock: &fallbackClock{}}
	reqs, err := runPoolCalls(t, room, fallbackStart, doneAnswer, "")

	require.NoError(t, err)
	assert.Equal(t, "alice/paid", ranOn(reqs))
	assert.Equal(t, 1, room.picks())

	spent := &spentPool{clock: &fallbackClock{}, resetAt: fallbackStart.Add(30 * time.Millisecond), refusals: 1}
	reqs, err = runPoolCalls(t, spent, fallbackStart, doneAnswer, "")

	require.NoError(t, err)
	assert.Equal(t, "alice/paid", ranOn(reqs))
	assert.Equal(t, 2, spent.picks(), "one refusal, one wait, one pick")
}

func TestLoginStep_ThePickRecordsTheFallbackAndItsModel(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	logins := spentForAnHour()
	logins.clock.set(fallbackStart)
	rig.h.wall = logins.clock.now
	rig.h.picker = logins
	rig.reply("", exited)

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/a.md\", model = \"paid\", "+fallbackArg+")\n", "Do the work.\n"), RunSandbox(rig.sandbox))

	require.NoError(t, err)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, runID(testItem, 1), dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	var recorded string

	for _, step := range steps {
		if step.StepName == "login#1" {
			text, ok := step.Output.(string)
			require.True(t, ok)

			recorded = text
		}
	}

	assert.JSONEq(t, `{"login":"oc-free","reset":"0001-01-01T00:00:00Z","fallback":true,"model":"free-model","of_call":true}`, recorded)
}

func TestLoginStep_ThePoolAndTheFallbackBothSpentWaitUntilTheEarlierReset(t *testing.T) {
	t.Parallel()

	logins := &spentPool{
		clock: &fallbackClock{}, refusals: 1, resetAt: fallbackStart.Add(30 * time.Millisecond),
		standing: map[string]Standing{"oc-free": {State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}},
	}
	reqs, err := runPoolCalls(t, logins, fallbackStart, doneAnswer, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "alice/paid", ranOn(reqs), "the call waited for the earlier reset and picked the pool again")
	assert.Equal(t, 2, logins.picks())
}

func TestLoginStep_AFallbackRunnerWithUnknownStandingFailsNamingIt(t *testing.T) {
	t.Parallel()

	logins := spentForAnHour()
	logins.standing = map[string]Standing{"oc-free": {State: StandingUnknown}}
	reqs, err := runPoolCalls(t, logins, fallbackStart, doneAnswer, ", "+fallbackArg)

	require.ErrorContains(t, err, "usage of the fallback runner oc-free is unknown")
	require.ErrorContains(t, err, "usage_window")
	assert.Empty(t, reqs)
}

func TestLoginStep_ANamedRunnerThatHasRoomRunsOnItWithTheModelOfTheCall(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{answer: map[string][]Standing{"oc-go": {{State: StandingRoom}}}}
	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "oc-go/paid", ranOn(reqs))
}

func TestLoginStep_ANamedRunnerThatIsSpentRunsTheFallback(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{answer: map[string][]Standing{"oc-go": {{State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}}, "oc-free": {{State: StandingRoom}}}}
	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "oc-free/free-model", ranOn(reqs))
}

func TestLoginStep_ANamedRunnerWithUnknownStandingFailsNamingUsageWindow(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{answer: map[string][]Standing{"oc-go": {{State: StandingUnknown}}}}
	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.ErrorContains(t, err, "usage of the runner oc-go is unknown")
	require.ErrorContains(t, err, "usage_window")
	assert.Empty(t, reqs)
}

func TestLoginStep_BothSpentWaitsForTheEarlierReset(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{answer: map[string][]Standing{
		"oc-go":   {{State: StandingSpent, Reset: fallbackStart.Add(30 * time.Millisecond)}, {State: StandingRoom}},
		"oc-free": {{State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}},
	}}
	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "oc-go/paid", ranOn(reqs), "one wait to the earlier reset, then the primary has room")
	assert.Equal(t, 2, logins.count("oc-go"))
}

func TestLoginStep_BothSpentWaitsForTheResetOfTheFallbackWhenItIsTheEarlier(t *testing.T) {
	t.Parallel()

	primary := Standing{State: StandingSpent, Reset: fallbackStart.Add(3 * time.Second)}
	logins := &countedLogins{answer: map[string][]Standing{
		"oc-go":   {primary},
		"oc-free": {{State: StandingSpent, Reset: fallbackStart.Add(30 * time.Millisecond)}, {State: StandingRoom}},
	}}
	rig := newAgentRig(t)
	clock := &fallbackClock{}
	clock.set(fallbackStart)
	rig.h.wall = clock.now
	rig.h.picker = logins
	rig.reply("", exited)

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/a.md\", model = \"paid\", runner = \"oc-go\", "+fallbackArg+")\n", "Do the work.\n"), RunSandbox(rig.sandbox))

	require.NoError(t, err)
	assert.Equal(t, "oc-free/free-model", ranOn(rig.h.agents.seen()))

	steps, err := dbos.GetWorkflowSteps(engine.ctx, runID(testItem, 1), dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	var recorded []string

	for _, step := range steps {
		if step.StepName == "login#1" {
			text, ok := step.Output.(string)
			require.True(t, ok)

			recorded = append(recorded, text)
		}
	}

	require.Len(t, recorded, 1)

	var first loginChoice

	require.NoError(t, json.Unmarshal([]byte(recorded[0]), &first))
	assert.Equal(t, fallbackStart.Add(30*time.Millisecond), first.Reset, "the call sleeps until the reset of the fallback, which comes first")
}

func TestLoginStep_ANamedRunnerWithNoFallbackNeverReadsItsStanding(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{answer: map[string][]Standing{"oc-go": {{State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}}}}
	reqs, err := runNamedCall(t, logins, fallbackStart, "")

	require.NoError(t, err)
	assert.Equal(t, "oc-go/paid", ranOn(reqs))
	assert.Zero(t, logins.count("oc-go"))
}

func TestLoginStep_AFailedStandingReadFailsTheCallAndNamesTheLogin(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{standErr: errors.New("usage store gone")}
	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.ErrorContains(t, err, "read the usage of the runner oc-go for item "+testItem)
	require.ErrorContains(t, err, "usage store gone")
	assert.Empty(t, reqs)
}

func TestLoginStep_AFailedStandingReadOfTheFallbackFailsTheCallAndNamesTheFallback(t *testing.T) {
	t.Parallel()

	logins := &countedLogins{
		answer:  map[string][]Standing{"oc-go": {{State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}}},
		failFor: map[string]error{"oc-free": errors.New("free usage store gone")},
	}
	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.ErrorContains(t, err, "read the usage of the runner oc-free for item "+testItem)
	require.ErrorContains(t, err, "free usage store gone")
	assert.Empty(t, reqs, "the call does not run on a runner whose usage is unread")
}

func TestEarlier_IsTheEarlierResetAndTheOtherWhenOneIsNotKnown(t *testing.T) {
	t.Parallel()

	soon, late := fallbackStart, fallbackStart.Add(time.Hour)

	assert.Equal(t, soon, earlier(soon, late))
	assert.Equal(t, soon, earlier(late, soon))
	assert.Equal(t, soon, earlier(time.Time{}, soon))
	assert.Equal(t, soon, earlier(soon, time.Time{}))
}

func TestAgentArgs_AResumedSessionNeverMovesToTheFallback(t *testing.T) {
	t.Parallel()

	free := workflow.Fallback{Model: "free-model", Runner: "oc-free"}
	fresh := agentArgs{fallback: free}
	resumed := agentArgs{fallback: free, resume: "session-1"}

	assert.True(t, fresh.fallbackActive())
	assert.False(t, resumed.fallbackActive())
	assert.Equal(t, "oc-free", fresh.phase(ItemInput{}, "alice", "prompt", "", callPlace{}).FallbackRunner)
	assert.Empty(t, resumed.phase(ItemInput{}, "alice", "prompt", "", callPlace{}).FallbackRunner, "the session belongs to one CLI, so the phase of a resumed call has no fallback")
}

func TestLimitWait_AStepStoppedByARateLimitRerunsOnTheFallbackWithNoSleep(t *testing.T) {
	t.Parallel()

	limited := func(_ AgentRequest, n int) agent.Result {
		if n == 1 {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: fallbackStart.Add(time.Hour)}}
		}

		return exited
	}

	logins := &spentPool{clock: &fallbackClock{}}
	reqs, err := runPoolCalls(t, logins, fallbackStart, limited, ", "+fallbackArg)

	require.NoError(t, err)
	require.Equal(t, "alice/paid,oc-free/free-model", ranOn(reqs), "the reset is an hour away, and the rerun waits for none of it")
	assert.Empty(t, reqs[1].Resume, "the session of the limited run belongs to another CLI")
	assert.True(t, strings.HasPrefix(reqs[1].Prompt, reqs[0].Prompt), "the rerun starts fresh with the continuation note after the prompt")
	assert.Greater(t, len(reqs[1].Prompt), len(reqs[0].Prompt))
}

func TestLimitWait_NoFallbackStillWaitsAndRerunsOnTheSameLogin(t *testing.T) {
	t.Parallel()

	limited := func(_ AgentRequest, n int) agent.Result {
		if n == 1 {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: fallbackStart.Add(30 * time.Millisecond)}}
		}

		return exited
	}

	logins := &spentPool{clock: &fallbackClock{}}
	reqs, err := runPoolCalls(t, logins, fallbackStart, limited, "")

	require.NoError(t, err)
	assert.Equal(t, "alice/paid,alice/paid", ranOn(reqs))
}

func TestLimitWait_AStepOnTheFallbackThatIsLimitedAgainWaitsAndStaysThere(t *testing.T) {
	t.Parallel()

	limited := func(_ AgentRequest, n int) agent.Result {
		if n <= 2 {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: fallbackStart.Add(30 * time.Millisecond)}}
		}

		return exited
	}

	logins := &spentPool{clock: &fallbackClock{}}
	reqs, err := runPoolCalls(t, logins, fallbackStart, limited, ", "+fallbackArg)

	require.NoError(t, err)
	assert.Equal(t, "alice/paid,oc-free/free-model,oc-free/free-model", ranOn(reqs), "the fallback has no fallback of its own: it waits for its reset")
}

func TestAgentStep_AFreeFallbackThatReportsCostEndsTheItemWithARefuse(t *testing.T) {
	t.Parallel()

	costly := func(AgentRequest, int) agent.Result {
		return agent.Result{Outcome: agent.OutcomeExited, Session: "s1", Spend: agent.Spend{Cost: 0.5, Counted: true}}
	}

	reqs, err := runPoolCalls(t, spentForAnHour(), fallbackStart, costly, ", "+fallbackArg)

	require.ErrorContains(t, err, "REFUSE: the fallback runner oc-free with model free-model is declared free")
	assert.Equal(t, "oc-free/free-model", ranOn(reqs))

	estimated := func(req AgentRequest, try int) agent.Result {
		result := costly(req, try)
		result.Estimated = true

		return result
	}

	_, err = runPoolCalls(t, spentForAnHour(), fallbackStart, estimated, ", "+fallbackArg)

	require.NoError(t, err, "an estimated cost is no report of a cost")

	paid, err := runPoolCalls(t, &spentPool{clock: &fallbackClock{}}, fallbackStart, costly, ", "+fallbackArg)

	require.NoError(t, err, "the cost of the run on the paid runner is no promise broken")
	assert.Equal(t, "alice/paid", ranOn(paid))
}

func TestAgentStep_AFallbackWithABadShapeIsRefused(t *testing.T) {
	t.Parallel()

	shapes := []struct{ name, call, want string }{
		{"no runner", `fallback = {"model": "m2", "free": True}`, "fallback.runner"},
		{"free is not True", `fallback = {"model": "m2", "runner": "oc-free", "free": False}`, "fallback.free"},
		{"extra key", `fallback = {"model": "m2", "runner": "oc-free", "free": True, "family": "x"}`, "fallback.family"},
		{"blank model", `fallback = {"model": " ", "runner": "oc-free", "free": True}`, "fallback.model"},
		{"same runner", `runner = "oc-free", fallback = {"model": "m2", "runner": "oc-free", "free": True}`, "same runner"},
	}

	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()

			reqs, err := runPoolCalls(t, &spentPool{clock: &fallbackClock{}}, fallbackStart, doneAnswer, ", "+shape.call)

			require.ErrorContains(t, err, shape.want)
			assert.Empty(t, reqs, "a refused call starts no agent")
		})
	}
}

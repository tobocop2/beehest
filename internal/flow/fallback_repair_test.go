package flow

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

const refusedFree = "REFUSE: the fallback runner oc-free with model free-model is declared free"

// paidAnswer is a run whose CLI reports real dollars.
var paidAnswer = agent.Result{Outcome: agent.OutcomeExited, Spend: agent.Spend{Cost: 0.7}}

func TestAgentStep_AReportedCostOnTheFallbackIsRefusedHoweverTheRunEnded(t *testing.T) {
	t.Parallel()

	cut := agent.Spend{Cost: 0.7, Partial: true}
	cases := map[string]struct {
		keywords string
		result   agent.Result
	}{
		"the context cap ended the run": {
			", max_budget_usd = 5, max_context_percent = 50", agent.Result{Outcome: agent.OutcomeContextCap, Spend: cut},
		},
		"a timeout that the step takes as a stop": {
			`, max_budget_usd = 5, timeout = "1m", timeout_as_stop = True`, agent.Result{Outcome: agent.OutcomeTimedOut, Spend: cut},
		},
		"the CLI wrote the cost after the stop": {
			"", agent.Result{Outcome: agent.OutcomeContextCap, Spend: agent.Spend{Cost: 0.7, Estimated: true}, ReportedAfterStop: 0.7},
		},
		"the run failed": {"", agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Spend: agent.Spend{Cost: 0.7}}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			answer := func(AgentRequest, int) agent.Result { return c.result }

			reqs, err := runPoolCalls(t, spentForAnHour(), fallbackStart, answer, ", "+fallbackArg+c.keywords, ", "+fallbackArg)

			require.ErrorContains(t, err, refusedFree)
			assert.Equal(t, "oc-free/free-model", ranOn(reqs), "no call starts after the refusal")
		})
	}
}

// costRig is a rig whose pool is spent for an hour, so a call with a fallback runs on it.
func costRig(t *testing.T) *agentRig {
	t.Helper()

	rig := newAgentRig(t)
	logins := spentForAnHour()
	logins.clock.set(fallbackStart)
	rig.h.wall = logins.clock.now
	rig.h.picker = logins

	return rig
}

func TestAgentStep_AResumedSessionOfTheFallbackIsRefusedWhenItReportsACost(t *testing.T) {
	t.Parallel()

	rig := costRig(t)
	rig.h.agents.result = func(req AgentRequest) agent.Result {
		result := agent.Result{Outcome: agent.OutcomeExited, Session: "s1"}
		if req.Resume != "" {
			result.Cost = 0.7
		}

		return result
	}

	_, err := rig.run(t, resumeFlow, "Do the work.\n")

	require.ErrorContains(t, err, refusedFree)
	assert.Equal(t, "oc-free/free-model,oc-free/free-model", ranOn(rig.h.agents.seen()))
}

// paidCostFlow is one call with a fallback and a cost cap, then a second call.
const paidCostFlow = `def main(item):
    return pipeline(item)

def pipeline(item):
    agent(name = "c0", prompt = "prompts/a.md", model = "paid", max_budget_usd = 5, ` + fallbackArg + `)
    agent(name = "c1", prompt = "prompts/a.md", model = "paid")
`

// The run that the stopped engine lost counts at its cap, which marks the cost of the call as an estimate.
func TestAgentStep_AReportedCostOnTheFallbackIsRefusedAfterALostRun(t *testing.T) {
	t.Parallel()

	rig := costRig(t)
	rig.h.agents.hangAt = 1
	rig.h.agents.result = func(AgentRequest) agent.Result { return paidAnswer }
	file := flowFile(t, paidCostFlow, "Do the work.\n")

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, rig.h.opts, rig.h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	done := pipelineInBackground(first, file)

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(rig.h.agents.seen()) >= 1 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	receive(t, done)
	expireLease(rig.h)

	rig.h.agents.hangAt = 0
	require.NoError(t, rig.h.client(t, testVersion).ResumeOnThisFile(testItem))

	last := acc933Last(t, rig.h.engine(t), run.terminal)

	require.ErrorContains(t, last.Status.Error, refusedFree)
	assert.Len(t, rig.h.agents.seen(), 2, "the lost run and its rerun")
}

func TestAgentStep_AResumeOnAFileWithAnotherFallbackStillRefusesTheRecordedCost(t *testing.T) {
	t.Parallel()

	rig := costRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result { return paidAnswer }
	file := flowFile(t, paidCostFlow, "Do the work.\n")

	first, err := NewEngine(t.Context(), rig.h.opts, rig.h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	outcome := receive(t, pipelineInBackground(first, file))
	require.ErrorContains(t, outcome.err, refusedFree)
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(rig.h)

	other := strings.Replace(paidCostFlow, `"oc-free"`, `"oc-other"`, 1)
	require.NotEqual(t, paidCostFlow, other)
	require.NoError(t, os.WriteFile(file, []byte(other), 0o600)) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, rig.h.client(t, testVersion).ResumeOnThisFile(testItem))

	last := acc933Last(t, rig.h.engine(t), run.terminal)

	require.ErrorContains(t, last.Status.Error, refusedFree)
	assert.Len(t, rig.h.agents.seen(), 1, "the finished run is judged by the fallback of its record, so no later call starts")
}

// limitOnce stops the first run at a rate limit of the runner of the call, and answers each later one with exited.
func limitOnce(_ AgentRequest, n int) agent.Result {
	if n == 1 {
		return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: fallbackStart.Add(time.Hour)}}
	}

	return exited
}

func TestLimitWait_AnOutputRetryAfterAMoveStaysOnTheFallback(t *testing.T) {
	t.Parallel()

	reqs, err := runPoolCalls(t, &spentPool{clock: &fallbackClock{}}, fallbackStart, limitOnce, `, outputs = ["verdict"], output_tries = 2, `+fallbackArg)

	require.Error(t, err, "no try writes the output")
	assert.Equal(t, "alice/paid,oc-free/free-model,oc-free/free-model", ranOn(reqs))
}

// runSkillCalls runs one call with a skill and a fallback over runners whose skill lines name them, but for the runners in without.
func runSkillCalls(t *testing.T, without string, answer func(AgentRequest, int) agent.Result) ([]AgentRequest, error) {
	t.Helper()

	rig := newAgentRig(t)
	clock := &fallbackClock{}
	clock.set(fallbackStart)
	rig.h.wall = clock.now
	rig.h.picker = &spentPool{clock: clock}
	rig.h.skillLine = func(login, skill string) string {
		if login == without {
			return ""
		}

		return "/" + login + "-line:" + skill
	}

	var count int

	rig.h.agents.result = func(req AgentRequest) agent.Result {
		count++

		return answer(req, count)
	}

	_, err := rig.run(t, "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/a.md\", model = \"paid\", skill = \"tdd\", "+fallbackArg+")\n", "Do the work.\n")

	return rig.h.agents.seen(), err
}

func TestLimitWait_AMoveToTheFallbackStartsThePromptWithItsSkillLine(t *testing.T) {
	t.Parallel()

	twice := func(_ AgentRequest, n int) agent.Result {
		if n <= 2 {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: fallbackStart.Add(30 * time.Millisecond)}}
		}

		return exited
	}

	reqs, err := runSkillCalls(t, "", twice)

	require.NoError(t, err)
	require.Len(t, reqs, 3)
	assert.True(t, strings.HasPrefix(reqs[0].Prompt, "/alice-line:tdd\n"), reqs[0].Prompt)

	for _, req := range reqs[1:] {
		assert.True(t, strings.HasPrefix(req.Prompt, "/oc-free-line:tdd\n"), req.Prompt)
		assert.NotContains(t, req.Prompt, "/alice-line:")
	}
}

func TestAgentStep_AFallbackWithNoSkillLineIsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	reqs, err := runSkillCalls(t, "oc-free", doneAnswer)

	require.ErrorContains(t, err, "runner oc-free has no line that loads a skill")
	assert.Empty(t, reqs)
}

func TestLoginStep_ARunnerAndItsFallbackSpentWithNoResetTimeFailTheCallNamingBoth(t *testing.T) {
	t.Parallel()

	spent := Standing{State: StandingSpent}
	logins := &countedLogins{answer: map[string][]Standing{"oc-go": {spent}, "oc-free": {spent, {State: StandingRoom}}}}

	reqs, err := runNamedCall(t, logins, fallbackStart, ", "+fallbackArg)

	require.ErrorContains(t, err, "the runner oc-go and its fallback oc-free are spent")
	assert.Empty(t, reqs)
}

func TestLoginStep_AnUnknownUsageNamesItsReason(t *testing.T) {
	t.Parallel()

	for _, login := range []string{"oc-go", "oc-free"} {
		t.Run(login, func(t *testing.T) {
			t.Parallel()

			unknown := Standing{State: StandingUnknown, Reason: "the usage probe timed out"}
			answers := map[string][]Standing{"oc-go": {{State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}}}
			answers[login] = []Standing{unknown}

			_, err := runNamedCall(t, &countedLogins{answer: answers}, fallbackStart, ", "+fallbackArg)

			require.ErrorContains(t, err, "the usage probe timed out")
			require.ErrorContains(t, err, login)
		})
	}
}

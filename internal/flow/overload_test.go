package flow

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// overloaded is a run that the provider stopped with an overload, as the runner reports it: the outcome limited and a limit with no reset time.
func overloaded() agent.Result {
	return agent.Result{
		Outcome: agent.OutcomeLimited, ExitCode: 1, Session: "sess-overloaded", Note: "the provider refused more work at its overload, and the agent gave no reset time",
		Limit: &agent.Limit{Kind: agent.LimitOverload},
	}
}

// refusedByProvider is a run that a provider limit stopped, with the words of the provider. A zero reset gives a limit with no reset time.
func refusedByProvider(reset time.Time, cost float64) agent.Result {
	return agent.Result{
		Outcome: agent.OutcomeLimited, ExitCode: 1, Session: "sess-refused", Spend: agent.Spend{Cost: cost},
		Limit: &agent.Limit{Kind: agent.LimitProvider, ResetsAt: reset, Said: "You exceeded your current quota."},
	}
}

func TestProviderLimit_WithAResetTimeTheStepWaitsForThatTimeAndResumesItsSession(t *testing.T) {
	t.Parallel()

	reset := limitReset.Add(20 * time.Millisecond)
	h := limitedHarness(t, limitReset)
	inTurn(h, refusedByProvider(reset, 0.5), exited)

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.NoError(t, err)
	require.Len(t, h.agents.seen(), 2)

	record := firstLimitRecord(t, recordsOfTestRun(t, engine))
	assert.Equal(t, reset.Format(time.RFC3339Nano), record["wait_until"], "the time of the provider, and no backoff")
	assert.Equal(t, "sess-refused", record["session"])
	assert.InDelta(t, 0.5, record["cost_usd"], 0, "the cost caps count the refused run")
}

func TestProviderLimit_WithNoResetTimeTheStepBacksOffAndThenFailsWithTheWordsOfTheProvider(t *testing.T) {
	t.Parallel()

	var asked []string

	h := limitedHarness(t, limitReset)
	h.logins = fakeLogins{login: testLogin, reset: limitReset.Add(24 * time.Hour), asked: &asked}
	inTurn(h, append(slices.Repeat([]agent.Result{refusedByProvider(time.Time{}, 0)}, overloadWaits+2), exited)...)

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.ErrorContains(t, err, "stopped at the provider limit of login "+testLogin+`. The provider said "You exceeded your current quota."`)
	require.ErrorContains(t, err, "Run beehest resume "+testItem+" when the limit is gone")
	assert.Len(t, h.agents.seen(), overloadWaits+1, "the first run and one rerun after each wait of the backoff")
	assert.Empty(t, asked, "the usage read of the pool knows nothing of the limit of a provider")

	steps := recordsOfTestRun(t, engine)
	assert.Equal(t, overloadWaits, sleepsIn(steps), "one sleep for each wait of the backoff")

	record := firstLimitRecord(t, steps)
	assert.Equal(t, limitReset.Add(time.Millisecond).Format(time.RFC3339Nano), record["wait_until"], "the wait ends one first backoff step after the wall clock")
	assert.Nil(t, record["reset_passed"], "a limit with no reset time has none that can pass")
}

func TestProviderLimit_TheStatusOfAWaitingRunShowsTheWordsOfTheProvider(t *testing.T) {
	t.Parallel()

	wait := LimitWait{Limit: *refusedByProvider(limitReset, 0).Limit, Login: testLogin, WaitUntil: limitReset}

	assert.Equal(t, "waits for the provider limit of login "+testLogin+" until "+limitReset.Format(time.RFC3339)+`. The provider said "You exceeded your current quota."`, wait.text())
}

func TestOverload_AnOverloadThatClearsAfterOneBackoffRunsTheStepAgainOnTheSameLogin(t *testing.T) {
	t.Parallel()

	var asked []string

	h := limitedHarness(t, limitReset)
	h.logins = fakeLogins{login: testLogin, reset: limitReset.Add(24 * time.Hour), asked: &asked}
	inTurn(h, overloaded(), exited)

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.NoError(t, err)

	requests := h.agents.seen()
	require.Len(t, requests, 2, "the overloaded run, then the rerun after one backoff")
	assert.Equal(t, requests[0].Login, requests[1].Login, "the rerun keeps the login")
	assert.Empty(t, asked, "the usage windows of the pool say nothing about an overload")

	steps := recordsOfTestRun(t, engine)
	assert.Equal(t, 1, sleepsIn(steps), "one durable sleep, the first step of the backoff")

	record := firstLimitRecord(t, steps)
	assert.Equal(t, limitReset.Add(time.Millisecond).Format(time.RFC3339Nano), record["wait_until"], "the wait ends one first backoff step after the wall clock")
	assert.Nil(t, record["reset_passed"], "an overload has no reset time that can pass")
}

func TestOverload_AnOverloadThatStaysPastTheCeilingFailsTheStepAndNamesTheLimit(t *testing.T) {
	t.Parallel()

	// The agent is overloaded for two runs more than the ceiling allows, then it works. A step that drops the ceiling ends with no error after those runs.
	h := limitedHarness(t, limitReset)
	inTurn(h, append(slices.Repeat([]agent.Result{overloaded()}, overloadWaits+2), exited)...)

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.ErrorContains(t, err, "the agent step of item "+testItem+" stopped at the overload of login "+testLogin+", and neither the agent nor the usage read gives a reset time")
	require.ErrorContains(t, err, "Run beehest resume "+testItem+" when the limit is gone")
	assert.Len(t, h.agents.seen(), overloadWaits+1, "the first run and one rerun after each wait of the backoff")
	assert.Equal(t, overloadWaits, sleepsIn(recordsOfTestRun(t, engine)), "one sleep for each wait of the backoff")
}

func TestOverload_AResumeAfterTheLastWaitStartsTheAgentAgain(t *testing.T) {
	t.Parallel()

	refused := overloaded()
	refused.Cost = 0.1

	kinds := map[string]agent.Result{"overload": refused, "provider_limit": refusedByProvider(time.Time{}, 0.1)}
	stores := map[string]func(t *testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness}

	for kind, refusal := range kinds {
		for store, harnessOn := range stores {
			t.Run(kind+"_"+store, func(t *testing.T) {
				t.Parallel()

				// The provider still refuses the run of the first resume, and takes the run of the second.
				h := harnessOn(t)
				h.flowIs(t, fixFlow)
				h.wall = func() time.Time { return limitReset.Add(time.Duration(h.later.Load())) }
				inTurn(h, append(slices.Repeat([]agent.Result{refusal}, overloadWaits+2), costing(0.3))...)

				engine := h.engine(t)
				client := h.client(t, testVersion)
				advice := "Run beehest resume " + testItem + " when the limit is gone"

				_, err := engine.Run(testItem, testProject)
				require.ErrorContains(t, err, advice)
				require.Len(t, h.agents.seen(), overloadWaits+1)

				_, err = resumeLater(t, h, engine, client)
				require.ErrorContains(t, err, advice, "the provider still refuses")
				require.Len(t, h.agents.seen(), overloadWaits+2, "the first resume starts the agent once")

				_, err = resumeLater(t, h, engine, client)
				require.NoError(t, err, "the limit is gone")
				assert.Len(t, h.agents.seen(), overloadWaits+3, "the second resume starts the agent once")
				assert.Equal(t, overloadWaits, sleepsIn(recordsOfTestRun(t, engine)), "a resume adds no wait")
				assertTotals(t, engine, client, 0.1*(overloadWaits+2)+0.3)
			})
		}
	}
}

func TestOverload_ARestartKeepsTheCountOfTheBackoffFromTheRecords(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// hangAt is the agent start that the first engine holds while it stops. The overloads before it are recorded.
		hangAt int
	}{
		{"in_the_middle_of_the_backoff", 3},
		{"after_the_last_wait", overloadWaits + 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := limitedHarness(t, limitReset)
			h.agents.hangAt = tc.hangAt
			inTurn(h, append(slices.Repeat([]agent.Result{overloaded()}, overloadWaits+2), exited)...)

			first := h.engine(t)
			done := runInBackground(first, testItem)

			waitOn(t, waiting[struct{}]{what: "the agent start that the engine stops in", run: runOfEngine(t, first), read: func() (struct{}, bool, error) {
				return struct{}{}, len(h.agents.seen()) == tc.hangAt && h.agents.running() == 1, nil
			}})
			require.NoError(t, first.Shutdown(t.Context()))
			receive(t, done)

			second := h.engine(t)
			client := h.client(t, testVersion)

			var steps RunSteps

			waitOn(t, waiting[struct{}]{what: "the replayed run to fail at the ceiling", run: runOfEngine(t, second), read: func() (struct{}, bool, error) {
				var err error

				steps, err = client.Steps(testRun)

				return struct{}{}, err == nil && steps.State == runFailed, nil
			}})

			assert.Contains(t, steps.Error, "stopped at the overload of login "+testLogin)
			assert.Len(t, h.agents.seen(), overloadWaits+2, "the stopped start, and the replay starts each run from the first one that has no record")
			assert.Equal(t, overloadWaits, sleepsIn(recordsOfTestRun(t, second)), "the replay adds no wait to the backoff that the records hold")

			waits := map[string]string{}

			for _, step := range recordsOfTestRun(t, second) {
				if record, isText := step.Output.(string); isText && step.StepName != sleepStep {
					waits[step.StepName] = record
				}
			}

			for count := range overloadWaits {
				assert.Contains(t, waits["agent:fix#1/limit1."+strconv.Itoa(count)], limitReset.Add(time.Millisecond<<count).Format(time.RFC3339Nano), "wait number %d doubles from the count in the records", count)
			}
		})
	}
}

func TestOverload_TheBackoffDoublesAndAnotherLimitBetweenTwoOverloadsStartsItAgain(t *testing.T) {
	t.Parallel()

	h := limitedHarness(t, limitReset)
	inTurn(h, overloaded(), overloaded(), limited(limitReset.Add(-time.Hour), 0), overloaded(), exited)

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.NoError(t, err)
	assert.Len(t, h.agents.seen(), 5)

	waits := map[string]string{}

	for _, step := range recordsOfTestRun(t, engine) {
		record, isText := step.Output.(string)
		if isText && step.StepName != sleepStep {
			waits[step.StepName] = record
		}
	}

	assert.Contains(t, waits["agent:fix#1/limit1.0"], limitReset.Add(time.Millisecond).Format(time.RFC3339Nano), "the first overload waits one step")
	assert.Contains(t, waits["agent:fix#1/limit1.1"], limitReset.Add(2*time.Millisecond).Format(time.RFC3339Nano), "the second in a row waits two")
	assert.Contains(t, waits["agent:fix#1/limit1.3"], limitReset.Add(time.Millisecond).Format(time.RFC3339Nano), "an overload after a dated limit waits one step again")
}

func TestOverload_TheStatusOfAWaitingRunShowsTheOverloadAndTheNextTry(t *testing.T) {
	t.Parallel()

	h := limitedHarness(t, limitReset)
	h.overload = time.Hour
	inTurn(h, overloaded(), exited)

	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	var steps RunSteps

	waitOn(t, waiting[struct{}]{what: "the run to show the overload wait", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		var err error

		steps, err = client.Steps(testRun)

		return struct{}{}, err == nil && steps.LimitWait != nil, nil
	}})

	assert.Contains(t, steps.Notes(), "waits for the overload of login "+testLogin+" until "+limitReset.Add(time.Hour).Format(time.RFC3339))

	require.NoError(t, engine.Shutdown(t.Context()))
	receive(t, done)
}

func TestOverload_AResultThatNoWaitCuresFailsAtOnceWithNoWait(t *testing.T) {
	t.Parallel()

	denied := agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Note: "the provider asks for usage credits, and no wait buys them: add usage credits or use another model"}
	h := limitedHarness(t, limitReset)
	inTurn(h, denied)

	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)

	require.ErrorContains(t, err, "usage credits")
	assert.Len(t, h.agents.seen(), 1, "no rerun")

	for _, step := range recordsOfTestRun(t, engine) {
		assert.NotContains(t, step.StepName, "/limit", "no limit step, so no wait")
	}
}

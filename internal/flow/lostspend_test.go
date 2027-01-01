package flow

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
)

// stoppedInStep stops the engine twice while the first agent step runs with no reported cost, under a cap of max dollars for one agent run. It returns the harness,
// whose agents then cost 1.50 each.
func stoppedInStep(t *testing.T, limit float64) *harness {
	t.Helper()

	harness := newHarness(t)
	harness.opts.MaxBudget = limit
	harness.flowIs(t, `def main(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")
    agent(name = "b", prompt = "prompts/work.md", model = "m")
`)

	loseAgent(t, harness, time.Minute)
	loseAgent(t, harness, time.Minute)

	harness.agents.mu.Lock()
	harness.agents.result = func(AgentRequest) agent.Result { return costing(1.5) }
	harness.agents.mu.Unlock()

	return harness
}

func TestLostSpend_EachStopOfTheEngineCountsTheStepAtItsCapInTheLedgerAndInTheRun(t *testing.T) {
	t.Parallel()

	harness := stoppedInStep(t, 5)
	harness.opts.MaxRunBudget, harness.opts.MaxTreeBudget, harness.opts.MaxWeekBudget = 50, 50, 50
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err, "a cost that has a cap is known, so the later step starts")

	rows := spendRows(t, engine)
	require.Len(t, rows, 4)

	for _, lost := range rows[:2] {
		assert.Empty(t, lost.Session)
		assert.Equal(t, sql.NullFloat64{Float64: 5, Valid: true}, lost.Cost, "a stopped step counts at the cap of one agent run")
	}

	view, err := harness.client(t, testVersion).Steps(testRun)
	require.NoError(t, err)
	assert.InDelta(t, 13, view.Spent.Cost, 0, "the sum of the run holds the two stopped starts and the two steps that ended")
	assert.True(t, view.Spent.Estimated)
	assert.False(t, view.Spent.Unknown)

	tree, _, err := engine.treeSpend(testRun)
	require.NoError(t, err)
	assert.Equal(t, agent.Spend{Cost: 13, Estimated: true, Firm: 3}, tree, "the tree cap and the run cap read the same sum")
}

func TestLostSpend_AStepWithNoCapHoldsTheNextStepAndTheMessageNamesTheStoppedStepAndTheSetting(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(*harness){
		"run":  func(h *harness) { h.opts.MaxRunBudget = 50 },
		"tree": func(h *harness) { h.opts.MaxTreeBudget = 50 },
		"week": func(h *harness) { h.opts.MaxWeekBudget = 50 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := stoppedInStep(t, 0)
			set(harness)

			_, err := harness.engine(t).Run(testItem, testProject)

			require.ErrorContains(t, err, "the cost is unknown for the earlier agent step agent:a#1 of run "+testRun)
			require.ErrorContains(t, err, "max_budget_usd")
			assert.NotContains(t, err.Error(), "no price", "the price of the model is not the cause")
		})
	}
}

func TestLostSpend_TheRunCapHoldsTheNextStepAtTheCapOfTheStoppedSteps(t *testing.T) {
	t.Parallel()

	harness := stoppedInStep(t, 5)
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	engine.maxRunBudget = 10

	got, err := engine.checkCaps("q", testRun, "")
	require.NoError(t, err)
	require.NotNil(t, got.Stop)
	assert.Equal(t, scopeRun, got.Stop.Scope)
	assert.Contains(t, got.Stop.Note, "spent $13 (estimate)")
	assert.Contains(t, got.Stop.Note, "At least $11.5 of that sum", "the step of the two stopped starts, 5 dollars each, holds an estimate")
	assert.Contains(t, got.Stop.Note, "price() in runners.star")
}

func TestLostSpend_AResumeCountsTheStoppedAndTheFailedRunOnce(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.MaxBudget = 5
	harness.flowIs(t, fixFlow)

	loseAgent(t, harness, time.Minute)

	harness.agents.mu.Lock()
	inTurn(harness, limited(time.Time{}, 0.7), costing(0.3))
	harness.agents.mu.Unlock()

	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "neither the agent nor the usage read gives a reset time")

	client := harness.client(t, testVersion)
	_, err = resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	assertTotals(t, engine, client, 6)

	tree, _, err := engine.treeSpend(testRun)
	require.NoError(t, err)
	assert.InDelta(t, 6, tree.Cost, 1e-9, "the ledger holds the stopped start at its cap, the failed run and the run of the resume")
}

func TestSettleSpend_ARunWithNoReportCountsAtItsCapWhenItWasCutShort(t *testing.T) {
	t.Parallel()

	const session = "s"

	reported := agent.Spend{Cost: 2}
	atCap := agent.Spend{Cost: 3, Estimated: true}
	estimate := agent.Spend{Cost: 1, Estimated: true}

	for name, c := range map[string]struct {
		stopped bool
		outcome agent.Outcome
		global  float64
		step    float64
		spend   agent.Spend
		want    agent.Spend
		session string
	}{
		"a_stop_of_the_engine_counts_at_the_cap":              {stopped: true, outcome: agent.OutcomeCancelled, global: 3, want: atCap},
		"a_stop_before_the_agent_started_counts_at_the_cap":   {stopped: true, outcome: agent.OutcomeNotStarted, global: 3, want: atCap},
		"a_stop_with_no_cap_is_unknown":                       {stopped: true, outcome: agent.OutcomeCancelled, want: agent.Spend{Unknown: true}},
		"a_stop_after_a_report_keeps_the_report":              {stopped: true, outcome: agent.OutcomeCancelled, global: 3, spend: reported, want: reported, session: session},
		"a_stop_with_an_estimate_keeps_it_as_a_lost_run":      {stopped: true, outcome: agent.OutcomeCancelled, global: 3, spend: estimate, want: estimate},
		"a_timeout_counts_at_the_cap":                         {outcome: agent.OutcomeTimedOut, global: 3, want: atCap, session: session},
		"a_silent_run_counts_at_the_cap":                      {outcome: agent.OutcomeIdle, global: 3, want: atCap, session: session},
		"a_cancel_counts_at_the_cap":                          {outcome: agent.OutcomeCancelled, global: 3, want: atCap, session: session},
		"a_context_cap_counts_at_the_cap":                     {outcome: agent.OutcomeContextCap, global: 3, want: atCap, session: session},
		"a_context_cap_with_a_report_keeps_the_report":        {outcome: agent.OutcomeContextCap, global: 3, spend: reported, want: reported, session: session},
		"a_partial_count_at_a_context_cap_is_unknown":         {outcome: agent.OutcomeContextCap, spend: agent.Spend{Partial: true}, want: agent.Spend{Partial: true, Unknown: true}, session: session},
		"a_partial_count_of_a_crash_with_no_cap_is_unknown":   {outcome: agent.OutcomeExited, spend: agent.Spend{Partial: true}, want: agent.Spend{Partial: true, Unknown: true}, session: session},
		"a_partial_count_of_a_timeout_with_no_cap_is_unknown": {outcome: agent.OutcomeTimedOut, spend: agent.Spend{Partial: true}, want: agent.Spend{Partial: true, Unknown: true}, session: session},
		"a_partial_count_of_a_crash_counts_at_the_cap":        {outcome: agent.OutcomeExited, global: 3, spend: agent.Spend{Partial: true}, want: agent.Spend{Partial: true, Cost: 3, Estimated: true}, session: session},
		"a_context_cap_with_no_cap_is_unknown":                {outcome: agent.OutcomeContextCap, want: agent.Spend{Unknown: true}, session: session},
		"a_timeout_with_a_report_keeps_the_report":            {outcome: agent.OutcomeTimedOut, global: 3, spend: reported, want: reported, session: session},
		"a_timeout_with_no_cap_counts_nothing":                {outcome: agent.OutcomeTimedOut, session: session},
		"a_cancel_with_no_cap_counts_nothing":                 {outcome: agent.OutcomeCancelled, session: session},
		"an_exit_with_no_report_counts_nothing":               {outcome: agent.OutcomeExited, global: 3, session: session},
		"the_lower_cap_of_the_step_counts":                    {stopped: true, outcome: agent.OutcomeCancelled, global: 9, step: 3, want: atCap},
		"the_lower_cap_of_the_config_counts":                  {stopped: true, outcome: agent.OutcomeCancelled, global: 3, step: 9, want: atCap},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := dbos.WithCancel(newAgentRig(t).h.opened(t).ctx)
			defer cancel()

			if c.stopped {
				cancel()
			}

			engine := &Engine{ctx: ctx, maxBudget: c.global}

			got := engine.settleSpend(PhaseInput{Model: "m", MaxBudget: c.step}, PhaseOutput{Outcome: c.outcome, Session: session, Spend: c.spend}, 0)

			assert.Equal(t, c.want, got.Spend)
			assert.Equal(t, c.session, got.Session, "only the row of a lost run names no session")
		})
	}
}

func TestBound_AFreeModelReservesNothing(t *testing.T) {
	t.Parallel()

	engine := &Engine{maxBudget: 5, freeModels: map[string]bool{"local": true}}

	assert.Equal(t, sql.NullFloat64{Valid: true}, engine.bound(PhaseInput{Model: "local"}))
	assert.Equal(t, sql.NullFloat64{Float64: 5, Valid: true}, engine.bound(PhaseInput{Model: "m"}))
}

func TestWithLost_AReadThatFailsMakesTheCostUnknown(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	closed, err := ledger.Open(t.Context(), config.Database{}, t.TempDir())
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	for name, broken := range map[string]*Engine{
		"the_ledger":           {ctx: engine.ctx, ledger: closed},
		"the_steps_of_the_run": {ctx: &stepsOfOneFail{Context: engine.ctx, id: testRun}, ledger: engine.ledger},
		"the_start_of_the_run": {ctx: &failingRead{Context: engine.ctx, at: 2}, ledger: engine.ledger},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var log bytes.Buffer

			broken.logger = newLogger(&log, runRedactor(nil))

			got := broken.withLost(PhaseInput{Run: testRun, Item: testItem, Call: "agent:work#1"}, PhaseOutput{Spend: agent.Spend{Cost: 1}})

			assert.Equal(t, agent.Spend{Cost: 1, Unknown: true}, got.Spend)
			assert.Contains(t, log.String(), "its cost is unknown")
		})
	}
}

func TestUnknownCost_TheMessageNamesEachCapThatHoldsTheCost(t *testing.T) {
	t.Parallel()

	harness := stoppedInStep(t, 0)
	harness.opts.MaxRunBudget, harness.opts.MaxTreeBudget, harness.opts.MaxWeekBudget = 40, 50, 60

	_, err := harness.engine(t).Run(testItem, testProject)

	require.ErrorContains(t, err, "set agents.max_run_budget_usd (or BEEHEST_AGENTS_MAX_RUN_BUDGET_USD) and agents.max_tree_budget_usd (or BEEHEST_AGENTS_MAX_TREE_BUDGET_USD) "+
		"and agents.max_week_budget_usd (or BEEHEST_AGENTS_MAX_WEEK_BUDGET_USD) to 0 for no cap")
	require.ErrorContains(t, err, "is $40 and ")
	require.ErrorContains(t, err, "is $50 and ")
	require.ErrorContains(t, err, "is $60, but the cost is unknown for the earlier agent step agent:a#1")
}

func TestUnknownCost_AStopAtTheContextCapNamesTheStepAndTheSettingsAndNoPrice(t *testing.T) {
	t.Parallel()

	for setting, set := range map[string]func(*Options){
		"agents.max_run_budget_usd":  func(o *Options) { o.MaxRunBudget = 50 },
		"agents.max_tree_budget_usd": func(o *Options) { o.MaxTreeBudget = 50 },
		"agents.max_week_budget_usd": func(o *Options) { o.MaxWeekBudget = 50 },
	} {
		t.Run(setting, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			set(&rig.h.opts)
			// The refusal for an agent that cannot cap the cost names a price of 0: the test of the advice pins that text.
			rig.h.capsCost = func(string) bool { return true }
			rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}})

			_, err := rig.runHandoff(t, handoffFlow(strings.Replace(handoffCall("a", ""), "limit = HANDOFF_STEP_LIMIT", "limit = 0", 1)+handoffCall("b", "")))

			require.ErrorContains(t, err, "the cost is unknown for the earlier agent step agent:a#1 of run "+testRun+". That step stopped at its context cap, and the step had no cost cap")
			require.ErrorContains(t, err, "To go on past this step, set "+setting)
			assert.NotContains(t, err.Error(), "price", "beehest does not price a run that it ended")
			assert.Equal(t, []string{"agent:a"}, rig.calls())
		})
	}
}

func TestUnknownCost_TheAdviceFollowsWhetherTheAgentOfTheStepCanCapItsCost(t *testing.T) {
	t.Parallel()

	const stepCap = "Also set max_budget_usd in agents() of runners.star: a step that stops after that counts at that cap"

	for name, can := range map[string]bool{"the_agent_can_cap": true, "the_agent_cannot_cap": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.h.opts.MaxRunBudget = 50
			rig.h.capsCost = func(runner string) bool { return can && runner != "" }
			rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}})

			_, err := rig.runHandoff(t, handoffFlow(strings.Replace(handoffCall("a", ""), "limit = HANDOFF_STEP_LIMIT", "limit = 0", 1)+handoffCall("b", "")))

			require.ErrorContains(t, err, "To go on past this step, set agents.max_run_budget_usd")

			if can {
				require.ErrorContains(t, err, stepCap)
				assert.NotContains(t, err.Error(), "no option to cap the cost")

				return
			}

			require.ErrorContains(t, err, "The agent CLI of runner ")
			require.ErrorContains(t, err, " has no option to cap the cost, so a step of it with max_budget_usd does not start. "+
				"If the model of that earlier step costs nothing, as a local model does, you can keep the cap: "+
				"declare a price of 0 for it with price() in runners.star and restart beehest")
			assert.NotContains(t, err.Error(), "only way")
			assert.NotContains(t, err.Error(), stepCap)
			assert.NotContains(t, err.Error(), "runner  ", "the message names the runner of the step")
		})
	}
}

func TestUncounted_AnExecutionInARecordOrInAFailedRunIsNotLost(t *testing.T) {
	t.Parallel()

	cost := func(dollars float64) sql.NullFloat64 { return sql.NullFloat64{Float64: dollars, Valid: true} }
	row := func(id, name string, cost sql.NullFloat64) ledger.Execution {
		return ledger.Execution{ID: id, Run: testRun, Name: name, Session: "s", Cost: cost}
	}
	entry := func(spend agent.Spend, ids ...string) failedRun {
		return failedRun{Call: "agent:a#1", Spend: spend, Executions: ids}
	}

	for name, c := range map[string]struct {
		failed []failedRun
		rows   []ledger.Execution
		want   []string
	}{
		"no_record_counts_it":                          {rows: []ledger.Execution{row("x", "agent:a#1", cost(2))}, want: []string{"x"}},
		"a_failed_run_names_it":                        {failed: []failedRun{entry(agent.Spend{Cost: 2}, "x")}, rows: []ledger.Execution{row("x", "agent:a#1", cost(2)), row("y", "agent:a#1", cost(2))}, want: []string{"y"}},
		"an_old_entry_stands_for_one_of_its_cost":      {failed: []failedRun{entry(agent.Spend{Cost: 2})}, rows: []ledger.Execution{row("x", "agent:a#1", cost(3)), row("y", "agent:a#1"+ledger.RerunMark, cost(2)), row("z", "agent:a#1", cost(2))}, want: []string{"x", "z"}},
		"an_old_entry_with_no_cost_stands_for_no_cost": {failed: []failedRun{entry(agent.Spend{Unknown: true})}, rows: []ledger.Execution{row("x", "agent:a#1", cost(3)), row("y", "agent:a#1", sql.NullFloat64{})}, want: []string{"x"}},
		"an_old_entry_of_another_call":                 {failed: []failedRun{entry(agent.Spend{Cost: 2})}, rows: []ledger.Execution{row("x", "agent:b#1", cost(2))}, want: []string{"x"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := make([]string, 0, len(c.rows))
			for _, lost := range (spendRecords{run: testRun, failed: c.failed}).uncounted(c.rows) {
				got = append(got, lost.ID)
			}

			assert.Equal(t, c.want, got)
		})
	}
}

func TestCountOnce_EachExecutionCountsInOneLine(t *testing.T) {
	t.Parallel()

	x, y := paidLost{ID: "x", Cost: 2}, paidLost{ID: "y", Cost: 3}
	line := func(cost float64, ran string, lost ...paidLost) StepLine {
		return StepLine{Spend: agent.Spend{Cost: cost}, ran: []string{ran}, lost: lost}
	}

	for name, c := range map[string]struct {
		lines []StepLine
		want  []float64
	}{
		"a lost run that no other line holds stays":  {[]StepLine{line(1, "a"), line(3, "b", x)}, []float64{1, 3}},
		"a line before it is the run":                {[]StepLine{line(2, "x"), line(3, "b", x)}, []float64{2, 1}},
		"a line after it is the run":                 {[]StepLine{line(3, "b", x), line(2, "x")}, []float64{1, 2}},
		"two lines hold one lost run":                {[]StepLine{line(3, "a", x), line(6, "b", x, y)}, []float64{3, 4}},
		"a line whose cost is not on record is zero": {[]StepLine{line(2, "x"), line(0, "b", x)}, []float64{2, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			countOnce(c.lines)

			for i, want := range c.want {
				assert.InDelta(t, want, c.lines[i].Cost, 1e-9, "line %d", i)
			}
		})
	}
}

func TestStepLines_ALostRunThatAFailedRunHoldsCountsOnce(t *testing.T) {
	t.Parallel()

	phase, err := json.Marshal(PhaseOutput{Execution: "x", Spend: agent.Spend{Cost: 2}})
	require.NoError(t, err)

	records := []dbos.StepInfo{
		{StepName: phaseName, ChildWorkflowID: "phase-1", Output: string(phase)},
		{StepName: "DBOS.getResult", ChildWorkflowID: "phase-1", Output: string(phase)},
		{StepName: "agent:a#1/read1", Output: `{"outputs":{"cost_usd":2}}`},
	}
	failed := []failedRun{failedRunOf("agent:b#2", PhaseOutput{Execution: "b", Spend: agent.Spend{Cost: 3}, Lost: []paidLost{{ID: "x", Cost: 2}}})}

	lines := withFailedRuns(stepLines(moduleRegistry(t), records, runDone, false, time.Now()), failed)

	require.Len(t, lines, 2)
	assert.Equal(t, []string{"x"}, lines[0].ran, "two records of one agent run count once")
	assert.Equal(t, []string{"b"}, lines[1].ran)
	assert.InDelta(t, 3, linesSpend(lines).Cost, 1e-9)
}

func TestLostSpend_AnExecutionOfAnEarlierRunWithTheSameIDDoesNotCount(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	before, _, err := engine.ownSpend(testRun)
	require.NoError(t, err)

	seedSpend(t, engine, "old", testRun, testItem, time.Now().Add(-time.Hour), 7.0)

	got, _, err := engine.ownSpend(testRun)
	require.NoError(t, err)
	assert.Equal(t, before, got, "the retention deleted the run of that execution")

	seedSpend(t, engine, "lost", testRun, testItem, time.Now(), 7.0)

	got, _, err = engine.ownSpend(testRun)
	require.NoError(t, err)
	assert.InDelta(t, before.Cost+7, got.Cost, 1e-9, "the control: an execution of this run counts")
}

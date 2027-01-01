package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestSettleSpend_APartialCostOfAStoppedRunNeverCountsBelowTheBound(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		outcome   agent.Outcome
		global    float64
		cost      float64
		stopped   bool
		wantCost  float64
		estimated bool
		session   string
	}{
		"an_earlier_turn_counts_at_the_cap":     {outcome: agent.OutcomeTimedOut, global: 3, cost: 1, wantCost: 3, estimated: true, session: "s"},
		"a_cost_above_the_cap_stays":            {outcome: agent.OutcomeContextCap, global: 3, cost: 4, wantCost: 4, estimated: true, session: "s"},
		"a_cut_later_turn_counts_at_the_cap":    {outcome: agent.OutcomeExited, global: 3, cost: 1, wantCost: 3, estimated: true, session: "s"},
		"a_stopped_engine_keeps_a_reported_run": {outcome: agent.OutcomeCancelled, global: 3, cost: 1, stopped: true, wantCost: 3, estimated: true, session: "s"},
		"a_stopped_engine_names_no_session":     {outcome: agent.OutcomeCancelled, global: 3, stopped: true, wantCost: 3, estimated: true},
		"with_no_cap_the_cost_stays":            {outcome: agent.OutcomeTimedOut, cost: 1, wantCost: 1, estimated: true, session: "s"},
		"with_no_cap_a_full_context_keeps_it":   {outcome: agent.OutcomeContextCap, cost: 1, wantCost: 1, estimated: true, session: "s"},
		"with_no_cap_a_stopped_engine_keeps_it": {outcome: agent.OutcomeCancelled, cost: 1, stopped: true, wantCost: 1, estimated: true, session: "s"},
		"with_no_report_and_no_cap_is_as_today": {outcome: agent.OutcomeTimedOut, session: "s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := dbos.WithCancel(newAgentRig(t).h.opened(t).ctx)
			defer cancel()

			if c.stopped {
				cancel()
			}

			engine := &Engine{ctx: ctx, maxBudget: c.global}
			out := PhaseOutput{Outcome: c.outcome, Session: "s", Spend: agent.Spend{Cost: c.cost, Partial: c.cost > 0}}

			got := engine.settleSpend(PhaseInput{Model: "m"}, out, c.cost)

			assert.InDelta(t, c.wantCost, got.Cost, 1e-12)
			assert.Equal(t, c.estimated, got.Estimated)
			assert.False(t, got.Unknown)
			assert.Equal(t, c.session, got.Session)
		})
	}
}

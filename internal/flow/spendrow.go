package flow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
)

// startSpend writes the spend row of an agent execution that starts now, with the most that it can spend as its cost, and returns the id of the execution.
// The id is random, so the run id and the step number of a rewind or of a reused run give no row its identity. A failed write stops the phase before the agent starts.
func (e *Engine) startSpend(ctx context.Context, in PhaseInput) (string, error) {
	number, err := recordedStepID(ctx, in)
	if err != nil {
		return "", err
	}

	call := ledger.Call{ID: rand.Text(), Tree: in.Tree, Run: in.Run, Step: number, Item: in.Item, Name: in.ledgerName(), Login: in.Login, At: e.deps.Clock.wall(), Bound: e.bound(in)}
	if err = e.ledger.StartCall(ctx, call); err != nil {
		return "", fmt.Errorf("the agent step %s of item %s does not start: %w", in.Call, in.Item, err)
	}

	return call.ID, nil
}

// recordedStepID returns the number of the step that ctx is. A context that is no step of a run has none and reads 0.
func recordedStepID(ctx context.Context, in PhaseInput) (int, error) {
	step, isStep := ctx.(dbos.Context)
	if !isStep {
		return 0, nil
	}

	id, err := dbos.GetStepID(step)
	if err != nil {
		return 0, fmt.Errorf("read the step number of the agent step %s of item %s: %w", in.Call, in.Item, err)
	}

	return id, nil
}

// ledgerName is the name of the call in the ledger. A rerun of a call carries the mark that makes it part of the lane of the call.
func (in PhaseInput) ledgerName() string {
	if in.Rerun {
		return in.Call + ledger.RerunMark
	}

	return in.Call
}

// bound is the most dollars that the agent run of a phase can spend: the lower of the cap of the step and the cap of the config, or 0 for a model that the config declares free.
// It is not valid for a run with no cap.
func (e *Engine) bound(in PhaseInput) sql.NullFloat64 {
	if e.freeModels[in.Model] {
		return sql.NullFloat64{Valid: true}
	}

	limit := agent.LowerCap(e.maxBudget, in.MaxBudget)

	return sql.NullFloat64{Float64: limit, Valid: limit > 0}
}

// settleSpend returns the output with the cost that the caps count. A run that reported dollars keeps them. A run that a timeout, a cancel, the context cap or a stop of the engine ended with no report counts at its bound. With no bound, the context cap and a stop of the engine leave the cost unknown. A partial cost (agent.Spend.Partial) is no report: the run counts at the higher of that cost and its bound. With no bound, it keeps a cost above 0 as an estimate, and a cost of 0 leaves it unknown.
// reported is the dollars that the CLI wrote. A row that holds them keeps its session, so no count of the tokens replaces them.
func (e *Engine) settleSpend(in PhaseInput, out PhaseOutput, reported float64) PhaseOutput {
	stopped := e.ctx.Err() != nil
	unknowable := stopped || out.Outcome == agent.OutcomeContextCap
	bound := e.bound(in)
	// A stopped engine records no phase, so the row of the run is all that is left of it.
	lost := stopped && reported == 0

	if !cutShort(out, unknowable) {
		return asLost(out, lost && out.Estimated)
	}

	switch {
	case bound.Valid:
		out.Cost, out.Estimated, out.Unknown = max(out.Cost, bound.Float64), true, false
	case out.Partial && out.Cost > 0:
		// The ledger holds dollars or an unknown cost, not both, so the known dollars stay and count.
		out.Estimated = true
	case out.Partial || unknowable:
		out.Unknown = true
	}

	return asLost(out, lost)
}

// asLost empties the session of the output when lost is true. Its row in the ledger is then the row of a lost run, so the sums keep the mark of an estimate.
func asLost(out PhaseOutput, lost bool) PhaseOutput {
	if lost {
		out.Session = ""
	}

	return out
}

// cutShort says whether the run ended with no report of its whole cost. cut is true when the context cap or a stop of the engine ended it.
func cutShort(out PhaseOutput, cut bool) bool {
	if out.Partial {
		return true
	}

	if out.Cost > 0 || out.Estimated {
		return false
	}

	return cut || slices.Contains([]agent.Outcome{agent.OutcomeTimedOut, agent.OutcomeIdle, agent.OutcomeCancelled}, out.Outcome)
}

// withLost adds the cost of the lost executions of the call to the output of its phase, and names them, so the run cap and the status count them.
// The output of a stopped engine is not on record and stays as it is. No sum reads the cost of a phase that a cap stopped, so its lost executions stay in the ledger sum.
// A read that fails makes the cost unknown.
func (e *Engine) withLost(in PhaseInput, out PhaseOutput) PhaseOutput {
	if e.ctx.Err() != nil || out.CapStop != nil {
		return out
	}

	lost, err := e.lostOfCall(in, out.Execution)
	if err != nil {
		e.logger.WarnContext(e.ctx, "cannot read the cost of the lost runs of the agent step; its cost is unknown", "item", in.Item, "step", in.Call, "error", err)

		out.Unknown = true

		return out
	}

	out.Spend = out.Plus(ledgerSpend(ledger.SumOf(lost)))
	for _, execution := range lost {
		out.Lost = append(out.Lost, paidLost{ID: execution.ID, Cost: execution.Cost.Float64})
	}

	return out
}

// lostOfCall lists the lost executions of the call of the phase, without the execution that the phase ran.
func (e *Engine) lostOfCall(in PhaseInput, ran string) ([]ledger.Execution, error) {
	_, lost, err := e.readSpend(in.Run)

	return slices.DeleteFunc(lost, func(execution ledger.Execution) bool {
		return execution.ID == ran || executedCall(execution) != in.Call
	}), err
}

// endSpend sets the cost and the session of the execution when the agent exits. A cost that is unknown is NULL. A failed write is logged and the row keeps the cost of its start,
// which is its bound. The write does not end with the step: a stopped step still spent its money.
func (e *Engine) endSpend(ctx context.Context, execution string, in PhaseInput, out PhaseOutput) {
	cost := sql.NullFloat64{Float64: out.Cost, Valid: !out.Unknown}

	if err := e.ledger.EndCall(context.WithoutCancel(ctx), execution, out.Session, cost); err != nil {
		e.logger.WarnContext(ctx, "cannot set the cost of the agent call; the ledger holds its cost cap, or no cost for a call with no cap", "item", in.Item, "step", in.Call, "error", err)
	}
}

// paid returns the reader of the cost that the item run holds for a session: its step records and its lost executions, which the run cap sums, so a cost that is taken away from a run is always in that sum.
// A failed read is logged and gives 0, so a cap stops early, never late.
func (e *Engine) paid(ctx context.Context, in PhaseInput) func(session string) float64 {
	return func(session string) float64 {
		held, lost, err := e.readSpend(in.Run) //nolint:contextcheck // the read must not record a step of the run, so it takes the context of the engine
		if err != nil {
			e.logger.WarnContext(ctx, "cannot read the cost of the earlier runs of the session; the cost of this run can hold it too", "item", in.Item, "step", in.Call, "error", err)

			return 0
		}

		lost = slices.DeleteFunc(lost, func(execution ledger.Execution) bool { return execution.Session != session })

		return recordedCost(held.steps, session) + ledger.SumOf(lost).Dollars
	}
}

// ledgerSpend turns a sum of the ledger into the spend of a cap check.
func ledgerSpend(sum ledger.Sum) agent.Spend {
	spent := agent.Spend{Cost: sum.Dollars, Estimated: sum.Rough > 0, Unknown: len(sum.Unpriced) > 0}
	if spent.Estimated {
		spent.Firm = sum.Dollars - sum.Rough
	}

	return spent
}

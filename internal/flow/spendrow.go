package flow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
)

// startSpend writes the spend row of an agent execution that starts now, with an unknown cost, and returns the id of the execution.
// The id is random, so the run id and the step number of a rewind or of a reused run give no row its identity. A failed write stops the phase before the agent starts.
func (e *Engine) startSpend(ctx context.Context, in PhaseInput) (string, error) {
	number, err := recordedStepID(ctx, in)
	if err != nil {
		return "", err
	}

	call := ledger.Call{ID: rand.Text(), Tree: in.Tree, Run: in.Run, Step: number, Item: in.Item, Name: in.ledgerName(), At: e.deps.Clock.wall()}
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

// endSpend sets the cost and the session of the execution when the agent exits. A cost that is unknown stays NULL. A failed write is logged and the row keeps its unknown cost,
// so the budget checks refuse the next step until the owner repairs the row. The write does not end with the step: a stopped step still spent its money.
func (e *Engine) endSpend(ctx context.Context, execution string, in PhaseInput, out PhaseOutput) {
	cost := sql.NullFloat64{Float64: out.Cost, Valid: !out.Unknown}

	if err := e.ledger.EndCall(context.WithoutCancel(ctx), execution, out.Session, cost); err != nil {
		e.logger.WarnContext(ctx, "cannot set the cost of the agent call; the ledger holds it as unknown", "item", in.Item, "step", in.Call, "error", err)
	}
}

// paid returns the reader of the cost that the step records of the item run hold for a session: the records that the run cap sums, so a cost that is taken away from a run is always in that sum.
// The cost of a lost run is in no step record, whatever the ledger holds, so it stays in the cost of the run that resumes it. A failed read is logged and gives 0, so a cap stops early, never late.
func (e *Engine) paid(ctx context.Context, in PhaseInput) func(session string) float64 {
	return func(session string) float64 {
		records, err := dbos.GetWorkflowSteps(e.ctx, in.Run, dbos.WithStepsLoadOutput(true))
		if err != nil {
			e.logger.WarnContext(ctx, "cannot read the cost of the earlier runs of the session; the cost of this run can hold it too", "item", in.Item, "step", in.Call, "error", err)
		}

		return recordedCost(records, session)
	}
}

// ledgerSpend turns a sum of the ledger into the spend of a cap check.
func ledgerSpend(sum ledger.Sum) agent.Spend {
	return agent.Spend{Cost: sum.Dollars, Unknown: len(sum.Unpriced) > 0}
}

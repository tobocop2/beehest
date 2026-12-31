package flow

import (
	"context"
	"database/sql"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/ledger"
)

// LostCounter is the agents that can price a lost start from what its CLI left on disk. ok is false when they cannot count every token of the start.
type LostCounter interface {
	CountLost(ctx context.Context, login, model, session string, since time.Time) (dollars float64, ok bool)
}

// priceLost gives the newest lost execution of the call the price of its tokens in place of its cost cap, when the agents can count them all.
// It runs before the look at the caps, so that a lost start does not hold its own call at a cap that it did not reach. A lost execution keeps its
// empty session, so the sums still show an estimate. It records no step, and a repeat writes the same cost.
func (e *Engine) priceLost(ctx dbos.Context, in PhaseInput) {
	counter, counts := e.deps.Agents.(LostCounter)
	if !counts {
		return
	}

	if err := e.countLost(ctx, counter, in); err != nil {
		e.logger.WarnContext(ctx, "cannot count the tokens of the lost agent step; its cost stays at its cap", "item", in.Item, "step", in.Call, "error", err)
	}
}

// countLost writes the price of the newest lost execution of the call.
func (e *Engine) countLost(ctx dbos.Context, counter LostCounter, in PhaseInput) error {
	// Only a phase that a stop or a crash ended has a session already.
	session, err := e.savedSession(workflowID(ctx))
	if err != nil || session == "" {
		return err
	}

	row, found, err := e.newestLost(in)
	if err != nil || !found {
		return err
	}

	dollars, ok := counter.CountLost(ctx, in.Login, in.Model, session, row.At)
	if !ok {
		return nil
	}

	return e.ledger.EndCall(context.WithoutCancel(ctx), row.ID, "", sql.NullFloat64{Float64: dollars, Valid: true})
}

// newestLost is the newest lost execution of the call, when it has no session. The count of the answers takes each answer from the start of the
// execution on, so an older execution is not priced: its count would hold the answers of the newer one, which has its own cost.
func (e *Engine) newestLost(in PhaseInput) (ledger.Execution, bool, error) {
	lost, err := e.lostOfCall(in, "")
	if len(lost) == 0 {
		return ledger.Execution{}, false, err
	}

	row := lost[len(lost)-1]

	return row, row.Session == "", err
}

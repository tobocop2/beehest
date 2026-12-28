package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
)

// paidLost is an agent execution that ended with no record, and the dollars of it that the cost of a later agent run holds.
type paidLost struct {
	ID   string  `json:"id"`
	Cost float64 `json:"cost_usd,omitempty"`
}

// spendRecords is one read of what an item run holds of the cost of its agents: its step records and the entries of its failed runs.
type spendRecords struct {
	run    string
	steps  []dbos.StepInfo
	failed []failedRun
}

// readRecords reads the step records and the failed runs of a run.
func readRecords(ctx storeView, run string) (spendRecords, error) {
	steps, err := dbos.GetWorkflowSteps(ctx.flow, run, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return spendRecords{}, fmt.Errorf("read the steps of %s: %w", run, err)
	}

	failed, err := readFailedRuns(ctx, run)

	return spendRecords{run: run, steps: steps, failed: failed}, err
}

// readSpend reads what a run holds of the cost of its agents, and its lost executions.
// The read goes through the context of the engine, not the one of the run: a library call on the context of a run records a step of its own.
func (e *Engine) readSpend(run string) (spendRecords, []ledger.Execution, error) {
	held, err := readRecords(e.store(), run)
	if err != nil {
		return spendRecords{}, nil, err
	}

	lost, _, err := e.lostOf(e.ctx, held)

	return held, lost, err
}

// lostOf lists the executions of the run whose cost is in no record of it: a stop, a crash or a cancel ended the phase of each one first.
// The records are read before the ledger, so an execution that ends between the two reads is in the list and not left out of both.
// A run id comes back after the retention deletes its run, so an execution from before the start of the run belongs to an earlier run.
// running is true when an agent of the run still runs in this process, so its cost is not in the list.
func (e *Engine) lostOf(ctx context.Context, held spendRecords) (lost []ledger.Execution, running bool, err error) {
	created, err := e.createdAt(held.run)
	if err != nil {
		return nil, false, err
	}

	rows, running, err := e.ledger.RunExecutions(ctx, held.run)
	if err != nil {
		return nil, false, err
	}

	return held.uncounted(slices.DeleteFunc(rows, func(row ledger.Execution) bool { return row.At.Before(created) })), running, nil
}

// spentOf makes the step lines of the records of a run and sums them with its lost executions: the sum that the run cap reads.
func (e *Engine) spentOf(held spendRecords, lost []ledger.Execution) ([]StepLine, agent.Spend) {
	lines := withFailedRuns(stepLines(e.store().registry, held.steps, "", false, time.Time{}), held.failed)

	return lines, linesSpend(lines).Plus(ledgerSpend(ledger.SumOf(lost)))
}

// paidOf is what one run paid for its agents, from its step records. The cost of an agent that still runs is not known yet, so it marks the sum unknown.
func (e *Engine) paidOf(ctx context.Context, run string, records []dbos.StepInfo) (agent.Spend, error) {
	failed, err := readFailedRuns(e.store(), run)
	if err != nil {
		return agent.Spend{}, err
	}

	held := spendRecords{run: run, steps: records, failed: failed}

	lost, running, err := e.lostOf(ctx, held)
	if err != nil {
		return agent.Spend{}, fmt.Errorf("read the lost agent runs of %s: %w", run, err)
	}

	_, spent := e.spentOf(held, lost)
	spent.Unknown = spent.Unknown || running

	return spent, nil
}

// createdAt is the time that the store holds for the creation of a run, in the milliseconds of the ledger, or the zero time for a run that the store does not hold. A resume keeps it.
func (e *Engine) createdAt(run string) (time.Time, error) {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(run))
	if err != nil || len(rows) == 0 {
		return time.Time{}, err
	}

	return rows[0].CreatedAt.Truncate(time.Millisecond), nil
}

// uncounted leaves out each execution whose cost a phase record or a failed run holds.
func (r spendRecords) uncounted(rows []ledger.Execution) []ledger.Execution {
	counted := r.counted()
	rows = slices.DeleteFunc(rows, func(row ledger.Execution) bool { return counted[row.ID] })

	for _, entry := range r.failed {
		if len(entry.Executions) > 0 {
			continue
		}

		// An entry of an earlier build names no execution, so it stands for one of the same call with the same cost.
		if at := slices.IndexFunc(rows, entry.isOf); at >= 0 {
			rows = slices.Delete(rows, at, at+1)
		}
	}

	return rows
}

// counted holds the ids of the executions that the phase records and the failed runs name. The cost of a phase that failed is in the failed runs only.
func (r spendRecords) counted() map[string]bool {
	ids := map[string]bool{}
	count := func(executions []string) {
		for _, id := range executions {
			ids[id] = true
		}
	}

	for _, step := range r.steps {
		if step.ChildWorkflowID != "" && step.Error == nil {
			decodeThen(step.Output, func(phase PhaseOutput) { count(phase.executions()) })
		}
	}

	for _, entry := range r.failed {
		count(entry.Executions)
	}

	return ids
}

// holds notes the executions of an agent run whose cost the line holds. Two records of one agent run count once.
func (l *StepLine) holds(run failedRun) {
	ran := run.ran()
	if slices.ContainsFunc(ran, func(id string) bool { return slices.Contains(l.ran, id) }) {
		return
	}

	l.ran, l.lost = append(l.ran, ran...), append(l.lost, run.Lost...)
}

// countOnce takes the cost of a lost execution out of a line when another line or an earlier record holds it too.
// A call can take over the cost of a finished agent run that its walk left out, and a later resume can keep that run for its own call.
func countOnce(lines []StepLine) {
	counted := map[string]bool{}

	for _, line := range lines {
		for _, id := range line.ran {
			counted[id] = true
		}
	}

	for i := range lines {
		for _, lost := range lines[i].lost {
			if counted[lost.ID] {
				lines[i].Cost = max(0, lines[i].Cost-lost.Cost)
			}

			counted[lost.ID] = true
		}
	}
}

// isOf says whether the execution has the call and the cost of the failed run.
func (r failedRun) isOf(row ledger.Execution) bool {
	return executedCall(row) == r.Call && row.Cost.Valid != r.Unknown && (r.Unknown || row.Cost.Float64 == r.Cost)
}

// executedCall is the call of an execution, without the mark of a rerun.
func executedCall(row ledger.Execution) string { return strings.TrimSuffix(row.Name, ledger.RerunMark) }

package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// childID is the id that DBOS gives to the child that a run starts at a step.
func childID(run string, step int) string { return fmt.Sprintf("%s-%d", run, step) }

// phaseOver reports whether a phase ended with no result, so the run starts its call again as a new phase.
func phaseOver(row dbos.WorkflowStatus) bool {
	state := stateOf(row.Status)

	return state == runFailed || state == runCancelled
}

// nextPhaseID returns the id of the phase that the run starts at its next step.
func (e *Engine) nextPhaseID(ctx dbos.Context, run string, dropped ...string) (string, error) {
	reached, err := dbos.GetStepID(ctx)
	if err != nil {
		return "", fmt.Errorf("read the step number: %w", err)
	}

	return e.freePhaseID(childID(run, reached+1), dropped...)
}

// freePhaseID returns the id of the next phase of a call whose first phase has the id first: that id, or the next of -again2, -again3 after each phase that ended with no result
// or that is in dropped. A run id ends in -r<n> or -p<n>, so no command takes the id of a phase for the id of a run.
func (e *Engine) freePhaseID(first string, dropped ...string) (string, error) {
	id := first

	for rerun := 2; ; rerun++ {
		rows, err := e.store().Exact(dbos.WithFilterWorkflowIDs(id))
		if err != nil {
			return "", fmt.Errorf("read the phase %s: %w", id, err)
		}

		if len(rows) == 0 || !phaseOver(rows[0]) && !slices.Contains(dropped, id) {
			return id, nil
		}

		id = fmt.Sprintf("%s-again%d", first, rerun)
	}
}

// startedPhase is a phase with the input that it runs with and the time when the run made it.
type startedPhase struct {
	PhaseInput

	made time.Time
}

// startedPhases reads the phases that match opts, the oldest first, which is the order of the store.
func startedPhases(c storeView, opts ...dbos.ListWorkflowsOption) ([]startedPhase, error) {
	rows, err := c.List(append(opts, dbos.WithFilterName(phaseName), dbos.WithFilterLoadInput(true))...)
	if err != nil {
		return nil, fmt.Errorf("list the agent phases: %w", err)
	}

	phases := make([]startedPhase, len(rows))

	for i, row := range rows {
		if err := json.Unmarshal([]byte(fmt.Sprint(row.Input)), &phases[i].PhaseInput); err != nil {
			return nil, fmt.Errorf("read the input of %s: %w", row.ID, err)
		}

		phases[i].made = row.CreatedAt
	}

	return phases, nil
}

// newPhaseIDs lists the phases of the records that are not the first of their call.
func newPhaseIDs(run string, records []dbos.StepInfo) []string {
	var ids []string

	for _, record := range records {
		if record.StepName == phaseName && record.ChildWorkflowID != childID(run, record.StepID) {
			ids = append(ids, record.ChildWorkflowID)
		}
	}

	return ids
}

// showNewPhases gives the line of each call that a resume ran as a new phase the runner and the model of that phase. The render step keeps those of the first one.
func showNewPhases(c storeView, run string, records []dbos.StepInfo, lines []StepLine) error {
	ids := newPhaseIDs(run, records)
	if len(ids) == 0 {
		return nil
	}

	phases, err := startedPhases(c, dbos.WithFilterWorkflowIDs(ids...))

	for _, phase := range phases {
		if at := slices.IndexFunc(lines, func(line StepLine) bool { return line.Name == phase.Call }); at >= 0 {
			lines[at].Login, lines[at].Model = phase.Login, phase.Model
		}
	}

	return err
}

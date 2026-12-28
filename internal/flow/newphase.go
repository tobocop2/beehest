package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
)

// childID is the id that DBOS gives to the child that a run starts at a step.
func childID(run string, step int) string { return fmt.Sprintf("%s-%d", run, step) }

// phaseOver reports whether a phase ended with no result, so the run starts its call again as a new phase.
func phaseOver(row dbos.WorkflowStatus) bool {
	state := stateOf(row.Status)

	return state == runFailed || state == runCancelled
}

// nextPhaseID returns the id of the phase that the run starts at its next step for in.
func (e *Engine) nextPhaseID(ctx dbos.Context, in PhaseInput) (string, error) {
	reached, err := dbos.GetStepID(ctx)
	if err != nil {
		return "", fmt.Errorf("read the step number: %w", err)
	}

	id, err := e.finishedPhaseID(in)
	if id != "" || err != nil {
		return id, err
	}

	return e.freePhaseID(childID(in.Run, reached+1), in)
}

// freePhaseID returns the id of the next phase of a call whose first phase has the id first: that id, or the next of -again2, -again3 after each phase that ended with no result, that answers another ask or that a call of the run took already.
// A run id ends in -r<n> or -p<n>, so no command takes the id of a phase for the id of a run.
func (e *Engine) freePhaseID(first string, in PhaseInput) (string, error) {
	id := first

	for rerun := 2; ; rerun++ {
		rows, err := e.store().Exact(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterLoadInput(true))
		if err != nil {
			return "", fmt.Errorf("read the phase %s: %w", id, err)
		}

		if len(rows) == 0 {
			e.warnMoved(in)

			return id, nil
		}

		if !phaseOver(rows[0]) && !answersOther(rows[0], in) && !slices.Contains(in.taken, id) {
			return id, nil
		}

		id = fmt.Sprintf("%s-again%d", first, rerun)
	}
}

// warnMoved says that a call which a changed workflow file moved starts a new agent. The caller found no phase under the new id, so a replay says nothing.
func (e *Engine) warnMoved(in PhaseInput) {
	if in.moved {
		e.logger.Warn("the workflow file changed, and no earlier agent run is at the place of this step in the file. The step starts a new agent, which costs again", "item", in.Item, "step", in.Call)
	}
}

// finishedPhaseID returns the id of the next agent run of a call that a resume kept and that answers the ask of in, or an empty id when there is none.
// The call takes its runs in the order in which it had them, the refused and the limited ones too, so a walk records the cost of each one again. A run before the one that answers can have another ask: the model changed between two tries.
func (e *Engine) finishedPhaseID(in PhaseInput) (string, error) {
	for _, id := range in.finished {
		rows, err := e.store().Exact(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterLoadInput(true))
		if err != nil {
			return "", fmt.Errorf("read the finished phase %s: %w", id, err)
		}

		if len(rows) > 0 && !answersOther(rows[0], in) {
			return in.finished[0], nil
		}
	}

	return "", nil
}

// agentAsk is what a call asks its agent for.
type agentAsk struct {
	place                                    callPlace
	prompt, model, resume, data, at, outputs string
	noEdits                                  bool
}

// askOf returns what the call of in asks for.
func askOf(in PhaseInput) agentAsk {
	return agentAsk{
		place: in.Place, prompt: in.Prompt, model: in.Model, resume: in.Resume, data: in.Data, at: in.At,
		outputs: strings.Join(in.Outputs, "\n"), noEdits: in.NoEdits,
	}
}

// answersOther reports whether the finished phase answers another ask than in. A resume that takes another path, or that reads a changed prompt or model, can reach its step.
func answersOther(row dbos.WorkflowStatus, in PhaseInput) bool {
	var was PhaseInput

	if stateOf(row.Status) != runDone || json.Unmarshal([]byte(fmt.Sprint(row.Input)), &was) != nil {
		return false
	}

	// The paths in the prompt hold the numbered name of the call, which another walk can change.
	in.Prompt = strings.ReplaceAll(in.Prompt, model.SafeName(in.Call), model.SafeName(was.Call))

	// The model of a run on the fallback is the one of the fallback. It says nothing about the model that the call asks for.
	if was.OnFallback {
		in.Model = was.Model
	}

	return askOf(was) != askOf(in)
}

// startedPhase is a phase with the input that it runs with, its id and the time when the run made it. row is its row in the store, which is empty for a phase that this walk started.
type startedPhase struct {
	PhaseInput

	id   string
	made time.Time
	row  dbos.WorkflowStatus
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

		phases[i].id, phases[i].made, phases[i].row = row.ID, row.CreatedAt, row
	}

	return phases, nil
}

// phaseIDs lists the phases of the records.
func phaseIDs(records []dbos.StepInfo) []string {
	var ids []string

	for _, record := range records {
		if record.StepName == phaseName && record.ChildWorkflowID != "" {
			ids = append(ids, record.ChildWorkflowID)
		}
	}

	return ids
}

// showRunners gives the line of each call the runner and the model of its last start, which is their only record.
func showRunners(c storeView, records []dbos.StepInfo, lines []StepLine) error {
	ids := phaseIDs(records)
	if len(ids) == 0 {
		return nil
	}

	phases, err := startedPhases(c, dbos.WithFilterWorkflowIDs(ids...))

	for _, phase := range phases {
		if at := slices.IndexFunc(lines, func(line StepLine) bool { return slices.Contains(line.phases, phase.id) }); at >= 0 {
			lines[at].Login, lines[at].Model = phase.Login, phase.Model
		}
	}

	return err
}

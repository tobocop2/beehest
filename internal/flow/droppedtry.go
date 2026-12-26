package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// The ends of the names of the two steps of a try of an agent call that a resume reads: the one that readies the output file, and the one that reads what the run left.
const (
	clearSub = "/clear"
	readSub  = "/read"
)

// clearedTry is the record of the step that readies the output file of a try.
type clearedTry struct {
	// Dropped are the finished agent runs of the call that a resume left out of the history, so the try starts a new run under the next free id.
	Dropped []string `json:"dropped,omitempty"`
	// StartTracked is the start of the tracked files that the first dropped run read.
	StartTracked *TrackedStart `json:"start_tracked,omitempty"`
}

// droppedRun is a finished agent run that no step of the history holds any more.
type droppedRun struct {
	id  string
	out PhaseOutput
}

// refusedTry reports whether the step at i is the read that refused the output file of the last try of an agent call, and returns the id of the step
// that readies the file for that try. A resume goes back to it, so the agent runs again. A refusal that allows no other try is no such step.
func refusedTry(steps []dbos.StepInfo, i int) (int, bool) {
	call, try, isRead := readOfTry(steps[i].StepName)
	at := stepNamed(steps[:i], call+clearSub+strconv.Itoa(try))

	if !isRead || at < 0 || !refusedOutput(steps[i]) || stepNamed(steps[i+1:], call+clearSub+strconv.Itoa(try+1)) >= 0 {
		return 0, false
	}

	return steps[at].StepID, true
}

// readOfTry returns the call and the try of the name of a read step of an agent call.
func readOfTry(name string) (call string, try int, ok bool) {
	at := strings.LastIndex(name, readSub)
	if at < 0 {
		return "", 0, false
	}

	try, err := strconv.Atoi(name[at+len(readSub):])

	return name[:at], try, err == nil
}

// stepNamed returns the place of the step with the name, or -1.
func stepNamed(steps []dbos.StepInfo, name string) int {
	return slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == name })
}

// refusedOutput reports whether a read step recorded a problem of the output file that another try can cure.
func refusedOutput(step dbos.StepInfo) bool {
	text, isText := step.Output.(string)

	var done stepResult

	return isText && json.Unmarshal([]byte(text), &done) == nil && done.Note != "" && !done.Final
}

// readyOutput empties the output file of a try and names the finished agent runs after this step that the try must not take. It keeps the file, and
// names none, when the output of the last of those runs passes its check.
func (s *script) readyOutput(ctx context.Context, a agentArgs, in PhaseInput) (clearedTry, error) {
	later, err := s.laterRuns(ctx, in)
	if err != nil {
		return clearedTry{}, err
	}

	if len(later) == 0 {
		return clearedTry{}, a.emptyOutput()
	}

	passes, err := a.passes(ctx, later[len(later)-1].out)
	if err != nil || passes {
		return clearedTry{}, err
	}

	cleared := clearedTry{StartTracked: later[0].out.StartTracked}
	for _, run := range later {
		cleared.Dropped = append(cleared.Dropped, run.id)
	}

	return cleared, a.emptyOutput()
}

// laterRuns lists the finished agent runs of the call that started at a later step than this one, the oldest first. Only a history that a rewind
// dropped holds one.
func (s *script) laterRuns(ctx context.Context, in PhaseInput) ([]droppedRun, error) {
	here, stepErr := recordedStepID(ctx, in)
	later, err := s.e.runsAfter(workflowID(s.ctx), here, in.Call)

	return later, errors.Join(stepErr, err)
}

// runsAfter lists the finished agent runs of the call of run that started at a step number above here, with their outputs.
func (e *Engine) runsAfter(run string, here int, call string) ([]droppedRun, error) {
	ids, err := e.runsFromStep(run, here)
	if err != nil || len(ids) == 0 {
		return nil, err
	}

	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(ids...), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return nil, fmt.Errorf("read the earlier agent runs of run %s: %w", run, err)
	}

	return runsOfCall(rows, call)
}

// runsFromStep lists the ids of the finished agent runs of run that started at a step number above here. It loads no input and no output.
func (e *Engine) runsFromStep(run string, here int) ([]string, error) {
	rows, err := e.store().List(dbos.WithFilterParentWorkflowID(run), dbos.WithFilterName(phaseName), dbos.WithFilterStatus(dbos.WorkflowStatusSuccess))
	if err != nil {
		return nil, fmt.Errorf("list the earlier agent runs of run %s: %w", run, err)
	}

	var ids []string

	for _, row := range rows {
		if phaseStep(run, row.ID) > here {
			ids = append(ids, row.ID)
		}
	}

	return ids, nil
}

// runsOfCall picks the agent runs of the call and reads their outputs.
func runsOfCall(rows []dbos.WorkflowStatus, call string) ([]droppedRun, error) {
	var later []droppedRun

	for _, row := range rows {
		var in PhaseInput

		var out PhaseOutput

		err := errors.Join(json.Unmarshal([]byte(fmt.Sprint(row.Input)), &in), json.Unmarshal([]byte(fmt.Sprint(row.Output)), &out))
		if err != nil {
			return nil, fmt.Errorf("read the agent run %s: %w", row.ID, err)
		}

		if in.Call == call {
			later = append(later, droppedRun{id: row.ID, out: out})
		}
	}

	return later, nil
}

// phaseStep returns the step number in the id of an agent run of run, or 0 for another id.
func phaseStep(run, id string) int {
	number, _, _ := strings.Cut(strings.TrimPrefix(id, run+"-"), "-")
	step, err := strconv.Atoi(number)
	if err != nil {
		return 0
	}

	return step
}

// passes reports whether the output that a finished agent run left passes the check of the call.
func (a agentArgs) passes(ctx context.Context, ended PhaseOutput) (bool, error) {
	done, err := a.readAll(ctx, map[string]any{"stop": agentStopOf(ended.Outcome, a.timeoutAsStop)}, ended)

	return done.Note == "", err
}

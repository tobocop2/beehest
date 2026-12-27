package flow

import (
	"context"
	"encoding/json"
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

// keptStream is the stream of an item run that holds what the read of each agent run made. A rewind keeps the entries of a stream,
// so a read that runs again after a rewind gives the result that it gave before.
const keptStream = "agent_results"

// keptResult is one entry of the stream of read results: the id of the agent run and what its read made of it.
type keptResult struct {
	Key    string     `json:"key"`
	Result stepResult `json:"result"`
}

// clearedTry is the record of the step that readies the output file of a try.
type clearedTry struct {
	// Replay is true for a try whose agent run finished before a resume: the step leaves the output file as it is.
	Replay bool `json:"replay,omitempty"`
}

// agentAsk is what a call asks its agent for. A finished agent run answers a call only when both ask the same.
type agentAsk struct {
	call, prompt, model, resume, data, at, file, outputs string
	noEdits, subagents                                   bool
}

func agentAskOf(in PhaseInput) agentAsk {
	return agentAsk{
		call: in.Call, prompt: in.Prompt, model: in.Model, resume: in.Resume, data: in.Data, at: in.At, file: in.OutputFile,
		outputs: strings.Join(in.Outputs, "\x00"), noEdits: in.NoEdits, subagents: in.Subagents,
	}
}

// ownRun returns the oldest agent run of the run that answers in and that this execution has not taken, or an empty id.
func (s *script) ownRun(in PhaseInput) (string, error) {
	run := workflowID(s.ctx)

	phases, err := startedPhases(s.e.store(), dbos.WithFilterParentWorkflowID(run))
	if err != nil {
		return "", fmt.Errorf("find the earlier agent runs of run %s: %w", run, err)
	}

	for _, was := range phases {
		if !phaseOver(was.row) && !s.attached[was.row.ID] && agentAskOf(was.PhaseInput) == agentAskOf(in) {
			return was.row.ID, nil
		}
	}

	return "", nil
}

// attach notes that this execution took the agent run, so no later start takes it again.
func (s *script) attach(run string) {
	if s.attached == nil {
		s.attached = map[string]bool{}
	}

	s.attached[run] = true
}

// readOnce returns what the read of the agent run made. replayed is true for an agent run that finished before a resume: such a run is not read a
// second time into an accepted result, because the folder holds the work of later steps.
func (s *script) readOnce(ctx context.Context, a agentArgs, ended PhaseOutput, replayed bool) (stepResult, error) {
	return s.keepOnce(ctx, ended.run, func() (stepResult, error) {
		done, err := readAgent(ctx, a, ended)
		if err == nil && replayed && done.Note == "" {
			err = s.cannotRepeat(a.step)
		}

		return done, err
	})
}

// keepOnce returns the result kept under key, or makes it now and keeps it. ctx is the context of the step body that calls it, so the write adds no step.
func (s *script) keepOnce(ctx context.Context, key string, produce func() (stepResult, error)) (stepResult, error) {
	step, _ := ctx.(dbos.Context) //nolint:errcheck // the workflow library runs every step body with a DBOS context

	kept, found, err := s.keptOf(step, key)
	if err != nil || found {
		return kept, err
	}

	done, err := produce()
	if err != nil {
		return stepResult{}, err
	}

	return done, dbos.WriteStream(step, keptStream, keptResult{Key: key, Result: done})
}

// keptOf returns the result kept under key, and false when there is none. step is the context of the step body, which the stream library decodes with.
func (s *script) keptOf(step dbos.Context, key string) (stepResult, bool, error) {
	id := workflowID(s.ctx)

	kept, _, err := dbos.ReadStream[keptResult](step, id, keptStream, dbos.WithReadStreamSnapshot())
	if err != nil {
		return stepResult{}, false, fmt.Errorf("read the results of the agent runs of run %s: %w", id, err)
	}

	at := slices.IndexFunc(kept, func(one keptResult) bool { return one.Key == key })
	if at < 0 {
		return stepResult{}, false, nil
	}

	return kept[at].Result, true, nil
}

// cannotRepeat is the stop of a resume at a finished agent step of an earlier build, which kept no result of it.
func (s *script) cannotRepeat(step string) error {
	root, err := rootRun(s.e.store(), workflowID(s.ctx))
	if err != nil {
		return fmt.Errorf("find the item tree of item %s: %w", s.in.Item, err)
	}

	item, found := itemOfRun(root)
	if !found {
		item = s.in.Item
	}

	return fmt.Errorf("the resume cannot repeat the finished step %s: an earlier build of beehest ran it and kept no record of its result. "+
		"%s", step, startOverStep(root, item))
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

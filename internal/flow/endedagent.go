package flow

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// clearSub starts the end of the name of the step that empties the output file of a try.
const clearSub = "/clear"

// readSub starts the end of the name of the step that reads what the agent of a try left.
const readSub = "/read"

// spentSub starts the end of the name of the step that holds only the cost of a limited run, whose limit step failed.
const spentSub = "/spent"

// endedAttribute names the attribute of a run that holds what a resume keeps of its finished agent runs. Only a resume writes it, while the run is ended, so every replay of the run reads the same value.
const endedAttribute = "agent_ended"

// endedAgent is what a resume keeps of one ended agent run. Record and Commit are the JSON texts of the records that the rewind dropped, so a call that takes the agent run again gets the result that it had.
type endedAgent struct {
	// Run is the run whose resume kept it. A fork copies the attributes of its source, and the calls of the fork take no agent run by this copy.
	Run string `json:"run,omitempty"`
	// Place is the place of the call that started the agent run, from the input of that run. A call finds its kept runs by it.
	Place callPlace `json:"place,omitzero"`
	// Step is the name of the step that last recorded how the agent run ended, such as agent:fix#1/read2. Its end gives the try and the limit, see agentRunEnd.
	Step string `json:"step,omitempty"`
	// Record is the record of Step. It is empty for a step that holds only the cost of a limited run, whose limit step failed.
	Record string `json:"record,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Retry is true for the agent run whose refused output ended the run: the call gets one more try after it.
	Retry bool `json:"retry,omitempty"`
}

// or returns e with what it leaves empty from was.
func (e endedAgent) or(was endedAgent) endedAgent {
	return endedAgent{
		Run: cmp.Or(e.Run, was.Run), Place: cmp.Or(e.Place, was.Place), Step: cmp.Or(e.Step, was.Step), Record: cmp.Or(e.Record, was.Record), Commit: cmp.Or(e.Commit, was.Commit), Retry: e.Retry || was.Retry,
	}
}

// endedAgents maps the id of an agent run to what a resume keeps of it.
type endedAgents map[string]endedAgent

// endedRuns returns the ids of the agent runs that the resumes of run kept of the call at place and that the walk did not take yet, in the order in which the call ran them.
func (e endedAgents) endedRuns(run string, place callPlace, taken []string) []string {
	ends := map[string]agentRunEnd{}

	for id, one := range e {
		if end, isEnd := agentRunEndOf(one.Step); isEnd && one.Place == place && one.Run == run && !slices.Contains(taken, id) {
			ends[id] = end
		}
	}

	return slices.SortedFunc(maps.Keys(ends), func(a, b string) int { return cmp.Or(ends[a].compare(ends[b]), strings.Compare(a, b)) })
}

// elsewhere reports whether the resumes of run kept an agent run of a call with the label of place at another place, which the walk did not take yet.
func (e endedAgents) elsewhere(run string, place callPlace, taken []string) bool {
	for id, one := range e {
		if one.Run == run && one.Place.Label == place.Label && one.Place != place && !slices.Contains(taken, id) {
			return true
		}
	}

	return false
}

// dropReplaced removes the agent runs of each call that a walk started anew, because it asked for something else: another agent run of the same place in kept ended at the same try.
// The first new run holds their cost, see withLost.
func (e endedAgents) dropReplaced(kept endedAgents) {
	replaced := map[callPlace]bool{}

	for run, one := range kept {
		for id, was := range e {
			if id != run && was.Place == one.Place && sameEnd(was.Step, one.Step) {
				replaced[was.Place] = true
			}
		}
	}

	maps.DeleteFunc(e, func(id string, was endedAgent) bool {
		_, isKept := kept[id]

		return !isKept && replaced[was.Place]
	})
}

// sameEnd reports whether two step names record the same end of a try of a call. The number of the call in the names can differ.
func sameEnd(a, b string) bool {
	first, isEnd := agentRunEndOf(a)
	second, _ := agentRunEndOf(b)
	first.call, second.call = "", ""

	return isEnd && first == second
}

// agentEnd matches the name of a step that records how an agent run ended: the read of its output, the provider limit that stopped it, or its cost when the limit step failed.
// The label of a call is free text, so it can hold a number sign, a slash and a line break.
var agentEnd = regexp.MustCompile(`(?s)^(` + agentStepName + `(?::.*)?#\d+)(/read|/limit|/spent)(\d+)(?:\.(\d+))?$`)

// agentRunEnd is what the name of the step that recorded the end of an agent run says.
type agentRunEnd struct {
	// call is the name of the call in the walk that recorded the step, such as agent:fix#1. The number counts the agent calls before it, so another walk can give the call another one.
	call string
	try  int
	// limit counts the limits before this one in the try. A try ends after all its limits.
	limit int
	// sub is readSub, spentSub or the part of a limit step.
	sub string
}

// compare orders the agent runs of one call as the call ran them.
func (r agentRunEnd) compare(other agentRunEnd) int {
	return cmp.Or(cmp.Compare(r.try, other.try), cmp.Compare(r.limit, other.limit))
}

// agentRunEndOf reads the name of a step. It returns false for a step that records no end of an agent run.
func agentRunEndOf(step string) (agentRunEnd, bool) {
	parts := agentEnd.FindStringSubmatch(step)
	if parts == nil {
		return agentRunEnd{}, false
	}

	return agentRunEnd{call: parts[1], sub: parts[2], try: numberOr(parts[3], 0), limit: numberOr(parts[4], math.MaxInt)}, true
}

// numberOr returns the number that text holds, or other for a text that holds none.
func numberOr(text string, other int) int {
	number, err := strconv.Atoi(text)
	if err != nil {
		return other
	}

	return number
}

// endedAgentsOf reads what the resumes of a run kept of its agent runs.
func endedAgentsOf(row dbos.WorkflowStatus) (endedAgents, error) {
	ended := endedAgents{}

	if _, err := decodeAttribute(row, endedAttribute, &ended); err != nil {
		return nil, fmt.Errorf("read the finished agent runs of run %s: %w", row.ID, err)
	}

	return ended, nil
}

// keptOr returns the record text when a resume kept one, and else what the step makes now.
func keptOr[T any](text string, produce func() (T, error)) (T, error) { //nolint:ireturn // the step returns the caller's own type
	if text == "" {
		return produce()
	}

	var kept T

	err := json.Unmarshal([]byte(text), &kept)

	return kept, err
}

// keepAgents returns the step that a rewind of the run goes back to, from at the latest, and keeps on the row of the run what the rewind drops of its finished agent runs.
// A run that a refused output of an agent ended keeps every record of that call: the rewind drops only the steps after it, and the call gets a new try there.
func (c *Client) keepAgents(id string, steps []dbos.StepInfo, from int) (int, error) {
	at := refusedEnd(steps)
	if at >= 0 {
		from = min(from, steps[at].StepID+1)
	}

	kept := droppedAgents(steps, from)
	if at >= 0 {
		kept.retry(agentRunBefore(steps, at))
	}

	if len(kept) == 0 {
		return from, nil
	}

	if err := c.placeEnded(kept); err != nil {
		return from, err
	}

	return from, c.addEnded(id, kept)
}

// retry marks the agent run whose output was refused, so its call gets a new try.
func (e endedAgents) retry(run string) {
	one := e[run]
	one.Retry = true
	e[run] = one
}

// placeEnded gives each kept agent run the place of its call, from the input that the run started with.
func (c *Client) placeEnded(kept endedAgents) error {
	phases, err := startedPhases(c.store(), dbos.WithFilterWorkflowIDs(slices.Collect(maps.Keys(kept))...))

	for _, phase := range phases {
		one := kept[phase.id]
		one.Place = phase.Place
		kept[phase.id] = one
	}

	return err
}

// add takes in what a resume of the run id keeps. An agent run that an earlier resume kept takes the new records and keeps the rest.
func (e endedAgents) add(id string, kept endedAgents) {
	e.dropReplaced(kept)

	for run, one := range kept {
		one.Run = id
		e[run] = one.or(e[run])
	}
}

// addEnded adds what a resume keeps of the ended agent runs of the run to its row.
func (c *Client) addEnded(id string, kept endedAgents) error {
	row, err := c.row(id)
	if err != nil {
		return err
	}

	all, err := endedAgentsOf(row)
	if err != nil {
		return err
	}

	all.add(id, kept)

	if err := dbos.SetWorkflowAttributes(c.flow, id, map[string]any{endedAttribute: all}, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("keep the finished agent runs of run %s: %w", id, err)
	}

	return nil
}

// droppedAgents returns the records of the finished agent runs that a rewind to the step from drops.
func droppedAgents(steps []dbos.StepInfo, from int) endedAgents {
	kept := endedAgents{}

	for i, step := range steps {
		one, found := endRecord(step)
		if step.StepID < from || !found {
			continue
		}

		run := agentRunBefore(steps, i)
		kept[run] = one.or(kept[run])
	}

	return kept
}

// endRecord returns the record of a step that ends an agent run or that commits what it left, and false for any other step and for a step that failed.
func endRecord(step dbos.StepInfo) (endedAgent, bool) {
	text, isText := step.Output.(string)
	if !isText || step.Error != nil {
		return endedAgent{}, false
	}

	if isCommitOfAgent(step.StepName) {
		return endedAgent{Commit: text}, true
	}

	end, isEnd := agentRunEndOf(step.StepName)
	if end.sub == spentSub {
		text = ""
	}

	return endedAgent{Step: step.StepName, Record: text}, isEnd
}

// refusedEnd returns the place of the read whose refused output ended the run, or -1. No other try of its call follows such a read.
func refusedEnd(steps []dbos.StepInfo) int {
	return slices.IndexFunc(steps, func(step dbos.StepInfo) bool {
		end, _ := agentRunEndOf(step.StepName)

		return end.sub == readSub && step.Error == nil && refusedOutput(step) && !slices.ContainsFunc(steps, func(other dbos.StepInfo) bool {
			return other.StepID > step.StepID && other.StepName == end.call+clearSub+strconv.Itoa(end.try+1)
		})
	})
}

// agentRunBefore returns the id of the last agent run that started before the step at i, or an empty id.
func agentRunBefore(steps []dbos.StepInfo, i int) string {
	for _, step := range slices.Backward(steps[:i]) {
		if step.StepName == phaseName && step.ChildWorkflowID != "" {
			return step.ChildWorkflowID
		}
	}

	return ""
}

// isCommitOfAgent reports whether the name is that of the commit step of an agent call.
func isCommitOfAgent(name string) bool {
	kind, _ := kindOfStep(name)

	return kind == agentStepName && strings.HasSuffix(name, commitSub)
}

// refusedOutput reports whether a read step recorded a refused output.
func refusedOutput(step dbos.StepInfo) bool {
	text, isText := step.Output.(string)

	var done stepResult

	return isText && json.Unmarshal([]byte(text), &done) == nil && done.Note != ""
}

// endsAgent reports whether a step is the last one of a finished agent call so far: the read of an accepted output, or the commit after it.
func endsAgent(step dbos.StepInfo) bool {
	end, _ := agentRunEndOf(step.StepName)

	return step.Error == nil && (end.sub == readSub && !refusedOutput(step) || isCommitOfAgent(step.StepName))
}

// resumePoint returns the step that a rewind goes back to for the step at i, which failed or, when child is true, started a child that a resume reopened.
// The child keeps its id, so its start stays recorded. The rewind goes back to the first step after the last agent call that finished before the run read the end of the child.
// With no such agent call, and for a child that is no item run, it is the point of any failed step.
func resumePoint(steps []dbos.StepInfo, i int, child bool) int {
	at := rewindPoint(steps, steps[i])

	item, isItem := itemOfRun(steps[i].ChildWorkflowID)
	if !child || !isItem {
		return at
	}

	for _, step := range steps[i+1:] {
		if step.Error != nil || readsFailureOf(step, item) {
			break
		}

		if endsAgent(step) {
			at = step.StepID + 1
		}
	}

	return at
}

// readsFailureOf reports whether a step is a wait of gather or of first_of that recorded the item as not successful. A run that was still open counts: the wait gave up on it.
func readsFailureOf(step dbos.StepInfo, item string) bool {
	return slices.ContainsFunc(outcomesOf(step), func(one childOutcome) bool { return one.Item == item && !one.OK })
}

// outcomesOf returns the outcomes that a wait of gather or of first_of recorded, and none for any other step.
func outcomesOf(step dbos.StepInfo) []childOutcome {
	kind, _ := kindOfStep(step.StepName)
	text, isText := step.Output.(string)

	if !isText || (kind != gatherKind && kind != firstOfKind) {
		return nil
	}

	return waitOutcomes(text)
}

// waitOutcomes returns the outcomes that the record of a wait holds. The deadline step of a wait records a number, which holds none.
func waitOutcomes(record string) []childOutcome {
	var seen struct {
		Outcomes []childOutcome `json:"outcomes"`
		Ended    []endedRun     `json:"ended"`
	}

	if json.Unmarshal([]byte(record), &seen) != nil {
		return nil
	}

	for _, one := range seen.Ended {
		seen.Outcomes = append(seen.Outcomes, one.Outcome)
	}

	return seen.Outcomes
}

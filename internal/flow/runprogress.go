package flow

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// GateSeen is the newest gate of a run: its result and the head that it judged, or its state while it has no result.
type GateSeen struct {
	// Passed is the result. It is nil while the gate has none.
	Passed *bool `json:"passed,omitempty"`
	// State is running or queued while the gate has no result. It is empty for a gate with a result.
	State string `json:"state,omitempty"`
	Head  string `json:"head,omitempty"`
	// Steps is the result of each step of a gate with a result.
	Steps []StepSeen `json:"steps,omitempty"`
	// BuildHost and Log are the host of the gate and the path of the log of its job there, or empty for a gate that keeps no log file.
	BuildHost string `json:"build_host,omitempty"`
	Log       string `json:"log,omitempty"`
	// Failure says what failed in a gate that did not pass, as the reason of a rejected member of a batch says it.
	Failure string `json:"failure,omitempty"`
}

// StepSeen is what status shows about one step of a gate: its result and, when its reports give them, its test counts.
type StepSeen struct {
	Name   string             `json:"name"`
	Status string             `json:"status"`
	Tests  *gatepkg.TestCount `json:"tests,omitempty"`
}

// text is the step as the status line shows it: its name and result, and the test counts when it has them.
func (s StepSeen) text() string {
	line := s.Name + " " + s.Status
	if s.Tests == nil {
		return line
	}

	return fmt.Sprintf("%s (%d ran, %d skipped)", line, s.Tests.Ran, s.Tests.Skipped)
}

// stepsSeen is what status shows of the steps of a gate, or nil for a gate with no step.
func stepsSeen(steps []GateStep) []StepSeen {
	var seen []StepSeen

	for _, step := range steps {
		seen = append(seen, StepSeen{Name: step.Name, Status: step.Status, Tests: step.Tests})
	}

	return seen
}

// RunProgress is what the status of a run shows besides its state. Every value comes from what the workflow library records for the run:
// the step records, the events and the options of the client. The store holds no table for it.
type RunProgress struct {
	// Spent is what the agent steps of the run spent, failed runs included: the sum that the run cap checks, without the lost runs of a step that has not ended since.
	// It says when the sum holds an estimate and when some cost is unknown.
	Spent agent.Spend `json:"spent"`
	// Cap is agents.max_run_budget_usd. It is 0 for no cap.
	Cap float64 `json:"cap_usd"`
	// CapStop is the cap that holds an agent step of an open run back. It is nil for a run that no cap holds.
	CapStop *CapStop `json:"cap_stop,omitempty"`
	// LimitWait is the provider limit that an agent step of an open run waits for. It is nil for a run that no limit holds.
	LimitWait *LimitWait `json:"limit_wait,omitempty"`
	// UsageWait is what an open run waits for when no login has room under the usage caps. A run with one names no step in Now.
	UsageWait *model.UsageWait `json:"usage_wait,omitempty"`
	// StartWait is the start limit of the project that an open lane waits for. It is nil for a run that no start limit holds.
	StartWait *StartWait `json:"start_wait,omitempty"`
	// ClaimWait is the item whose claim an open run waits for, before it opens the run of that item again. It is empty for a run that waits for no claim.
	ClaimWait string `json:"claim_wait,omitempty"`
	// HostLosses counts the host losses that the item runs of the tree of the run recorded, from the root: their steps <call>/host-loss.
	// Only the view of one run (status <run id>) walks the tree for it; the list of runs leaves it at 0. It is omitted at 0.
	HostLosses int `json:"host_losses,omitempty"`
	// Now is the step that an open run is in. It is empty for a finished run.
	Now string `json:"now,omitempty"`
	// Try is the try of the step in Now, see StepLine.Try.
	Try int `json:"try,omitempty"`
	// Deadline is the time that the wait of an open run ends. It is the zero time for a run that waits with no timeout, or does not wait.
	Deadline time.Time `json:"deadline,omitzero"`
	// Sleeping is true when the deadline is the wake time of a sleep call and not the end of a wait.
	Sleeping bool `json:"sleeping,omitempty"`
	// Receiving is the topic that an open run waits on in a recv call. The deadline is the end of that wait. It is empty for a run that waits in no recv call.
	Receiving string `json:"receiving,omitempty"`
	// Streaming is the id of the child run that an open run waits on in a stream call. The deadline is the end of that wait. It is empty for a run that waits in no stream call.
	Streaming string `json:"streaming,omitempty"`
	// Gate is the newest gate. It is nil for a run that ran no gate.
	Gate *GateSeen `json:"gate,omitempty"`
	// Label is the label of the latest agent step that has one, as the workflow wrote it. It is empty for a run with no labeled agent step.
	Label string `json:"label,omitempty"`
	// ScopeOff is true when a pr_closing step of the run found that its project has no forge, so the run cannot check for a new closing issue.
	ScopeOff bool `json:"scope_off,omitempty"`
	// LoopSteps are the agent steps in a loop whose result a resume kept, see StepLine.LoopNote.
	LoopSteps []string `json:"loop_steps,omitempty"`
}

// Notes lists the facts of the progress as short texts, one for each fact the run has: the cost, the step that runs now, the deadline of a wait,
// the last gate result and the label. A run with none has no notes.
func (p RunProgress) Notes() []string {
	return p.NotesAt(time.Time{})
}

// NotesAt is Notes with the time left to the deadline of a wait, counted from now. A zero now leaves the time left out.
func (p RunProgress) NotesAt(now time.Time) []string {
	notes := append(p.spentNotes(), p.stopNotes()...)

	if p.Now != "" {
		notes = append(notes, p.nowNote())
	}

	if !p.Deadline.IsZero() {
		notes = append(notes, p.deadlineNote(now))
	}

	notes = append(append(notes, p.gateNotes()...), p.loopNotes()...)

	if p.Label != "" {
		notes = append(notes, p.Label)
	}

	return notes
}

// nowNote names the step that the run is in, with its try when the output file of the step was refused.
func (p RunProgress) nowNote() string {
	if p.Try == 0 {
		return "now " + p.Now
	}

	return fmt.Sprintf("now %s (try %d)", p.Now, p.Try)
}

// loopNotes names the steps in a loop whose result a resume kept. A run with none has no note.
func (p RunProgress) loopNotes() []string {
	if len(p.LoopSteps) == 0 {
		return nil
	}

	return []string{"check " + strings.Join(p.LoopSteps, ", ") + ": a resume kept the result, which can be the one of another round of the loop"}
}

// gateNotes are the notes of the last gate result and of a scope check that is off. A run with neither has none.
func (p RunProgress) gateNotes() []string {
	var notes []string

	if p.Gate != nil {
		notes = append(notes, p.Gate.text())
	}

	if p.ScopeOff {
		notes = append(notes, "scope check off: the project has no forge")
	}

	return notes
}

// stopNotes are the notes of the cap and of the provider limit that hold a step back. A run that nothing holds has none.
func (p RunProgress) stopNotes() []string {
	notes := p.limitNotes()

	if p.StartWait != nil {
		notes = append(notes, p.StartWait.text())
	}

	if p.ClaimWait != "" {
		notes = append(notes, "waits for the claim of item "+p.ClaimWait)
	}

	return notes
}

// limitNotes are the notes of what a limit holds: a cost cap, a limit of the provider and a usage cap.
func (p RunProgress) limitNotes() []string {
	var notes []string

	if p.CapStop != nil {
		notes = append(notes, p.CapStop.text())
	}

	if p.LimitWait != nil {
		notes = append(notes, p.LimitWait.text())
	}

	if p.UsageWait != nil {
		notes = append(notes, "waits for a usage limit: "+p.UsageWait.Text())
	}

	return notes
}

// deadlineNote is the note of the deadline of a wait, with the time left when now is set.
func (p RunProgress) deadlineNote(now time.Time) string {
	note := "answer by " + p.Deadline.Format(time.RFC3339)

	switch {
	case p.Sleeping:
		note = "sleeps until " + p.Deadline.Format(time.RFC3339)
	case p.Receiving != "":
		note = "waits for a message on topic " + p.Receiving + " until " + p.Deadline.Format(time.RFC3339)
	case p.Streaming != "":
		note = "waits for the agent output of run " + p.Streaming + " until " + p.Deadline.Format(time.RFC3339)
	}

	if now.IsZero() {
		return note
	}

	return note + ", " + TimeLeft(p.Deadline.Sub(now))
}

// day is the length of the largest unit that TimeLeft shows.
const day = 24 * time.Hour

// TimeLeft says how long a wait has to its deadline: days and hours, hours and minutes, minutes, or seconds in the last minute.
// A deadline that has passed gives "deadline passed".
func TimeLeft(left time.Duration) string {
	switch {
	case left <= 0:
		return "deadline passed"
	case left < time.Minute:
		return fmt.Sprintf("%ds left", int(left/time.Second))
	case left < time.Hour:
		return fmt.Sprintf("%dm left", int(left/time.Minute))
	case left < day:
		return fmt.Sprintf("%dh%dm left", int(left/time.Hour), int(left%time.Hour/time.Minute))
	}

	return fmt.Sprintf("%dd%dh left", int(left/day), int(left%day/time.Hour))
}

// spentNotes is the cost note: the dollars spent with the marks of the sum, against the cap when one is set. A run that spent nothing has none.
// A run whose only cost is unknown says so, and never shows $0.
func (p RunProgress) spentNotes() []string {
	switch {
	case p.Spent.Cost <= 0 && p.Spent.Unknown:
		return []string{"cost unknown"}
	case p.Spent.Cost <= 0:
		return nil
	}

	note := "spent $" + dollars(p.Spent.Cost) + spendMarks(p.Spent)
	if p.Cap > 0 {
		note += " of $" + dollars(p.Cap)
	}

	return []string{note}
}

// marks is the text after an amount that says what the amount holds: " (estimate)", " (some cost unknown)" or both. It is empty for a cost that is all reported.
func spendMarks(s agent.Spend) string {
	var marks []string

	if s.Estimated {
		marks = append(marks, "estimate")
	}

	if s.Unknown {
		marks = append(marks, "some cost unknown")
	}

	if len(marks) == 0 {
		return ""
	}

	return " (" + strings.Join(marks, ", ") + ")"
}

func (g GateSeen) text() string {
	if g.Passed == nil {
		return "gate " + g.State
	}

	result := "fail"
	if *g.Passed {
		result = "pass"
	}

	line := "gate " + result
	if g.Head != "" {
		line += " at " + g.Head
	}

	if parts := g.record(); len(parts) > 0 {
		line += ": " + strings.Join(parts, ", ")
	}

	return g.withFailure(line)
}

// withFailure adds to the line of a gate what failed, on the same line.
func (g GateSeen) withFailure(line string) string {
	if g.Failure == "" {
		return line
	}

	return line + "; " + model.OneLine(g.Failure)
}

// record is what the gate says about its steps, its host and its log.
func (g GateSeen) record() []string {
	parts := make([]string, 0, len(g.Steps))
	for _, step := range g.Steps {
		parts = append(parts, step.text())
	}

	if g.BuildHost != "" {
		parts = append(parts, "host "+g.BuildHost)
	}

	if g.Log != "" {
		parts = append(parts, "log "+g.Log)
	}

	return parts
}

// progressOf reads the progress of a run from its step lines. open is true for a run that has not ended. The cost, the gate and the rounds come from the
// lines, which the view of the steps decodes from the records; nothing is counted twice or stored.
func progressOf(lines []StepLine, limit float64, open bool) RunProgress {
	progress := RunProgress{Cap: limit}

	for _, line := range lines {
		progress.take(line, open)
	}

	return progress
}

// takeGate takes the gate of the line: its result, or its state while it has none.
func (p *RunProgress) takeGate(line StepLine, inGate bool) {
	switch {
	case line.Passed != nil:
		p.Gate = &GateSeen{Passed: line.Passed, Head: line.Head, Steps: stepsSeen(line.Gate), BuildHost: line.BuildHost, Log: line.Log, Failure: line.Failure}
	case inGate:
		p.Gate = &GateSeen{State: line.State}
	}
}

// take adds one step line to the progress.
func (p *RunProgress) take(line StepLine, open bool) {
	p.Spent = p.Spent.Plus(line.Spend)

	if open {
		p.takeHolds(line)
	}

	inGate := open && line.openGate()
	p.takeGate(line, inGate)

	p.takeMarks(line)

	if inGate || open && line.State == stepRunning && line.UsageWait == nil {
		p.Now, p.Try = line.Name, line.Try
	}
}

// takeMarks takes the label, the scope check that is off and the loop note of a line.
func (p *RunProgress) takeMarks(line StepLine) {
	p.Label = cmp.Or(line.Label, p.Label)
	p.ScopeOff = p.ScopeOff || line.ScopeOff

	if line.LoopNote != "" {
		p.LoopSteps = append(p.LoopSteps, line.Name)
	}
}

// takeHolds keeps the cap and the provider limit that hold a step of an open run back.
func (p *RunProgress) takeHolds(line StepLine) {
	if line.CapStop != nil {
		p.CapStop = line.CapStop
	}

	if line.LimitWait != nil {
		p.LimitWait = line.LimitWait
	}

	if line.UsageWait != nil {
		p.UsageWait = line.UsageWait
	}
}

// sleepStep is the name of the step that records the end of a sleep, as epoch milliseconds, before the call waits. It is the name that dbos.Sleep uses.
const sleepStep = "DBOS.sleep"

// waitDeadline reads the time that the wait of an open run ends from its deadline step. The wait has set a question. Every wait records its notify step first,
// and a wait with a timeout records its deadline step after it, so the later of the two tells whether the open wait has a deadline.
// It is the zero time for a run that does not wait, waits with no timeout, or whose record is not a time.
func waitDeadline(records []dbos.StepInfo, question string) time.Time {
	if question == "" {
		return time.Time{}
	}

	for _, record := range slices.Backward(records) {
		switch {
		case record.StepName == deadlineStep:
			return recordedTime(record.Output)
		case record.StepName == notifyStep || endedWait(record.StepName):
			return time.Time{}
		}
	}

	return time.Time{}
}

// endedWait reports whether a step is the record of a wait call that ended: wait#<n> or wait:<name>#<n>.
func endedWait(name string) bool {
	kind, _ := kindOfStep(name)

	return kind == waitStepKind && strings.Contains(name, "#")
}

// recordedTime reads a time that a step recorded as epoch milliseconds. It is the zero time for an output that is not a number.
func recordedTime(output any) time.Time {
	millis, err := strconv.ParseInt(strings.Trim(fmt.Sprint(output), `"`), 10, 64)
	if err != nil {
		return time.Time{}
	}

	return time.UnixMilli(millis)
}

// deadlineFor returns the deadline of the wait of an open run, given the question that the wait shows (see waitOf). A finished run has none.
func deadlineFor(row dbos.WorkflowStatus, records []dbos.StepInfo, question string) time.Time {
	if (run{Status: row}).terminal() {
		return time.Time{}
	}

	return waitDeadline(records, question)
}

// takeDeadline sets the deadline of an open run: the end of its wait, else the wake time of its sleep. A finished run has none.
// A wait that reads comments shows its end in its ask event, and its sleeps are the pauses between two reads, so the run reads neither as a deadline.
func (p *RunProgress) takeDeadline(row dbos.WorkflowStatus, records []dbos.StepInfo, question string, asked *Asked) {
	if asked != nil && asked.Via != 0 {
		p.Deadline = asked.End

		return
	}

	p.Deadline = deadlineFor(row, records, question)

	if p.Deadline.IsZero() && !(run{Status: row}).terminal() {
		p.takeCallWait(records)
	}
}

// takeCallWait sets the deadline of the sleep call or of the recv call that an open run is in.
func (p *RunProgress) takeCallWait(records []dbos.StepInfo) {
	if p.Deadline = sleepDeadline(records); !p.Deadline.IsZero() {
		p.Sleeping = true

		return
	}

	if window, waiting := receivingOf(records); waiting {
		p.Deadline, p.Receiving = window.Until, window.Topic

		return
	}

	if window, waiting := streamingOf(records); waiting {
		p.Deadline, p.Streaming = window.Until, window.Run
	}
}

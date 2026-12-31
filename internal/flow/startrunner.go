package flow

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
)

// runPast is what the store held of a run when its walk made its first agent call. The walk reads it once, so the cost of an agent start does not grow with the run.
type runPast struct {
	// steps are the records that the walk replays, by step number.
	steps map[int]dbos.StepInfo
	// starts are the agent runs of the run, the oldest first. The walk adds each run that it starts.
	starts []startedPhase
	// takers maps the id of each agent run that the walk started or took again to the name of the call that has it.
	takers map[string]string
}

// pastOf returns the past of the run, and reads it at the first call.
func (s *script) pastOf() (*runPast, error) {
	if s.past != nil {
		return s.past, nil
	}

	past, err := s.e.readPast(workflowID(s.ctx))
	if err == nil {
		s.past = past
	}

	return past, err
}

// readPast reads the records and the agent runs of the run from the store.
func (e *Engine) readPast(run string) (*runPast, error) {
	store := e.store()

	steps, err := dbos.GetWorkflowSteps(store.flow, run, dbos.WithStepsLoadOutput(false))
	if err != nil {
		return nil, fmt.Errorf("read the steps of run %s: %w", run, err)
	}

	starts, err := startedPhases(store, dbos.WithFilterParentWorkflowID(run))
	if err != nil {
		return nil, err
	}

	past := &runPast{steps: make(map[int]dbos.StepInfo, len(steps)), starts: starts, takers: map[string]string{}}
	for _, step := range steps {
		past.steps[step.StepID] = step
	}

	return past, nil
}

// start returns the agent run with the id.
func (p *runPast) start(id string) (startedPhase, bool) {
	at := slices.IndexFunc(p.starts, func(one startedPhase) bool { return one.id == id })
	if at < 0 {
		return startedPhase{}, false
	}

	return p.starts[at], true
}

// take notes that the call of in has the agent run with the id, which the walk started or took again. A run that is held already keeps its place in the order.
func (p *runPast) take(in PhaseInput, id string) {
	if id == "" { // the run failed before it had an id
		return
	}

	if _, held := p.start(id); !held {
		p.starts = append(p.starts, startedPhase{PhaseInput: in, id: id})
	}

	p.takers[id] = in.Call
}

// last returns the newest agent run of the call of in. A run that the walk gave to a call belongs to that call only.
// Any other run belongs to the call at its place in the file. When an edit moved the lines, it belongs to the call with its number, or else to the call with its name.
func (p *runPast) last(in PhaseInput) (startedPhase, bool) {
	for _, same := range []func(was, in PhaseInput) bool{samePlace, sameNumber, p.sameName} {
		for _, one := range slices.Backward(p.starts) {
			taker, taken := p.takers[one.id]
			if taken && taker == in.Call || !taken && same(one.PhaseInput, in) {
				return one, true
			}
		}
	}

	return startedPhase{}, false
}

// samePlace reports whether both inputs are of the call at one place in the file.
func samePlace(was, in PhaseInput) bool { return was.Place == in.Place }

// sameNumber reports whether both inputs are of the call with one number. The number counts all agent calls before the call, so an edit can give a round of a loop the number of another round. The rounds keep their own count.
func sameNumber(was, in PhaseInput) bool {
	return was.Call == in.Call && was.Place.Nth == in.Place.Nth
}

// sameName reports whether both inputs are of the call with one name keyword, in the same round. A name that the run has at two places tells no call apart.
func (p *runPast) sameName(was, in PhaseInput) bool {
	if was.Place.Label == "" || was.Place.Label != in.Place.Label || was.Place.Nth != in.Place.Nth {
		return false
	}

	return !slices.ContainsFunc(p.starts, func(one startedPhase) bool {
		return one.Place.Label == was.Place.Label && one.Place.Nth == was.Place.Nth && one.Place != was.Place
	})
}

// nextRecord returns the record that the next step of the run replays. It returns false at the end of the history, where the run makes a new step.
func (s *script) nextRecord() (dbos.StepInfo, bool, error) {
	past, err := s.pastOf()
	if err != nil {
		return dbos.StepInfo{}, false, err
	}

	reached, err := dbos.GetStepID(s.ctx)
	if err != nil {
		return dbos.StepInfo{}, false, fmt.Errorf("read the step number: %w", err)
	}

	next, recorded := past.steps[reached+1]

	return next, recorded, nil
}

// picksNow reports whether a call that names no runner takes the login of the run before its prompt is rendered. A call with a fallback does not: it chooses at its start.
// A call that has records does what they say, because its file can have gained or lost the fallback since.
func (s *script) picksNow(a agentArgs) (bool, error) {
	if s.login != "" {
		return !a.fallbackActive(), nil
	}

	next, recorded, err := s.nextRecord()
	if recorded {
		return isLoginStep(next), err
	}

	return !a.fallbackActive(), err
}

// isLoginStep reports whether the step is a pick of the login of a run.
func isLoginStep(step dbos.StepInfo) bool {
	kind, _ := kindOfStep(step.StepName)

	return kind == loginStepName
}

// chooseRunner returns the input of the next start of the call with its runner. The input of a started agent run is the only record of the runner of a call.
// A start that has a record, and a run that a resume kept, stay on the runner that they started on, whatever the file says now. A new start chooses from the file that the run has now.
// A call that finds no room on either runner sleeps until the earlier reset and chooses again.
func (s *script) chooseRunner(name string, a agentArgs, in PhaseInput) (PhaseInput, error) {
	for {
		start, chosen, err := s.nextStart(name, a, in)
		if chosen {
			s.noteWait(loginChoice{}) // the call starts, so its wait ended
		}

		if chosen || err != nil {
			return start, err
		}
	}
}

// nextStart returns the input of the next start of the call. It returns false after a step that comes before the start: a sleep, or the pick of the login of the run.
func (s *script) nextStart(name string, a agentArgs, in PhaseInput) (PhaseInput, bool, error) {
	next, recorded, err := s.nextRecord()

	switch {
	case err != nil:
		return in, false, err
	case recorded && next.StepName == phaseName:
		was, held, err := s.startOf(next.ChildWorkflowID)
		if held {
			in = in.startedAs(was)
		}

		return in, true, err
	case recorded && sleepsAgain(next.StepName):
		return in, false, s.waitAsRecorded(next.StepName) // the record says what the run waited for
	case recorded && isLoginStep(next) && s.login == "":
		_, err = s.poolLogin()

		return in, false, err
	}

	return s.newStart(name, a, in)
}

// startOf returns the agent run with the id, and false when the store holds it no more. A fork replays the agent runs of its source, which the past of the fork does not hold, so the store is read for each of those.
func (s *script) startOf(id string) (startedPhase, bool, error) {
	if was, held := s.past.start(id); held {
		return was, true, nil
	}

	phases, err := startedPhases(s.e.store(), dbos.WithFilterWorkflowIDs(id))
	if err != nil || len(phases) == 0 {
		return startedPhase{}, false, err
	}

	return phases[0], true, nil
}

// startedAs is the input of a call for a start that has a record: the runner, the model, the fallback and the prompt are those of the record.
func (in PhaseInput) startedAs(was startedPhase) PhaseInput {
	in = in.turnedTo(was.Login)
	in.Login, in.Model, in.OnFallback, in.FallbackRunner = was.Login, was.Model, was.OnFallback, was.FallbackRunner
	in.Prompt = was.Prompt

	return in
}

// sleepsAgain reports whether a record is of a wait for room: the sleep, or the choice that a call records before its sleep.
func sleepsAgain(name string) bool { return name == sleepStep || strings.HasSuffix(name, usageWaitSub) }

// waitAsRecorded waits again as the record says. The record holds the choice, or the end of the sleep.
func (s *script) waitAsRecorded(name string) error {
	if name == sleepStep {
		return s.waitForReset(time.Time{})
	}

	return s.waitForRoom(name, loginChoice{})
}

// newStart returns the input of a start that has no record. It returns false after a sleep, when no runner of the call had room.
func (s *script) newStart(name string, a agentArgs, in PhaseInput) (PhaseInput, bool, error) {
	kept, found, err := s.keptStart(a, in)
	if found || err != nil {
		return in.startedAs(kept), found, err
	}

	choice, err := s.choiceFor(a, in)
	if err != nil {
		return in, false, err
	}

	if choice.Login == "" {
		return in, false, s.waitForRoom(name+usageWaitSub, choice)
	}

	start, err := s.startOn(a, in, choice)

	return start, true, err
}

// keptStart returns the next agent run that a resume kept of the call, when a kept run answers what the call asks for now. It returns false when the call needs a new run.
func (s *script) keptStart(a agentArgs, in PhaseInput) (startedPhase, bool, error) {
	var first startedPhase

	for i, id := range s.keptAgents.endedRuns(workflowID(s.ctx), in.Place, s.takenAgents) {
		was, answers, err := s.answered(id, a, in)
		if i == 0 {
			first = was
		}

		if answers || err != nil {
			return first, answers, err
		}
	}

	return startedPhase{}, false, nil
}

// answered returns the agent run with the id, and whether it answers what the call asks for now.
// The runner and the fallback of the file say where a new run starts. They are no part of the ask.
func (s *script) answered(id string, a agentArgs, in PhaseInput) (startedPhase, bool, error) {
	was, held, err := s.startOf(id)
	if err != nil || !held {
		return was, false, err
	}

	ask, err := s.withLoadLine(a, in.turnedTo(was.Login), was.Login)
	ask.Model = a.model

	return was, err == nil && !answersOther(was.row, ask), err
}

// startOn gives in the chosen runner, with the line of that runner that loads the skill of the call.
func (s *script) startOn(a agentArgs, in PhaseInput, choice loginChoice) (PhaseInput, error) {
	in = in.turnedTo(choice.Login)
	in.Login, in.Model, in.OnFallback = choice.Login, a.model, a.onFallback

	if choice.Fallback {
		in.Model, in.OnFallback = choice.Model, true
	}

	return s.withLoadLine(a, in, choice.Login)
}

// withLoadLine starts the prompt of in with the line of the runner that loads the skill of the call. The CLI loads only the first skill of the prompt, so the line is the first line.
func (s *script) withLoadLine(a agentArgs, in PhaseInput, runner string) (PhaseInput, error) {
	if a.skill == "" {
		return in, nil
	}

	line, err := s.skillLineOn(runner, a.skill)
	in.Prompt = line + "\n" + in.Prompt

	return in, err
}

// choiceFor chooses the runner of a new start. A call goes on with the runner of its last start while the file still names it, unless a limit of that start moves the call to its fallback.
// Else the usage of the runners decides.
func (s *script) choiceFor(a agentArgs, in PhaseInput) (loginChoice, error) {
	if !a.fallbackActive() {
		return s.onlyChoice(a)
	}

	last, started := s.past.last(in)
	if started && last.id == in.limited {
		return a.fallbackPick(), nil
	}

	if started && a.stillNames(last) {
		return last.choice(), nil
	}

	return s.chooseOrFallback(s.ctx, a)
}

// onlyChoice is the runner of a call with no fallback: the one that it has, or the login of the run.
func (s *script) onlyChoice(a agentArgs) (loginChoice, error) {
	if a.login != "" {
		return loginChoice{Login: a.login}, nil
	}

	login, err := s.poolLogin()

	return loginChoice{Login: login}, err
}

// movesOn reports whether the call goes on after the limit of in with no wait. A record says what the first walk did, and so does a run that a resume kept: it moved to the fallback, or it waited.
func (s *script) movesOn(a agentArgs, in, rerun PhaseInput, limit agent.Limit) (bool, error) {
	next, recorded, err := s.nextRecord()
	if recorded || err != nil {
		return next.StepName == phaseName, err
	}

	kept, found, err := s.keptStart(a, rerun)
	if found || err != nil {
		return kept.OnFallback && !in.OnFallback, err
	}

	in.FallbackRunner = rerun.FallbackRunner // the fallback of the file that the run has now

	return in.movesToFallback(limit), nil
}

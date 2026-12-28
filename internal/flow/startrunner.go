package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// nextRecord returns the record that the next step of the run replays. It returns false at the end of the history, where the run makes a new step.
// A record never changes while its run is open, so a replay reads the same one.
func (s *script) nextRecord() (dbos.StepInfo, bool, error) {
	reached, err := dbos.GetStepID(s.ctx)
	if err != nil {
		return dbos.StepInfo{}, false, fmt.Errorf("read the step number: %w", err)
	}

	steps, err := dbos.GetWorkflowSteps(s.e.store().flow, workflowID(s.ctx))
	if err != nil {
		return dbos.StepInfo{}, false, fmt.Errorf("read the steps of run %s: %w", workflowID(s.ctx), err)
	}

	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepID == reached+1 })
	if at < 0 {
		return dbos.StepInfo{}, false, nil
	}

	return steps[at], true, nil
}

// picksNow reports whether a call that names no runner takes the login of the run before its prompt is rendered. A new call with a fallback does not: it chooses at its start.
// A call that has records does what they say, because its file can have gained or lost the fallback since.
func (s *script) picksNow(a agentArgs) (bool, error) {
	if s.login != "" {
		return !a.fallbackActive(), nil
	}

	next, recorded, err := s.nextRecord()
	if recorded {
		kind, _ := kindOfStep(next.StepName)

		return kind == loginStepName, err
	}

	return !a.fallbackActive(), err
}

// chooseRunner returns the input of the next start of the call with its runner. The input of a started phase is the only record of the runner of a call.
// A start that has a record runs on the runner of that record, whatever the file says now. A new start chooses from the file that the run has now.
// A call that finds no room on either runner sleeps until the earlier reset and chooses again.
func (s *script) chooseRunner(a agentArgs, in PhaseInput) (PhaseInput, error) {
	for {
		next, recorded, err := s.nextRecord()
		if err != nil {
			return in, err
		}

		if recorded && next.StepName == phaseName {
			return s.recordedStart(in, next.ChildWorkflowID)
		}

		var choice loginChoice

		if !recorded || next.StepName != sleepStep {
			choice, err = s.choiceFor(s.ctx, a, in)
		}

		if err != nil {
			return in, err
		}

		if choice.Login != "" {
			return s.startOn(a, in, choice)
		}

		if err = s.waitForReset(choice.Reset); err != nil {
			return in, err
		}
	}
}

// recordedStart gives in the runner that the phase id started on.
func (s *script) recordedStart(in PhaseInput, id string) (PhaseInput, error) {
	phases, err := startedPhases(s.e.store(), dbos.WithFilterWorkflowIDs(id))

	for _, was := range phases {
		in.Login, in.Model, in.OnFallback, in.FallbackRunner = was.Login, was.Model, was.OnFallback, was.FallbackRunner
		in.Prompt = was.Prompt
	}

	return in, err
}

// startOn gives in the chosen runner, with the line of that runner that loads the skill of the call.
func (s *script) startOn(a agentArgs, in PhaseInput, choice loginChoice) (PhaseInput, error) {
	if in.Login != "" && in.Login != choice.Login {
		in = in.onAnotherRunner()
	}

	in.Login, in.Model, in.OnFallback = choice.Login, a.model, a.onFallback
	if choice.Fallback {
		in.Model, in.OnFallback = choice.Model, true
	}

	if a.skill == "" || a.skillLine != "" {
		return in, nil
	}

	line, err := s.skillLineOn(choice.Login, a.skill)
	if err != nil {
		return in, err
	}

	if !strings.HasPrefix(in.Prompt, line+"\n") { // a prompt that was rendered before the file named a fallback holds the line
		in.Prompt = line + "\n" + in.Prompt
	}

	return in, nil
}

// choiceFor chooses the runner of a new start. A call goes on with the runner of its last start while the file still names it, unless a limit of that start moves the call to its fallback.
// Else the usage of the runners decides.
func (s *script) choiceFor(ctx context.Context, a agentArgs, in PhaseInput) (loginChoice, error) {
	if !a.fallbackActive() {
		if a.login != "" {
			return loginChoice{Login: a.login}, nil
		}

		login, err := s.poolLogin()

		return loginChoice{Login: login}, err
	}

	last, err := s.lastStart(in)
	if err != nil {
		return loginChoice{}, err
	}

	if len(last) > 0 && last[0].id == in.limited {
		return loginChoice{Login: a.fallback.Runner, Fallback: true, Model: a.fallback.Model}, nil
	}

	if choice, named := a.pickedBy(last); named {
		return choice, nil
	}

	return s.chooseOrFallback(ctx, a)
}

// lastStart returns the start that the next one follows, or none for the first start of a call: the next run that a resume kept of the call, whose result the call takes again,
// else the newest run that the call started.
func (s *script) lastStart(in PhaseInput) ([]startedPhase, error) {
	run := workflowID(s.ctx)

	if kept := s.keptAgents.endedRuns(run, in.Place, s.takenAgents); len(kept) > 0 {
		return startedPhases(s.e.store(), dbos.WithFilterWorkflowIDs(kept[0]))
	}

	phases, err := startedPhases(s.e.store(), dbos.WithFilterParentWorkflowID(run))

	phases = slices.DeleteFunc(phases, func(was startedPhase) bool { return was.Call != in.Call })

	return phases[max(0, len(phases)-1):], err
}

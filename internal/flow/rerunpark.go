package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// beginSuffix ends the name of the begin step that a step of class PARK records before its effect: <name>/begin.
const beginSuffix = "/begin"

// The answers that the owner gives to the question of a parked step.
const (
	answerRerun = "rerun"
	answerDone  = "done"
	answerStop  = "stop"
)

// errParkStopped is the error of a run that the owner stopped at a step that began before a crash and has no record.
var errParkStopped = errors.New("the owner stopped the run at a step that began before the crash and has no record. Check the outside system")

// errParkAnswer is the error of a run whose owner gave an answer that is not rerun, done or stop. The run runs nothing.
var errParkAnswer = errors.New("the answer to a parked step must be rerun, done or stop. The step ran nothing")

// parkChoices returns the answers that a parked step accepts.
func parkChoices() []string { return []string{answerRerun, answerDone, answerStop} }

// parked is what a step of class PARK tells the owner when the resume finds it begun and not recorded.
type parked[T any] struct {
	// subject names what the step may have changed, as a noun phrase for the question.
	subject string
	// done is the result that the answer done records for the step.
	done T
}

// runParked runs fn as the step name, and records the step name/begin before it. The begin step is the record of an effect that may have started.
// A resume that finds the begin step recorded and no record of the step knows that an earlier execution began the effect and did not end it.
// The run then waits for the owner: rerun runs fn, done records p.done and runs nothing, and stop fails the run. A step that has its record replays as any step does.
func runParked[T any](s *script, name string, p parked[T], fn func(context.Context) (T, error), opts ...dbos.StepOption) (T, error) { //nolint:ireturn // the step returns the caller's own type
	var zero T

	began, ask, err := s.beginParked(name)
	if err != nil {
		return zero, err
	}

	if ask {
		if fn, err = answeredParked(s, name, began, p, fn); err != nil {
			return zero, err
		}
	}

	return runStep(s.e, s.ctx, name, fn, opts...)
}

// answeredParked asks the owner about the parked step name and returns the function that the answer runs as the step: fn for rerun, the result p.done for done.
// The answer stop is an error.
func answeredParked[T any](s *script, name string, began time.Time, p parked[T], fn func(context.Context) (T, error)) (func(context.Context) (T, error), error) {
	answer, err := s.askToRerun(name, began, p.subject)
	if err != nil {
		return nil, err
	}

	switch answer {
	case answerRerun:
		return fn, nil
	case answerDone:
		return func(context.Context) (T, error) { return p.done, nil }, nil
	case answerStop:
		stopped := run{Status: dbos.WorkflowStatus{ID: workflowID(s.ctx)}}

		return nil, fmt.Errorf("%s: %w, then run %s, then beehest run %s", name, errParkStopped, cancelCommand(stopped, s.in.Item), s.in.Item)
	}

	return nil, fmt.Errorf("%s: %w: %q", name, errParkAnswer, answer)
}

// beginParked records the begin step of the step name and returns its time. The bool is true when the begin step replayed and the step has no record: the owner must answer.
func (s *script) beginParked(name string) (time.Time, bool, error) {
	live := false

	began, err := runStep(s.e, s.ctx, name+beginSuffix, func(context.Context) (time.Time, error) {
		live = true

		return s.e.deps.Clock.wall(), nil
	})
	if err != nil || live {
		return began, false, err
	}

	open, err := s.e.hasNoRecord(workflowID(s.ctx), name)

	return began, open, err
}

// askToRerun waits for the owner to answer rerun, done or stop for a step that began at the time began and has no record.
func (s *script) askToRerun(name string, began time.Time, subject string) (string, error) {
	got, err := s.hearAnswer(parkPlan(name, began, subject))
	if err != nil {
		return "", err
	}

	return got.answer, nil
}

// parkPlan is the wait for the answer of the owner: the question, the label of the wait and the three choices.
func parkPlan(name string, began time.Time, subject string) waitPlan {
	return waitPlan{question: parkQuestion(name, began, subject), label: name + "/park", asked: Asked{Choices: parkChoices()}}
}

// runByKind runs fn as the step name of the kind kind. A kind that parks runs as runParked does, so it records its begin step;
// any other kind runs as one step.
func runByKind[T any](s *script, kind, name string, p parked[T], fn func(context.Context) (T, error), opts ...dbos.StepOption) (T, error) { //nolint:ireturn // the step returns the caller's own type
	if !kindParks(kind) {
		return runStep(s.e, s.ctx, name, fn, opts...)
	}

	return runParked(s, name, p, fn, opts...)
}

// hasNoRecord reports whether the store holds no record of the step name in the run id. The read is no step, so a replay counts the same steps.
func (e *Engine) hasNoRecord(id, name string) (bool, error) {
	steps, err := dbos.GetWorkflowSteps(e.ctx, id, dbos.WithStepsLoadOutput(false))
	if err != nil {
		return false, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	return !slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == name }), nil
}

// parkQuestion is the text that the owner reads: the step, the time of its begin record and what it may have changed.
func parkQuestion(name string, began time.Time, subject string) string {
	return fmt.Sprintf("Step %s began at %s and has no record. It may have changed %s. Check the outside system, then answer %s.",
		name, began.UTC().Format(time.RFC3339), subject, strings.Join(parkChoices(), ", "))
}

// beginOf returns the id of the begin step of the step that failed, or the id of the failed step when it has none. A rewind to it cuts the begin step
// and the wait for the owner with the failed step, so the resumed step does not ask again.
func beginOf(steps []dbos.StepInfo, failed dbos.StepInfo) int {
	begin := failed.StepName + beginSuffix
	at := failed.StepID

	for _, step := range steps {
		if step.StepName == begin && step.StepID < failed.StepID {
			at = step.StepID
		}
	}

	return at
}

package flow

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parkAnswers answers every wait with one text and keeps the label of each wait it heard. A wait with err set fails with it.
type parkAnswers struct {
	answer string
	err    error
	heard  []string
}

func (p *parkAnswers) Wait(label string, _ bool) (heard, error) {
	p.heard = append(p.heard, label)

	return heard{answer: p.answer}, p.err
}

// refusedSteps is a store whose list of the steps of a run, with the output not loaded, fails once armed. Each other read goes to the store.
type refusedSteps struct {
	dbos.Context

	armed atomic.Bool
}

func (r *refusedSteps) GetWorkflowSteps(_ dbos.Client, id string, opts ...dbos.GetWorkflowStepsOption) ([]dbos.StepInfo, error) {
	if r.armed.Load() && len(opts) == 1 {
		return nil, errors.New("the store refused the read")
	}

	return dbos.GetWorkflowSteps(r.Context, id, opts...)
}

func (p *parkAnswers) Recv(string) (envelope, bool, error) { return envelope{}, true, nil }

const parkedWrite = "w = write(run = [\"push\"], name = \"w\")\ncommand(run = [\"log\", str(w.skipped), str(w.rc)], name = \"log\")\n"

// crashedWrite runs the write with no read_back, crashes after the program ran and before the step was recorded, and resumes with the answer of the owner.
func crashedWrite(t *testing.T, answer string) (*harness, *parkAnswers, error) {
	t.Helper()

	return crashedWriteWith(t, &parkAnswers{answer: answer}, func(*Engine) {}, func() {})
}

// crashedWriteWith is crashedWrite with the answers of the owner given, a change of the engine before it launches, and a step that runs between the crash and the resume.
func crashedWriteWith(t *testing.T, waits *parkAnswers, change func(*Engine), beforeResume func()) (*harness, *parkAnswers, error) {
	t.Helper()

	h := newHarness(t)
	crash := newCrash(t, h)
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "push" {
			crash.after()
		}

		return CommandOutput{}, nil
	}

	deps := h.deps()
	deps.Waits = waits

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)

	change(engine)

	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown()) })

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(parkedWrite)), modeOff())
	require.Error(t, err, "the crash ends the first run")

	beforeResume()

	_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

	return h, waits, err
}

func TestWritePark_ACrashAfterAWriteWithNoReadBackAsksTheOwnerAndRerunRunsItAgain(t *testing.T) {
	t.Parallel()

	h, waits, err := crashedWrite(t, answerRerun)

	require.NoError(t, err)
	assert.Equal(t, 2, timesRun(h, "push"), "the answer rerun runs the program again")
	require.Len(t, waits.heard, 1, "the resume asked once")
	assert.Contains(t, waits.heard[0], "/park")
	assert.Equal(t, "log False 0", logged(h))
}

func TestWritePark_TheAnswerDoneRunsNothingAndReadsAsSkipped(t *testing.T) {
	t.Parallel()

	h, _, err := crashedWrite(t, answerDone)

	require.NoError(t, err)
	assert.Equal(t, 1, timesRun(h, "push"), "the answer done runs no second program")
	assert.Equal(t, "log True 0", logged(h))
}

func TestWritePark_TheAnswerStopFailsTheRun(t *testing.T) {
	t.Parallel()

	h, _, err := crashedWrite(t, answerStop)

	require.ErrorContains(t, err, "the owner stopped the run")
	assert.Equal(t, 1, timesRun(h, "push"))
}

func TestWritePark_AnAnswerThatCannotBeHeardFailsTheRunAndRunsNothing(t *testing.T) {
	t.Parallel()

	h, waits, err := crashedWriteWith(t, &parkAnswers{err: errors.New("the owner channel closed")}, func(*Engine) {}, func() {})

	require.ErrorContains(t, err, "the owner channel closed")
	assert.Len(t, waits.heard, 1, "the resume asked once")
	assert.Equal(t, 1, timesRun(h, "push"), "a run that cannot hear the owner runs no second program")
}

func TestWritePark_AStoreThatRefusesTheStepListFailsTheRunAndRunsNothing(t *testing.T) {
	t.Parallel()

	store := &refusedSteps{}
	h, waits, err := crashedWriteWith(t, &parkAnswers{answer: answerRerun},
		func(e *Engine) { store.Context, e.ctx = e.ctx, store },
		func() { store.armed.Store(true) })

	require.ErrorContains(t, err, "the store refused the read")
	assert.Empty(t, waits.heard, "a run that cannot tell whether the step has a record asks nothing")
	assert.Equal(t, 1, timesRun(h, "push"), "a run that cannot tell whether the step has a record runs no second program")
}

func TestWritePark_AWriteThatEndedBeforeTheCrashAsksNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	crash := newCrash(t, h)
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "later" {
			crash.after()
		}

		return CommandOutput{}, nil
	}

	waits := &parkAnswers{answer: answerStop}
	deps := h.deps()
	deps.Waits = waits

	crashAndResume(t, h, deps, "write(run = [\"push\"], name = \"w\")\ncommand(run = [\"later\"], name = \"later\")\n")

	assert.Equal(t, 1, timesRun(h, "push"), "the step has its record, so the replay reads it")
	assert.Empty(t, waits.heard)
}

func TestWritePark_AWriteWithAReadBackAsksNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	crash := newCrash(t, h)
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		switch request.Run[0] {
		case "check":
			return CommandOutput{RC: 1}, nil
		case "push":
			crash.after()
		}

		return CommandOutput{}, nil
	}

	waits := &parkAnswers{answer: answerStop}
	deps := h.deps()
	deps.Waits = waits

	crashAndResume(t, h, deps, "write(run = [\"push\"], read_back = [\"check\"], name = \"w\")\n")

	assert.Equal(t, 2, timesRun(h, "push"), "the read-back is the check, so the resume runs it and then the program")
	assert.Empty(t, waits.heard)
}

func TestRewindPoint_AFailedStepGoesBackToItsBeginStep(t *testing.T) {
	t.Parallel()

	steps := []dbos.StepInfo{{StepID: 3, StepName: "write#1/begin"}, {StepID: 4, StepName: "write#1"}}

	assert.Equal(t, 3, rewindPoint(steps, steps[1]), "a failed write that resumes records its begin step again, so it does not park")
	assert.Equal(t, 7, rewindPoint(steps, dbos.StepInfo{StepID: 7, StepName: "command#1"}), "a step with no begin step keeps its own")
}

func TestRerunClass_EveryKindHasAClassAndOnlyWriteParks(t *testing.T) {
	t.Parallel()

	var parks []string

	for _, module := range moduleTable() {
		for _, kind := range slices.Concat(module.kinds, module.engine) {
			class, found := module.classes[kind]
			assert.True(t, found, "kind %s of module %s has no class in moduleTable", kind, module.name)

			if class == classPark {
				parks = append(parks, kind)
			}
		}
	}

	assert.Equal(t, []string{"write"}, parks, "a new kind with no class parks, so a kind added with no class fails here")
	assert.Equal(t, classPark, rerunClassOf("unknown_kind"), "a kind that no module names parks")
	assert.Equal(t, classContract, rerunClassOf("command"))
}

func TestWritePark_AnAnswerThatIsNotAChoiceFailsTheRunAndRunsNothing(t *testing.T) {
	t.Parallel()

	h, _, err := crashedWrite(t, "maybe")

	require.ErrorContains(t, err, errParkAnswer.Error(), "the store keeps the message of the error, not its type")
	require.ErrorContains(t, err, `"maybe"`)
	assert.Equal(t, 1, timesRun(h, "push"), "an answer that is no choice runs no second program")
}

func TestParkQuestion_NamesTheStepTheTimeTheSubjectAndTheThreeChoices(t *testing.T) {
	t.Parallel()

	began := time.Date(2026, 11, 29, 10, 30, 0, 0, time.UTC)

	assert.Equal(t, "Step w#1 began at 2026-11-29T10:30:00Z and has no record. It may have changed the forge. Check the outside system, then answer rerun, done, stop.",
		parkQuestion("w#1", began, "the forge"))

	plan := parkPlan("w#1", began, "the forge")
	assert.Equal(t, "w#1/park", plan.label)
	assert.Equal(t, []string{answerRerun, answerDone, answerStop}, plan.asked.Choices)
}

func TestRunByClass_EveryKindOfClassParkGetsABeginStepAndOtherKindsDoNot(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.opened(t)

	body := func(ctx dbos.Context, in ItemInput) (string, error) {
		s := &script{e: engine, ctx: ctx, in: in}
		p := parked[string]{subject: "x", done: "done"}
		fn := func(context.Context) (string, error) { return "ran", nil }

		// "unlisted" has no class in the table, so it parks as any new kind does; "command" is of class contract and runs as one step.
		if _, err := runByClass(s, "unlisted", "unlisted#1", p, fn); err != nil {
			return "", err
		}

		return runByClass(s, "command", "command#1", p, fn)
	}

	dbos.RegisterWorkflow(engine.ctx, body, dbos.WithWorkflowName(itemName))
	require.NoError(t, dbos.Launch(engine.ctx))

	handle, err := dbos.RunWorkflow(engine.ctx, body, ItemInput{Item: "1", Project: testProject}, dbos.WithWorkflowID(testRun))
	require.NoError(t, err)

	_, err = handle.GetResult()
	require.NoError(t, err)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var names []string
	for _, step := range steps {
		names = append(names, step.StepName)
	}

	assert.Equal(t, []string{"unlisted#1/begin", "unlisted#1", "command#1"}, names)
}

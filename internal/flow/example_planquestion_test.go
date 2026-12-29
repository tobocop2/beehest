package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// planAnswerCall is a part of the record name of the call that resumes the plan with an answer.
const planAnswerCall = "plan-answer"

// planScript is an acceptance script with the characters that a template or a shell could change.
const planScript = "#!/bin/sh\n# Prints {{ .item.title }} and `two` lines.\nset -eu\ntest \"$(printf '%s' \"a\")\" = 'a'\n"

// planWritesScript makes each plan call of the rig write the script, also the call that an answer resumes, and end its turn with the text of the call.
func planWritesScript(rig *agentRig, script, resumedScript string) {
	inner := rig.h.agents.result

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)

		text := ""
		value := ""

		switch {
		case strings.Contains(request.Call, planAnswerCall):
			text, value = "PLAN-AFTER-THE-ANSWER", resumedScript
		case strings.Contains(request.Prompt, planMarker):
			text, value = "PLAN-BEFORE-THE-ANSWER", script
		default:
			return result
		}

		rig.putOutputs(request.OutputFile, map[string]string{"regressions": "0", "hold": "", "acceptance_script": value})
		result.Text = text

		return result
	}
}

// implementRequest returns the one request of the implement step.
func implementRequest(t *testing.T, rig *agentRig) AgentRequest {
	t.Helper()

	var found []AgentRequest

	for _, request := range requestsWith(rig, implementMarker) {
		if !strings.Contains(request.Prompt, fixMarker) {
			found = append(found, request)
		}
	}

	require.Len(t, found, 1, "one implement step ran")

	return found[0]
}

func TestExamplePlanQuestion_APlanWithAnOpenQuestionStopsTheRunBeforeTheImplementStepAndTheAnswerReachesIt(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRig(t, "plan", holdNote, "approve", designReviewLimit)
	engine := rig.h.engine(t)
	done := pipelineInBackground(engine, file)

	waitOn(t, ownerAsks(t, rig.h))

	assert.Len(t, requestsWith(rig.agentRig, planMarker), 1, "the plan ran")
	assert.Equal(t, -1, agentIndex(rig.agentRig, implementMarker), "no code is written before the answer")
	assert.Equal(t, []string{testProject + "|" + testItem + "|" + testRun + ":plan-hold-note-1|" + holdText + answerCommand(testItem)}, writer.notes, "the comment holds the question, each choice and the recommendation")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold"}, writer.statuses)

	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: holdAnswer}))

	outcome := receive(t, done)
	require.NoError(t, outcome.err)

	resumed := requestsWith(rig.agentRig, answerMarker)
	require.Len(t, resumed, 1, "one call carries the answer")
	assert.Contains(t, resumed[0].Call, planAnswerCall)
	assert.Equal(t, "sess-1", resumed[0].Resume, "the call resumes the session of the plan")
	assert.True(t, resumed[0].NoEdits, "the resumed plan cannot edit")
	assert.Contains(t, resumed[0].Prompt, "## The answer\n\n"+holdAnswer)

	data, err := os.ReadFile(filepath.Clean(implementRequest(t, rig.agentRig).DataFile))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"answer":"`+holdAnswer+`"`, "the implement step gets the answer in its data file")
	assert.Contains(t, string(data), "Should the cache drop old entries?", "with its question")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses)
}

func TestExamplePlanQuestion_APlanWithNoQuestionGoesOnToTheImplementStep(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRig(t, "none", "", "approve", designReviewLimit)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Empty(t, writer.notes)
	assert.Empty(t, requestsWith(rig.agentRig, answerMarker))
	assert.NotContains(t, implementRequest(t, rig.agentRig).Prompt, "## The acceptance script of the plan", "a plan with no script gives the implement step no such section")
}

func TestExamplePlanQuestion_TheImplementStepGetsTheScriptOfTheAnsweredPlanAndItsText(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRig(t, "plan", holdNote, "approve", designReviewLimit)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if strings.Contains(request.Call, planAnswerCall) {
			rig.putOutputs(request.OutputFile, map[string]string{"regressions": "0", "hold": "", "acceptance_script": planScript})
			result.Text = "PLAN-AFTER-THE-ANSWER"
		}

		return result
	}

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(rig.h.engine(t), file) })

	require.NoError(t, err)

	prompt := implementRequest(t, rig.agentRig).Prompt
	assert.Contains(t, prompt, "The plan:\n\nPLAN-AFTER-THE-ANSWER")
	assert.Contains(t, prompt, planScript)
}

// The fake implement agent follows the order of its prompt: it saves the script between the fences and commits it. So the commits of the change hold the script of the plan.
// The engine trims the blanks at the end of an output, so the script has no newline at its end.
func TestExamplePlanQuestion_TheScriptOfAPlanIsInTheCommitsOfTheChange(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRig(t, "none", "", "approve", designReviewLimit)
	planWritesScript(rig.agentRig, planScript, "")

	const saved = "acceptance.sh"

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, "commit it with your change") && !strings.Contains(request.Prompt, fixMarker) {
			_, rest, _ := strings.Cut(request.Prompt, "~~~~\n")
			script, _, _ := strings.Cut(rest, "\n~~~~")
			if err := os.WriteFile(filepath.Join(rig.dir, saved), []byte(script), 0o600); !assert.NoError(t, err) {
				return inner(request)
			}

			gitIn(t, rig.dir, "add", saved)
			gitIn(t, rig.dir, "commit", "-q", "-m", "the acceptance script of the plan")
		}

		return inner(request)
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, strings.TrimRight(planScript, "\n"), gitIn(t, rig.dir, "show", "HEAD:"+saved), "the head of the change holds the script")
}

func TestExamplePlanQuestion_ThePlanPromptOrdersNoCommitAndAsksForTheScriptAndTheQuestion(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRig(t, "none", "", "approve", designReviewLimit)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	plans := requestsWith(rig.agentRig, planMarker)
	require.Len(t, plans, 1)

	prompt := plans[0].Prompt
	assert.NotContains(t, prompt, "commit the script")
	assert.Contains(t, prompt, "Make no commit and change no file of the")
	assert.Contains(t, prompt, "as the output `acceptance_script`")
	assert.Contains(t, prompt, "Write the output `hold` when the item leaves an answer open")
	assert.Subset(t, plans[0].Outputs, []string{"hold", "acceptance_script"})
}

func TestExamplePlanQuestion_AQuestionOfTheImplementStepAfterAQuestionOfThePlanGetsItsOwnComment(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRig(t, "plan", holdNote, "approve", designReviewLimit)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if holdsInRequest("implement", request, false) {
			rig.putOutputs(request.OutputFile, holdOutputs("implement", holdNote, "[]", request.Outputs))
		}

		return result
	}

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(rig.h.engine(t), file) })

	require.NoError(t, err)
	require.Len(t, writer.notes, 2)
	assert.Contains(t, writer.notes[0], "|"+testRun+":plan-hold-note-1|")
	assert.Contains(t, writer.notes[1], "|"+testRun+":hold-note|", "a comment is written once for each key, so the second question needs another key")
}

func TestExamplePlanQuestion_APlanThatHoldsAgainAndAgainIsRefusedAtTheBound(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRigAnswered(t, "plan", holdNote, func(int) string { return "approve" }, designReviewLimit, "[]", true)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(rig.h.engine(t), file) })

	require.ErrorContains(t, err, "REFUSE: the plan held the item 3 times")
	assert.Len(t, requestsWith(rig.agentRig, answerMarker), 3)
	require.Len(t, writer.notes, 3)
	assert.Contains(t, writer.notes[2], ":plan-hold-note-3|")
	assert.Equal(t, -1, agentIndex(rig.agentRig, implementMarker), "no code is written")
}

func TestExamplePlanQuestion_ARunThatPlannedOnTheOldFileGoesOnWithNoQuestionAndNoScript(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingRig(t, "none", "", "approve", designReviewLimit)
	now, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)

	// The file before the change: it records no marker, and its plan declares and reads neither output.
	old := strings.NewReplacer(
		`asking = patched("plan-question")`, "asking = False",
		`PLAN_OUTPUTS = [HOLD_OUTPUT, "acceptance_script"]`, "PLAN_OUTPUTS = []",
		"        sole_output = HOLD_OUTPUT,\n        # The plan reads", "        # The plan reads",
	).Replace(string(now))
	require.NotContains(t, old, `patched("plan-question")`)
	require.Contains(t, old, "PLAN_OUTPUTS = []")
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	h := rig.h
	// The plan is the first start of an agent, so the second start is the implement step.
	h.agents.hangAt = 2

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	done := pipelineInBackground(first, file)

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= h.agents.hangAt }))
	require.Contains(t, h.agents.seen()[1].Prompt, implementMarker, "the run stops in the implement step, after the plan")

	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	receive(t, done)
	expireLease(h)

	require.NoError(t, os.WriteFile(file, now, 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	h.agents.hangAt = 0
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := h.engine(t)
	last := acc933Last(t, engine, run.terminal)

	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)
	assert.Empty(t, writer.notes)
	assert.NotContains(t, h.agents.seen()[2].Prompt, "## The acceptance script of the plan", "the implement step that the resumed run starts again")
	assert.Contains(t, h.agents.seen()[2].Prompt, implementMarker)
}

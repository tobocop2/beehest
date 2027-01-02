package flow

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// handoffWork is the prompt of the work step. It shows the note only when the call gave one.
const handoffWork = "Write to {{ .output_file }}\nFix {{ .what }}.\n{{ if .handoff }}{{ .handoff }}\n{{ end }}"

// handoffNotePrompt is the prompt of the note step.
const handoffNotePrompt = "Write to {{ .output_file }}\nWrite hand-off {{ .count }} of {{ .limit }}.\n"

// handoffHeader loads the library function and the two limits of the library.
const handoffHeader = `load("@beehest//handoff.star", "HANDOFF_ITEM_LIMIT", "HANDOFF_STEP_LIMIT", "handoff_agent")

`

// handoffCall is a call of handoff_agent on the step name with the step limit of the library. extra holds more keywords, each after a comma.
func handoffCall(name, extra string) string {
	return name + ` = handoff_agent(item = item, left = left, limit = HANDOFF_STEP_LIMIT, name = "` + name + `", model = "m", prompt = "prompts/a.md", inputs = {"what": "the lint"}` + extra + ")\n"
}

// handoffFlow is a workflow file whose main makes the dict of the item and runs the statements.
func handoffFlow(body string) string {
	return handoffHeader + bodyFlow("left = {\"left\": HANDOFF_ITEM_LIMIT}\n"+body)
}

// finishFlow runs one call of the step a and ends the item with a command that shows the stop of the step.
func finishFlow(extra string) string {
	return handoffFlow(handoffCall("a", extra) + "command(run = [\"show\", \"stop=\" + a.stop])\n")
}

// holdFlow runs the steps and returns at once when the item is held, so that the command after them runs only for an item that is not held.
func holdFlow(steps ...string) string {
	var body strings.Builder

	for _, step := range steps {
		body.WriteString(handoffCall(step, ""))
	}

	return handoffFlow(body.String() + "if \"held\" in left:\n    return\ncommand(run = [\"show\", \"done\"])\n")
}

// handoffScript scripts the fake agent of handoff_agent. ends gives the outcome of the runs by call name, and a run that is not in it exits.
// note is what the note step writes, and text is what each run says last.
type handoffScript struct {
	ends map[string]agent.Outcome
	note string
	text string
}

// script makes the fake agent follow the script. No run writes an output file: the note step says its note as its last message.
func (r *agentRig) script(s handoffScript) {
	r.h.agents.result = func(request AgentRequest) agent.Result {
		done := exited
		call := withoutStepNumber(request.Call)
		done.Session, done.Text = "sess-"+call, s.text

		if outcome, capped := s.ends[call]; capped {
			done.Outcome = outcome

			return done
		}

		if strings.Contains(call, "-note-") {
			done.Text = s.note
		}

		return done
	}
}

// handoffFile writes the workflow file with the prompt of the work step and the prompt of the note step beside it.
func handoffFile(t *testing.T, flow string) string {
	t.Helper()

	file := flowFile(t, flow, handoffWork)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "handoff.md"), []byte(handoffNotePrompt), 0o600))

	return file
}

// runHandoff walks the workflow file for the test item and reports the failures of the fake agent.
func (r *agentRig) runHandoff(t *testing.T, flow string) (ItemResult, error) {
	t.Helper()

	result, err := r.h.engine(t).RunFile(testItem, testProject, handoffFile(t, flow), RunSandbox(r.sandbox))

	r.mu.Lock()
	defer r.mu.Unlock()

	require.NoError(t, errors.Join(r.failed...), "the fake agent writes its output file")

	return result, err
}

// runHandoffAnswered is runHandoff for a flow that holds the item: the held run waits, and the owner answers with the third option of the note.
func (r *agentRig) runHandoffAnswered(t *testing.T, flow string) (ItemResult, error) {
	t.Helper()

	engine := r.h.engine(t)
	file := handoffFile(t, flow)

	result, err := answerHoldsWhileRunning(t, r.h, "Finish the item by hand in its folder.", func() (ItemResult, error) {
		return engine.RunFile(testItem, testProject, file, RunSandbox(r.sandbox))
	})

	r.mu.Lock()
	defer r.mu.Unlock()

	require.NoError(t, errors.Join(r.failed...), "the fake agent writes its output file")

	return result, err
}

// calls are the names of the agent calls that the run started, in order.
func (r *agentRig) calls() []string {
	names := []string{}
	for _, request := range r.h.agents.seen() {
		names = append(names, withoutStepNumber(request.Call))
	}

	return names
}

// withoutStepNumber is the name of an agent call without the number of the step in the run: agent:a-1#3 is agent:a-1.
func withoutStepNumber(call string) string {
	name, _, _ := strings.Cut(call, "#")

	return name
}

// holdingHandoffRig is a rig whose forge writer records the comment and the status of a hold.
func holdingHandoffRig(t *testing.T) (*agentRig, *fakeWriter) {
	t.Helper()

	rig := newAgentRig(t)
	writer := newFakeWriter()
	rig.h.writer = writer

	return rig, writer
}

func TestHandoff_AContextStopStartsAReplacementStepWithTheNoteAndTheItemFinishes(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: "PLAN-FILE, the commit and what is owed"})

	_, err := rig.runHandoff(t, finishFlow(""))

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1"}, rig.calls(), "the capped run, the note step, then the replacement")

	seen := rig.h.agents.seen()
	require.Len(t, seen, 3)
	assert.Equal(t, 85, seen[0].MaxContextPercent, "a call with no cap gets the cap of the library")
	assert.Equal(t, 85, seen[2].MaxContextPercent, "the replacement runs under the same cap")
	assert.NotContains(t, seen[0].Prompt, "Hand-off", "the first run renders the input handoff empty")
	assert.Contains(t, seen[2].Prompt, "Fix the lint.", "the replacement is the same call")
	assert.Contains(t, seen[2].Prompt, "Hand-off 1 of 2: the capped step stopped at 85 percent of the window.\n\nPLAN-FILE, the commit and what is owed")
	assert.Equal(t, []string{"show stop="}, rig.h.commands.ran(), "the replacement ended on its own and the item went on")
}

func TestHandoff_TheNoteStepResumesTheCappedSessionAndTheReplacementStartsFresh(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: "the note"})

	_, err := rig.runHandoff(t, finishFlow(`, resume = "caller-session", max_context_percent = 70`))

	require.NoError(t, err)

	seen := rig.h.agents.seen()
	require.Len(t, seen, 3)
	assert.Equal(t, "caller-session", seen[0].Resume, "the first run keeps the resume of the caller")
	assert.Equal(t, "sess-agent:a", seen[1].Resume, "the note step resumes the session of the capped step")
	assert.True(t, seen[1].NoEdits, "the note step edits no file")
	assert.Zero(t, seen[1].MaxContextPercent, "the note step has no cap")
	assert.Empty(t, seen[2].Resume, "the replacement starts a fresh session")
	assert.Equal(t, []int{70, 0, 70}, []int{seen[0].MaxContextPercent, seen[1].MaxContextPercent, seen[2].MaxContextPercent}, "the cap of the call stands for the work steps")
	assert.Contains(t, seen[2].Prompt, "stopped at 70 percent of the window")
}

func TestHandoff_ANoteStepThatSaysNothingGetsTheFallbackNoteAndDeclaresNoOutput(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, text: "the last words"})

	_, err := rig.runHandoff(t, finishFlow(""))

	require.NoError(t, err, "a note step that writes no file is a fallback and not a failure")
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1"}, rig.calls())
	assert.Empty(t, rig.h.agents.seen()[1].Outputs, "the note step declares no output, so a missing output file cannot fail it")
	assert.Contains(t, rig.h.agents.seen()[2].Prompt, "The note step wrote no hand-off")
}

func TestHandoff_TheNoteIsCutAtTheSizeBound(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		size  int
		marks int
		cut   bool
	}{
		{"a note over the bound", 5000, 2397, true},
		{"a note at the bound", 2400, 2400, false},
	} {
		rig := newAgentRig(t)
		rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: strings.Repeat("Z", tc.size)})

		_, err := rig.runHandoff(t, finishFlow(""))

		require.NoError(t, err, tc.name)

		prompt := rig.h.agents.seen()[2].Prompt
		// The prompt holds temporary paths, which can hold the letter, so only the run of letters of the note counts.
		assert.Equal(t, []string{strings.Repeat("Z", tc.marks)}, regexp.MustCompile("Z{10,}").FindAllString(prompt, -1), "%s: the prompt holds the note once", tc.name)
		assert.Equal(t, tc.cut, strings.Contains(prompt, strings.Repeat("Z", tc.marks)+"..."), tc.name)
	}
}

func TestHandoff_AStopThatIsNotContextIsNotReplaced(t *testing.T) {
	t.Parallel()

	for outcome, stop := range map[agent.Outcome]string{agent.OutcomeTurnCap: "turns", agent.OutcomeBudgetCap: "budget"} {
		rig, writer := holdingHandoffRig(t)
		rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": outcome}})

		_, err := rig.runHandoff(t, finishFlow(""))

		require.NoError(t, err, stop)
		assert.Equal(t, []string{"agent:a"}, rig.calls(), "a %s stop starts no note step and no replacement", stop)
		assert.Equal(t, []string{"show stop=" + stop}, rig.h.commands.ran(), "the step is returned as it is, so the caller handles the stop")
		assert.Empty(t, writer.statuses, "a %s stop holds nothing", stop)
	}
}

func TestHandoff_ANoteStepThatStopsAtACapGetsTheFallbackNote(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{
		ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap, "agent:a-note-1": agent.OutcomeTurnCap},
		text: strings.Repeat("§", 2000) + strings.Repeat("¶", 1500),
	})

	_, err := rig.runHandoff(t, finishFlow(""))

	require.NoError(t, err, "a note step that a cap stopped is a fallback and not a failure")
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1"}, rig.calls())

	prompt := rig.h.agents.seen()[2].Prompt
	assert.Contains(t, prompt, "The note step wrote no hand-off")
	assert.Contains(t, prompt, "The step stopped at the context cap.")
	assert.Contains(t, prompt, "The commit of the item folder is "+rig.head+".", "the fallback names the commit of the capped step")
	assert.Equal(t, 1500, strings.Count(prompt, "¶"), "the fallback holds the last 1500 characters of the capped step")
	assert.Zero(t, strings.Count(prompt, "§"), "the fallback holds nothing before them")
}

func TestHandoff_ANoteStepThatTimesOutGetsTheFallbackNoteAndTheItemDoesNotFail(t *testing.T) {
	t.Parallel()

	for _, outcome := range []agent.Outcome{agent.OutcomeTimedOut, agent.OutcomeIdle} {
		rig := newAgentRig(t)
		rig.script(handoffScript{
			ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap, "agent:a-note-1": outcome},
			text: "the last words",
		})

		_, err := rig.runHandoff(t, finishFlow(""))

		require.NoError(t, err, "a note step that ended as %s is a fallback and not a failure", outcome)
		assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1"}, rig.calls(), outcome)
		assert.Contains(t, rig.h.agents.seen()[2].Prompt, "The note step timed out before it wrote a hand-off", outcome)
		assert.NotContains(t, rig.h.agents.seen()[2].Prompt, "wrote no hand-off", "the note says the timeout, not a blank note")
		assert.Contains(t, rig.h.agents.seen()[2].Prompt, "the last words", outcome)
	}
}

func TestHandoff_AWorkStepThatTimesOutStillFailsTheItem(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeTimedOut}})

	_, err := rig.runHandoff(t, finishFlow(""))

	require.ErrorContains(t, err, "ended as timed-out", "only the note step asks for a timeout as a result")
	assert.Equal(t, []string{"agent:a"}, rig.calls())
}

func TestHandoff_ABlankNoteGetsTheFallbackNote(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: "  \n ", text: "the last words"})

	_, err := rig.runHandoff(t, finishFlow(""))

	require.NoError(t, err)
	assert.Contains(t, rig.h.agents.seen()[2].Prompt, "The note step wrote no hand-off")
	assert.Contains(t, rig.h.agents.seen()[2].Prompt, "the last words")
}

func TestHandoff_TheStepHoldsTheItemAfterTheStepLimitOfReplacements(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap, "agent:a-1": agent.OutcomeContextCap, "agent:a-2": agent.OutcomeContextCap}})

	_, err := rig.runHandoffAnswered(t, holdFlow("a"))

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1", "agent:a-note-2", "agent:a-2"}, rig.calls(), "a step runs three times and no more")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses, "the item goes on hold, the run waits for the owner, and the answer opens it")
	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], "The a step stopped at the context cap and each of its 2 hand-offs did the same.")
	assert.Contains(t, writer.notes[0], "Recommendation: Split the item")
	assert.Empty(t, rig.h.commands.ran(), "the flow sees the hold on left and ends the item")
}

func TestHandoff_TheItemHoldsAfterTheItemLimitAcrossSteps(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{
		"agent:a": agent.OutcomeContextCap, "agent:a-1": agent.OutcomeContextCap,
		"agent:b": agent.OutcomeContextCap, "agent:b-1": agent.OutcomeContextCap, "agent:b-2": agent.OutcomeContextCap,
	}})

	_, err := rig.runHandoffAnswered(t, holdFlow("a", "b"))

	require.NoError(t, err)
	assert.Equal(t, []string{
		"agent:a", "agent:a-note-1", "agent:a-1", "agent:a-note-2", "agent:a-2",
		"agent:b", "agent:b-note-1", "agent:b-1",
	}, rig.calls(), "step a used two of the three replacements of the item, so step b gets one and not two")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses)
	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], "The b step stopped at the context cap and the item has no hand-off left.")
	assert.Empty(t, rig.h.commands.ran())
}

func TestHandoff_ALimitOfZeroRunsTheStepOnceAndHoldsNothing(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}})

	call := strings.Replace(handoffCall("a", ""), "limit = HANDOFF_STEP_LIMIT", "limit = 0", 1)
	_, err := rig.runHandoff(t, handoffFlow(call+"command(run = [\"show\", \"stop=\" + a.stop])\n"))

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a"}, rig.calls(), "a step with no replacement starts no note step")
	assert.Equal(t, []string{"show stop=context"}, rig.h.commands.ran(), "the caller gets the stop and ends the item with its own refusal")
	assert.Empty(t, writer.statuses)
}

func TestHandoff_ACapAboveTheHeadroomIsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	for _, percent := range []string{"90", "86", "0", "-1", `"high"`} {
		rig, writer := holdingHandoffRig(t)
		rig.script(handoffScript{})

		_, err := rig.runHandoff(t, finishFlow(", max_context_percent = "+percent))

		require.ErrorContains(t, err, "REFUSE: the cap of the a step is "+percent, percent)
		require.ErrorContains(t, err, "from 1 to 85 percent", percent)
		assert.Empty(t, rig.h.agents.seen(), "a cap of %s starts no agent", percent)
		assert.Empty(t, writer.statuses, percent)
	}

	rig := newAgentRig(t)
	rig.script(handoffScript{})

	_, err := rig.runHandoff(t, finishFlow(", max_context_percent = 85"))

	require.NoError(t, err, "a cap of 85 is the most that the library takes")
	assert.Equal(t, 85, rig.h.agents.seen()[0].MaxContextPercent)
}

func TestHandoff_AReplayStartsNoSecondReplacement(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: "the note"})

	file := handoffFile(t, finishFlow(""))

	var arm func()

	scripted := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := scripted(request)
		if withoutStepNumber(request.Call) == "agent:a-1" {
			arm()
		}

		return done
	}

	// The engine stops when the replacement has ended and before the item ends. Its phases are the capped run, the note step and the replacement.
	rig.crashAfterPhasesArmedBy(t, testItem, file, 3, func(a func()) { arm = a })

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1"}, rig.calls(), "the run that starts again reads the recorded steps and starts no agent")
	assert.Equal(t, []string{"show stop="}, rig.h.commands.ran(), "the item ends once")
}

// resumingCall is a call of handoff_agent that resumes the session "full".
func resumingCall(name string) string {
	return handoffCall(name, `, resume = "full"`)
}

func TestHandoff_AStopOfAResumedSessionUsesNoReplacementOfTheItem(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)

	var steps strings.Builder

	ends, want := map[string]agent.Outcome{}, []string{}

	for _, step := range []string{"a", "b", "c", "d"} {
		ends["agent:"+step] = agent.OutcomeContextCap

		steps.WriteString(resumingCall(step))

		want = append(want, "agent:"+step, "agent:"+step+"-note-1", "agent:"+step+"-1")
	}

	rig.script(handoffScript{ends: ends, note: "the note"})

	_, err := rig.runHandoffAnswered(t, handoffFlow(steps.String()+"command(run = [\"show\", \"left=%d\" % left[\"left\"]])\n"))

	require.NoError(t, err)
	assert.Equal(t, want, rig.calls(), "each step gets its note and one fresh session")
	assert.Equal(t, []string{"show left=3"}, rig.h.commands.ran(), "four stops of resumed sessions leave the count of the item as it was")
	assert.Empty(t, writer.notes, "no hold")
}

func TestHandoff_AStopOfAResumedSessionWithNoReplacementLeftGetsAFreshSession(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: "the note"})

	_, err := rig.runHandoffAnswered(t, handoffFlow("left[\"left\"] = 0\n"+resumingCall("a")))

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1"}, rig.calls())
	assert.Empty(t, writer.notes, "no hold")
}

func TestHandoff_AStepThatResumesAFullSessionHoldsTheItemOnlyAfterItsFreshSessionsStop(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{
		"agent:a": agent.OutcomeContextCap, "agent:a-1": agent.OutcomeContextCap, "agent:a-2": agent.OutcomeContextCap, "agent:a-3": agent.OutcomeContextCap,
	}})

	_, err := rig.runHandoffAnswered(t, handoffFlow(resumingCall("a")))

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a", "agent:a-note-1", "agent:a-1", "agent:a-note-2", "agent:a-2", "agent:a-note-3", "agent:a-3"}, rig.calls(), "the resumed session, then a fresh one and its two replacements")
	assert.Contains(t, rig.h.agents.seen()[2].Prompt, "Hand-off 1 of 3")
	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], "The a step stopped at the context cap and each of its 3 hand-offs did the same.")
	assert.Contains(t, writer.notes[0], "Recommendation: Split the item: a fresh session of this step filled its window")
}

func TestHandoff_AResumedSessionThatStopsAtALimitOfZeroStartsNoNoteStep(t *testing.T) {
	t.Parallel()

	rig, writer := holdingHandoffRig(t)
	rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}})

	call := strings.Replace(resumingCall("a"), "limit = HANDOFF_STEP_LIMIT", "limit = 0", 1)
	_, err := rig.runHandoff(t, handoffFlow(call+"command(run = [\"show\", \"stop=\" + a.stop])\n"))

	require.NoError(t, err)
	assert.Equal(t, []string{"agent:a"}, rig.calls())
	assert.Equal(t, []string{"show stop=context"}, rig.h.commands.ran())
	assert.Empty(t, writer.notes)
}

// A step that a run records at every call would change each open run, so the count is on record only for a stop at the context cap.
func TestHandoff_AResumedSessionThatDoesNotFillItsWindowRecordsNoCountOfItsStop(t *testing.T) {
	t.Parallel()

	for name, ends := range map[string]map[string]agent.Outcome{"it_ends": {}, "a_turn_cap": {"agent:a": agent.OutcomeTurnCap}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.script(handoffScript{ends: ends})

			_, err := rig.runHandoff(t, handoffFlow(resumingCall("a")))
			require.NoError(t, err)

			names, err := rig.h.client(t, testVersion).stepNames(testRun)
			require.NoError(t, err)
			assert.Contains(t, strings.Join(names, " "), "agent:a")
			assert.NotContains(t, strings.Join(names, " "), "handoff-resumed")
		})
	}
}

// The caps of a run read the cost of a step from its record, so a stop at the context cap is there at the cost cap of the step, and unknown when the step has none.
func TestHandoff_AStopAtTheContextCapRecordsTheCostCapAsAnEstimateAndNoCapAsUnknown(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ extra, want string }{
		"a_cost_cap":  {", max_budget_usd = 3", "show 3.0 estimated=True unknown=False"},
		"no_cost_cap": {"", "show 0.0 estimated=False unknown=True"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}})

			call := strings.Replace(handoffCall("a", tc.extra), "limit = HANDOFF_STEP_LIMIT", "limit = 0", 1)
			_, err := rig.runHandoff(t, handoffFlow(call+"command(run = [\"show\", str(float(a.cost_usd)), \"estimated=%s\" % a.cost_estimated, \"unknown=%s\" % a.cost_unknown])\n"))

			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, rig.h.commands.ran())
		})
	}
}

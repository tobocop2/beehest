package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// idleLimitsAre checks the idle limit of every agent step of a run with stops at the context cap, so the run holds the note steps and the replacements too.
func idleLimitsAre(t *testing.T, minutes string, want time.Duration) {
	t.Helper()

	rig, file := exampleRig(t, handoffVerdicts)
	if minutes != "" {
		rig.setRound("agent_idle_minutes", json.Number(minutes))
	}

	ends := handoffStops(1, 1)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if ends[withoutStepNumber(request.Call)] {
			result.Outcome = agent.OutcomeContextCap
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	// The fake agents keep the calls of the domain audit apart from the others.
	for _, request := range append(rig.h.agents.seen(), rig.h.agents.audited()...) {
		assert.Equal(t, want, request.IdleTimeout, "the idle limit of "+request.Call)
	}
}

func TestExampleIdle_EveryAgentStepOfARunHasTheDefaultLimitOfSixtyMinutes(t *testing.T) {
	t.Parallel()
	idleLimitsAre(t, "", time.Hour)
}

func TestExampleIdle_TheSettingOfTheRoundChangesTheLimitOfEveryAgentStep(t *testing.T) {
	t.Parallel()
	idleLimitsAre(t, "90", 90*time.Minute)
}

func TestExampleIdle_TheLimitsOneAndOneDayAreAccepted(t *testing.T) {
	t.Parallel()

	for minutes, want := range map[string]time.Duration{"1": time.Minute, "1440": 24 * time.Hour} {
		t.Run(minutes, func(t *testing.T) {
			t.Parallel()
			idleLimitsAre(t, minutes, want)
		})
	}
}

func TestExampleIdle_ALimitOutsideOneTo1440IsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{"zero": json.Number("0"), "above_one_day": json.Number("1441"), "negative": json.Number("-1"), "text": "60", "fraction": json.Number("1.5")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, handoffVerdicts)
			rig.setRound("agent_idle_minutes", value)

			_, err := runPipeline(rig.h.engine(t), file)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "agent_idle_minutes")
			assert.NotContains(t, err.Error(), "is not a round setting", "the key is a setting")
			assert.Empty(t, rig.h.agents.seen(), "no agent starts")
		})
	}
}

// A step that wrote nothing for the whole limit has the outcome idle. The item stops, and the reason names the step.
func TestExampleIdle_AStepThatEndsIdleStopsTheItemWithAReasonThatNamesTheStep(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, handoffVerdicts)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if withoutStepNumber(request.Call) == "agent:implement" {
			result.Outcome = agent.OutcomeIdle
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.Error(t, err)
	assert.Regexp(t, `the agent step agent:implement#[0-9]+ of item 12 ended as idle`, err.Error())
}

// A run of one scenario reaches only some of the agent calls, so this table reads every call of the two files. A new call with no idle limit is red here.
func TestExampleIdle_EveryAgentCallOfTheExampleAndItsLoopPassesTheLimit(t *testing.T) {
	t.Parallel()

	// The rig holds a copy of the workflow of the example.
	_, workflow := exampleRig(t, handoffVerdicts)

	for name, path := range map[string]string{
		"workflow": workflow,
		"loop":     filepath.Join("..", "workflow", "lib", "review_fix.star"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text, err := os.ReadFile(filepath.Clean(path))
			require.NoError(t, err)

			file, err := model.StarlarkFileOptions().Parse(path, text, 0)
			require.NoError(t, err)

			lines := strings.Split(string(text), "\n")
			calls := 0

			syntax.Walk(file, func(node syntax.Node) bool {
				call, isCall := node.(*syntax.CallExpr)
				if isCall && slices.Contains([]string{"agent", "handoff_agent", "review_fix", "fix_agent"}, starCallName(call)) {
					calls++

					start, _ := call.Span()
					assert.True(t, passesIdleLimit(call, lines), "%s:%d: the call of %s passes no idle limit", path, start.Line, starCallName(call))
				}

				return true
			})

			assert.Positive(t, calls, "the test reads the agent calls of %s", path)
		})
	}
}

// starCallName is the name of the function or of the field that the call calls.
func starCallName(call *syntax.CallExpr) string {
	switch called := call.Fn.(type) {
	case *syntax.Ident:
		return called.Name
	case *syntax.DotExpr:
		return called.Name.Name
	default:
		return ""
	}
}

// passesIdleLimit says whether the call passes the idle limit of the round, or forwards the arguments of a call that does.
func passesIdleLimit(call *syntax.CallExpr, lines []string) bool {
	return slices.ContainsFunc(call.Args, func(arg syntax.Expr) bool {
		start, end := arg.Span()
		if start.Line != end.Line {
			return false
		}

		written := string([]rune(lines[start.Line-1])[start.Col-1 : end.Col-1])

		return slices.Contains([]string{
			"idle_timeout = _idle(round_settings)", "idle_timeout = loop.idle_timeout", "idle_timeout = idle_timeout",
			"**resume", "**call", `**_hold_checked(resume, round_settings["issue_headings"])`, `**_hold_checked(call, round_settings["issue_headings"])`,
		}, written) || strings.HasPrefix(written, "**_review_args(")
	})
}

// The design step and the fix that resumes after an answer of the owner start only in these two runs.
func TestExampleIdle_TheDesignStepAndAResumedFixHaveTheLimit(t *testing.T) {
	t.Parallel()

	everyRequestHasOneHour := func(t *testing.T, agents *fakeAgents) {
		t.Helper()

		for _, request := range append(agents.seen(), agents.audited()...) {
			assert.Equal(t, time.Hour, request.IdleTimeout, "the idle limit of "+request.Call)
		}
	}

	t.Run("design", func(t *testing.T) {
		t.Parallel()

		rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
		rig.h.writer = newFakeWriter()

		_, err := runPipeline(rig.h.engine(t), file)

		require.NoError(t, err)
		require.NotEmpty(t, requestsWith(rig, designMarker), "the run reaches the design step")
		everyRequestHasOneHour(t, rig.h.agents)
	})

	t.Run("a resumed fix", func(t *testing.T) {
		t.Parallel()

		rig, _, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, "[]", false)
		engine := rig.h.engine(t)

		_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

		require.NoError(t, err)
		require.NotEmpty(t, requestsWith(rig.agentRig, answerMarker), "the run resumes the fix")
		everyRequestHasOneHour(t, rig.h.agents)
	})
}

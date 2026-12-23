package flow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// handoffDefaultPercent is the share of the window that the example hands off at when vars.round sets none.
const handoffDefaultPercent = 80

// handoffStepLimit and handoffItemLimit are the limits of handoff.star: the replacements of one step, and of all steps of one item.
const (
	handoffStepLimit = 2
	handoffItemLimit = 3
)

// handoffFinish is the third option of the hold note of handoff.star.
const handoffFinish = "Finish the item by hand in its folder."

// handoffLane matches the names of the calls that carry the share: the implement call, its sweep, the fix calls and their replacements. No note step or answer step matches.
var handoffLane = regexp.MustCompile(`^agent:(implement|implement-sweep|fix-scoped-[0-9]+)(-[0-9]+)?$`)

// handoffFresh matches the replacements of the implement step and of a fix.
var handoffFresh = regexp.MustCompile(`^agent:(implement|fix-scoped-[0-9]+)-[0-9]+$`)

func handoffVerdicts(review int) string {
	if review == 1 {
		return "changes"
	}

	return "approve"
}

// handoffNames lists the call names of a step and its replacements: name, name-1, name-2, name-3. Only a step that resumes a session has the last one.
func handoffNames(name string) []string {
	return []string{"agent:" + name, "agent:" + name + "-1", "agent:" + name + "-2", "agent:" + name + "-3"}
}

// handoffInserts lists the calls that r hand-offs add after the call of a step: a note step and a replacement for each.
func handoffInserts(name string, r int) []string {
	var out []string

	for j := 1; j <= r; j++ {
		out = append(out, fmt.Sprintf("agent:%s-note-%d", name, j), fmt.Sprintf("agent:%s-%d", name, j))
	}

	return out
}

// handoffExpected builds the calls of a run with kImpl context stops of the implement step and kFix of the first fix from the calls of a run with none.
// The fix resumes a session, so its first stop uses no replacement. The implement step starts fresh, so each of its stops does.
// It returns the name of the held step and the reason that its note gives, both empty when no step is held.
func handoffExpected(control []string, kImpl, kFix int) (calls []string, held, why string) {
	rImpl := min(kImpl, handoffStepLimit, handoffItemLimit)
	left := handoffItemLimit - rImpl
	free := min(kFix, 1)
	rFix := free + min(kFix-free, handoffStepLimit, left)
	iImpl := slices.Index(control, "agent:implement")
	iFix := slices.Index(control, "agent:fix-scoped-2")

	if kImpl > rImpl {
		return append(slices.Clone(control[:iImpl+1]), handoffInserts("implement", rImpl)...), "implement", "each of its 2 hand-offs did the same"
	}

	head := append(slices.Clone(control[:iImpl+1]), handoffInserts("implement", rImpl)...)
	head = append(head, control[iImpl+1:iFix+1]...)
	head = append(head, handoffInserts("fix-scoped-2", rFix)...)

	if kFix > rFix {
		why = "each of its 3 hand-offs did the same"
		if left < handoffStepLimit {
			why = "the item has no hand-off left"
		}

		return head, "fix-scoped-2", why
	}

	return append(head, control[iFix+1:]...), "", ""
}

type handoffRun struct {
	rig    *agentRig
	writer *fakeWriter
	err    error
}

// handoffRunOf runs the example with the context stops of the calls in ends. percent is the value of vars.round.handoff_percent, or "" for none.
// A held run is answered while it runs.
func handoffRunOf(t *testing.T, percent string, ends map[string]bool, held bool) handoffRun {
	t.Helper()

	rig, file := exampleRig(t, handoffVerdicts)
	writer := newFakeWriter()
	rig.h.writer = writer

	if percent != "" {
		rig.setRound("handoff_percent", json.Number(percent))
	}

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if ends[withoutStepNumber(request.Call)] {
			result.Outcome = agent.OutcomeContextCap
		}

		return result
	}

	engine := rig.h.engine(t)

	var err error

	if held {
		_, err = answerHoldsWhileRunning(t, rig.h, handoffFinish, func() (ItemResult, error) { return runPipeline(engine, file) })
	} else {
		_, err = runPipeline(engine, file)
	}

	return handoffRun{rig: rig, writer: writer, err: err}
}

// handoffStops makes the context stops of the first kImpl runs of the implement step and the first kFix runs of the first fix.
func handoffStops(kImpl, kFix int) map[string]bool {
	ends := map[string]bool{}

	for j := 0; j < kImpl && j < 3; j++ {
		ends[handoffNames("implement")[j]] = true
	}

	for j := range kFix {
		ends[handoffNames("fix-scoped-2")[j]] = true
	}

	return ends
}

// handoffCheckRequests checks the share and the shape of every request of a run against the share that the setting names.
func handoffCheckRequests(t *testing.T, requests []AgentRequest, want int) {
	t.Helper()

	for _, request := range requests {
		name := withoutStepNumber(request.Call)
		if handoffLane.MatchString(name) {
			assert.Equal(t, want, request.MaxContextPercent, "the share of "+name)
		} else {
			assert.Zero(t, request.MaxContextPercent, "no other step carries a share: "+name)
		}

		if strings.Contains(name, "-note-") {
			assert.True(t, request.NoEdits, "the note step edits no file: "+name)
			assert.NotEmpty(t, request.Resume, "the note step resumes the capped session: "+name)
		}

		if handoffFresh.MatchString(name) {
			assert.Empty(t, request.Resume, "a replacement starts a fresh session: "+name)
			assert.Contains(t, request.Prompt, "the capped step stopped at", "the prompt of the replacement shows the text of the note: "+name)
		}
	}
}

// Every pair of context-stop counts of the implement step and the first fix, under one share, with 16 pairs for each share. A test of its own for each share lets the
// shard tool of make test place the three runs apart. The expected calls are arithmetic on the calls of a run with no stop.
func TestExampleHandoff_TheImplementAndFixLanesHandOffAtTheDefaultShareUnderEachPairOfStopCounts(t *testing.T) {
	t.Parallel()
	handoffMatrix(t, "")
}

func TestExampleHandoff_TheImplementAndFixLanesHandOffAtSeventyPercentUnderEachPairOfStopCounts(t *testing.T) {
	t.Parallel()
	handoffMatrix(t, "70")
}

func TestExampleHandoff_TheImplementAndFixLanesHandOffAtEightyFivePercentUnderEachPairOfStopCounts(t *testing.T) {
	t.Parallel()
	handoffMatrix(t, "85")
}

// handoffMatrix runs the 16 pairs of stop counts under the share, "" for the default, and checks each run.
func handoffMatrix(t *testing.T, percent string) {
	t.Helper()

	control := handoffRunOf(t, "", nil, false)
	require.NoError(t, control.err)

	controlCalls := control.rig.calls()
	require.Contains(t, controlCalls, "agent:implement")
	require.Contains(t, controlCalls, "agent:fix-scoped-2")

	want := handoffShareOf(t, percent)
	count := 0

	for kImpl := 0; kImpl <= 3; kImpl++ {
		for kFix := 0; kFix <= 4; kFix++ {
			if kImpl == 3 && kFix > 0 {
				continue
			}

			count++

			t.Run(fmt.Sprintf("share_%s_implement_%d_fix_%d", percent, kImpl, kFix), func(t *testing.T) {
				t.Parallel()
				handoffCheckPair(t, controlCalls, percent, want, kImpl, kFix)
			})
		}
	}

	assert.Equal(t, 16, count, "the generator makes 16 pairs of stop counts")
}

// The sweep takes its replacements from the count of the item, so implement stops that used two of the three leave one for the sweep. The first stop of the sweep is a stop
// of the resumed session and uses none, the second uses the last one, and the third finds none left, so the item goes on hold.
func TestExampleHandoff_ASweepThatStopsAfterTwoReplacementsOfTheImplementStepFindsNoneLeftOfTheItem(t *testing.T) {
	t.Parallel()
	handoffCheckSweepHold(t, 2, 3, 2, "the item has no hand-off left")
}

// A sweep whose resumed session and three fresh sessions stop puts the item on hold. The answer of the owner ends the item with the REFUSE.
func TestExampleHandoff_ASweepThatStopsInThreeFreshSessionsGoesOnHoldAndTheAnswerOfTheOwnerEndsItWithARefuse(t *testing.T) {
	t.Parallel()
	handoffCheckSweepHold(t, 0, 4, 3, "each of its 3 hand-offs did the same")
}

// handoffCheckSweepHold stops the implement step kImpl times and the sweep kSweep times, and checks that the sweep gets rSweep replacements, then holds the item with
// the reason why, and that the item ends with the REFUSE after the answer.
func handoffCheckSweepHold(t *testing.T, kImpl, kSweep, rSweep int, why string) {
	t.Helper()

	control := handoffRunOf(t, "", nil, false)
	require.NoError(t, control.err)

	controlCalls := control.rig.calls()
	iImpl := slices.Index(controlCalls, "agent:implement")
	iSweep := slices.Index(controlCalls, "agent:implement-sweep")
	require.Greater(t, iSweep, iImpl)

	ends := map[string]bool{}

	for j := 0; j < kImpl; j++ {
		ends[handoffNames("implement")[j]] = true
	}

	for j := 0; j < kSweep; j++ {
		ends[handoffNames("implement-sweep")[j]] = true
	}

	want := append(slices.Clone(controlCalls[:iImpl+1]), handoffInserts("implement", kImpl)...)
	want = append(want, controlCalls[iImpl+1:iSweep+1]...)
	want = append(want, handoffInserts("implement-sweep", rSweep)...)

	got := handoffRunOf(t, "", ends, true)

	assert.Equal(t, want, got.rig.calls(), "the sweep gets its replacements from the count of the item, and no step starts after the hold")
	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "REFUSE", "after the answer of the owner the item ends at the cap")
	require.Len(t, got.writer.notes, 1, "one hold note")
	assert.Contains(t, got.writer.notes[0], "The implement-sweep step stopped at the context cap and "+why)
	require.NotEmpty(t, got.writer.statuses)
	assert.True(t, strings.HasSuffix(got.writer.statuses[0], "|hold"), "the item goes on hold: %v", got.writer.statuses)
}

// handoffShareOf is the share that a run asks of its steps: the default for the empty setting, else the number of the setting.
func handoffShareOf(t *testing.T, percent string) int {
	t.Helper()

	if percent == "" {
		return handoffDefaultPercent
	}

	var want int

	_, err := fmt.Sscanf(percent, "%d", &want)
	require.NoError(t, err)

	return want
}

// handoffCheckPair runs the lane with kImpl stops of the implement step and kFix stops of the first fix, and checks the calls, the requests and the hold.
func handoffCheckPair(t *testing.T, controlCalls []string, percent string, want, kImpl, kFix int) {
	t.Helper()

	calls, held, why := handoffExpected(controlCalls, kImpl, kFix)
	got := handoffRunOf(t, percent, handoffStops(kImpl, kFix), held != "")

	assert.Equal(t, calls, got.rig.calls(), "the calls: a note step and a replacement after each context stop")
	handoffCheckRequests(t, got.rig.h.agents.seen(), want)

	if held == "" {
		require.NoError(t, got.err)
		assert.Empty(t, got.writer.notes, "no hold note when no hand-off runs out")

		return
	}

	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "REFUSE", "after the answer of the owner the item ends at the cap")
	require.Len(t, got.writer.notes, 1, "one hold note")
	assert.Contains(t, got.writer.notes[0], "The "+held+" step stopped at the context cap and "+why)
	require.NotEmpty(t, got.writer.statuses)
	assert.True(t, strings.HasSuffix(got.writer.statuses[0], "|hold"), "the item goes on hold: %v", got.writer.statuses)
}

// The sweep resumes the implement session, so a stop of the sweep gets a note step and a fresh replacement that shows the note.
func TestExampleHandoff_ASweepThatStopsAtTheShareGetsANoteStepAndAFreshReplacement(t *testing.T) {
	t.Parallel()

	control := handoffRunOf(t, "", nil, false)
	require.NoError(t, control.err)

	got := handoffRunOf(t, "", map[string]bool{"agent:implement-sweep": true}, false)
	require.NoError(t, got.err)

	want := slices.Clone(control.rig.calls())
	at := slices.Index(want, "agent:implement-sweep")
	require.GreaterOrEqual(t, at, 0)

	want = slices.Insert(want, at+1, handoffInserts("implement-sweep", 1)...)

	assert.Equal(t, want, got.rig.calls(), "the sweep is followed by its note step and its replacement")
	handoffCheckRequests(t, got.rig.h.agents.seen(), handoffDefaultPercent)

	for _, request := range got.rig.h.agents.seen() {
		if withoutStepNumber(request.Call) == "agent:implement-sweep-1" {
			assert.Empty(t, request.Resume, "the replacement of the sweep starts a fresh session")
			assert.Contains(t, request.Prompt, "Hand-off 1 of 3", "the prompt of the replacement of the sweep shows the note")
		}
	}
}

// A note step that a timeout ends is no failure of the item: the replacement of the implement step starts from the fallback note, which says that the note step timed out.
func TestExampleHandoff_ANoteStepThatTimesOutGivesTheReplacementAFallbackNoteAndTheItemGoesOn(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, handoffVerdicts)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)

		switch withoutStepNumber(request.Call) {
		case "agent:implement":
			result.Outcome = agent.OutcomeContextCap
		case "agent:implement-note-1":
			result.Outcome = agent.OutcomeTimedOut
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "a note step that timed out is a fallback and not a failure")

	found := false

	for _, request := range rig.h.agents.seen() {
		if withoutStepNumber(request.Call) == "agent:implement-1" {
			found = true

			assert.Contains(t, request.Prompt, "The note step timed out before it wrote a hand-off")
		}
	}

	assert.True(t, found, "the implement step has a replacement")
}

// A share that the round refuses is refused before any agent starts, and the message does not call the key unknown.
func TestExampleHandoff_AShareOutsideOneToEightyFiveIsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{"zero": json.Number("0"), "above_the_cap": json.Number("86"), "negative": json.Number("-1"), "text": "80", "bool": true, "fraction": json.Number("80.5")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, handoffVerdicts)
			rig.setRound("handoff_percent", value)

			_, err := runPipeline(rig.h.engine(t), file)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "handoff_percent")
			assert.NotContains(t, err.Error(), "is not a round setting", "the key is a setting")
			assert.Empty(t, rig.h.agents.seen(), "no agent starts")
		})
	}
}

// The ends of the range are accepted.
func TestExampleHandoff_TheSharesOneAndEightyFiveAreAccepted(t *testing.T) {
	t.Parallel()

	for _, percent := range []string{"1", "85"} {
		got := handoffRunOf(t, percent, nil, false)

		require.NoError(t, got.err, percent)
		handoffCheckRequests(t, got.rig.h.agents.seen(), map[string]int{"1": 1, "85": 85}[percent])
	}
}

// A turn cap or a budget cap on the implement step is no context stop: the item ends as before, with no note step.
func TestExampleHandoff_ATurnOrBudgetCapOnTheImplementStepIsStillARefuseWithNoNoteStep(t *testing.T) {
	t.Parallel()

	for _, outcome := range []agent.Outcome{agent.OutcomeTurnCap, agent.OutcomeBudgetCap} {
		rig, file := exampleRig(t, handoffVerdicts)
		inner := rig.h.agents.result
		rig.h.agents.result = func(request AgentRequest) agent.Result {
			result := inner(request)
			if withoutStepNumber(request.Call) == "agent:implement" {
				result.Outcome = outcome
			}

			return result
		}

		_, err := runPipeline(rig.h.engine(t), file)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "REFUSE")

		for _, call := range rig.calls() {
			assert.NotContains(t, call, "-note-", "no note step for a cap that is not context")
		}
	}
}

// A run that stops at no cap renders no hand-off block in the prompts of the implement step, its sweep and the fix.
func TestExampleHandoff_APromptOfARunWithNoContextStopShowsNoNote(t *testing.T) {
	t.Parallel()

	got := handoffRunOf(t, "", nil, false)
	require.NoError(t, got.err)

	seen := map[string]bool{}

	for _, request := range got.rig.h.agents.seen() {
		name := withoutStepNumber(request.Call)
		seen[name] = true

		assert.NotContains(t, request.Prompt, "Hand-off from the agent before you", name)
	}

	for _, name := range []string{"agent:implement", "agent:implement-sweep", "agent:fix-scoped-2"} {
		assert.True(t, seen[name], "the run starts the step "+name)
	}
}

// handoffStreamScript plays the recorded stream and then hangs, as the CLI does until the runner ends it.
const handoffStreamScript = `#!/bin/sh
cat > /dev/null
cat "$(dirname "$0")/stream"
sleep 30
`

// The answer to a hold of a fix resumes the fix lane as a short turn: it carries no share, while the fix that held carries the share.
func TestExampleHandoff_TheStepThatAnswersAHoldOfAFixCarriesNoShareAndTheFixThatHeldDoes(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, "[]", false)
	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })
	require.NoError(t, err)

	fixes := requestsWith(rig.agentRig, fixMarker)
	require.Len(t, fixes, 1)
	assert.Equal(t, handoffDefaultPercent, fixes[0].MaxContextPercent, "the fix that held carries the share")

	answered := requestsWith(rig.agentRig, answerMarker)
	require.Len(t, answered, 1)
	assert.Zero(t, answered[0].MaxContextPercent, "the step that answers the hold carries no share")
}

// The share that the example asks of the implement step, with the default window of the engine, ends the recorded stream of the Claude adapter as a context cap.
func TestExampleHandoff_TheShareOfTheExampleEndsTheRecordedStreamAsAContextCap(t *testing.T) {
	run := handoffRunOf(t, "", nil, false)
	require.NoError(t, run.err)

	percent := 0

	for _, request := range run.rig.h.agents.seen() {
		if withoutStepNumber(request.Call) == "agent:implement" {
			percent = request.MaxContextPercent
		}
	}

	require.Equal(t, handoffDefaultPercent, percent, "the example asks for the default share")

	stream, err := os.ReadFile(filepath.Join("..", "agent", "claude", "testdata", "context-stream.jsonl"))
	require.NoError(t, err)

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), handoffStreamScript))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "stream"), stream, 0o600)) //nolint:gosec // the folder is a t.TempDir of this test
	t.Setenv("PATH", bin+":/bin:/usr/bin")

	home := t.TempDir()
	login := filepath.Join(home, "login")
	require.NoError(t, os.Mkdir(login, 0o700))

	work, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	var log bytes.Buffer

	got := agent.Runner{}.Run(t.Context(), agent.Spec{
		Adapter:           claude.New(nil),
		Runner:            model.Runner{Name: "main", Agent: claude.Name, ConfigDir: login},
		Dir:               work,
		Prompt:            "do the step\n",
		ConfigFolder:      login,
		Env:               map[string]string{"PATH": bin + ":/bin:/usr/bin", "HOME": home, "LC_ALL": "C"},
		Token:             "tok-test-value",
		Log:               &log,
		MaxContextPercent: percent,
		ContextWindow:     config.DefaultContextWindowTokens,
	})

	assert.Equal(t, agent.OutcomeContextCap, got.Outcome, "the second turn holds 85 percent of the default window")
	assert.Contains(t, log.String(), "second turn")
}

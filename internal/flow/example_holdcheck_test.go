package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shortNote is a hold note with one option, which hold_item refuses.
const shortNote = `{"question":"q","options":["a"],"recommendation":"a"}`

const shortNoteReason = "REFUSE: the hold note has fewer than two options."

// firstTry matches the first try of the lane of the kind: its own step, or with answered the step that an answer resumes.
func firstTry(kind string, answered bool) func(AgentRequest) bool {
	return func(request AgentRequest) bool {
		if answered {
			return request.Lost == nil && strings.Contains(request.Call, kind+"-answer")
		}

		return request.Lost == nil && holdsInRequest(kind, request, false)
	}
}

// writesNote makes each request that match accepts write the note.
func writesNote(rig *agentRig, match func(AgentRequest) bool, note string) {
	rewrites(rig, match, func(outputs map[string]string) { outputs["hold"] = note })
}

// corrections returns the reason that each try after a refused file got.
func corrections(rig *agentRig) []string {
	var found []string

	for _, request := range rig.h.agents.seen() {
		if request.Lost != nil {
			found = append(found, request.Lost.Continue)
		}
	}

	return found
}

func TestExampleHold_CorrectionOfAWrongNoteInItsStep(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		kind     string
		answered bool
		// questions is the number of notes that reach the item: the good question that comes before an answered step.
		questions int
	}{
		"plan":                      {"plan", false, 0},
		"implement":                 {"implement", false, 0},
		"fix":                       {"fix", false, 0},
		"plan after an answer":      {"plan", true, 1},
		"implement after an answer": {"implement", true, 1},
		"fix after an answer":       {"fix", true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, "none", "", nil)
			if tc.answered {
				writesNote(rig.agentRig, firstTry(tc.kind, false), holdNote)
			}

			writesNote(rig.agentRig, firstTry(tc.kind, tc.answered), shortNote)

			_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(rig.h.engine(t), file) })

			require.NoError(t, err)
			require.Len(t, corrections(rig.agentRig), 1)
			assert.Contains(t, corrections(rig.agentRig)[0], shortNoteReason)
			assert.Len(t, writer.notes, tc.questions)
		})
	}
}

func TestExampleHold_CorrectionThatIsAGoodNoteAsksTheOwner(t *testing.T) {
	t.Parallel()

	rig, writer, file := holdingShort(t, "implement", holdNote, nil)
	writesNote(rig.agentRig, firstTry("implement", false), shortNote)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(rig.h.engine(t), file) })

	require.NoError(t, err)
	require.Len(t, corrections(rig.agentRig), 1)
	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], holdText)
}

func TestExampleHold_CorrectionThatIsWrongTooStopsTheItemWithTheReason(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ note, reason string }{
		"does not parse":            {"Should I go on?", "REFUSE: the hold note is not a JSON object"},
		"a missing field":           {`{"question":"q","options":["a","b"]}`, "REFUSE: the hold note has no recommendation."},
		"a field of the wrong type": {`{"question":7,"options":["a","b"],"recommendation":"a"}`, "REFUSE: the hold note has no question."},
		"one option":                {shortNote, shortNoteReason},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, "none", "", nil)
			writesNote(rig.agentRig, func(request AgentRequest) bool { return holdsInRequest("implement", request, false) }, tc.note)

			_, err := runPipeline(rig.h.engine(t), file)

			require.ErrorContains(t, err, tc.reason)
			assert.Len(t, corrections(rig.agentRig), 1)
			assert.Empty(t, writer.notes)
		})
	}
}

func TestExampleHold_CorrectionOfAWrongNoteSurvivesAStoppedEngine(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		kind string
		// hang is the number of the agent start that the engine stops in: the try that corrects.
		hang int
	}{
		"plan":      {"plan", 2},
		"implement": {"implement", 3},
		"fix":       {"fix", 6},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, "none", "", nil)
			writesNote(rig.agentRig, firstTry(tc.kind, false), shortNote)
			rig.h.agents.hangAt = tc.hang

			again := stopAndRecover(t, rig.agentRig, file, tc.hang)

			require.NotNil(t, again.Lost)
			assert.Contains(t, again.Lost.Continue, shortNoteReason)
			assert.Empty(t, writer.notes)
		})
	}
}

func TestExample_TheReviewAndFixPromptsSayThatTheStepRefusesAnUnknownID(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingShort(t, "none", "", nil)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	review := requestsWith(rig.agentRig, reviewMarker)
	require.NotEmpty(t, review)
	assert.Contains(t, review[0].Prompt, "At the first review the ledger is empty, so every `id` is empty. The step refuses an `id` that the ledger does not hold")

	fix := requestsWith(rig.agentRig, fixMarker)
	require.NotEmpty(t, fix)
	assert.Contains(t, fix[0].Prompt, "The step refuses an id that the ledger does not hold, and asks you to correct it.")
}

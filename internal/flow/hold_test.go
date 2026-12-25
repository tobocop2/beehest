package flow

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holdNote is a whole note of a lane, and holdText is the comment that hold_item writes for it.
const (
	holdNote = `{"question":"Should the cache drop old entries?","options":["Drop after a day","Keep them for ever"],"recommendation":"Drop after a day: the store grows without a bound."}`
	holdText = "Needs the owner: Should the cache drop old entries?\n\nOptions:\n1. Drop after a day\n2. Keep them for ever\n\nRecommendation: Drop after a day: the store grows without a bound."
)

// answerCommand is the end of the comment of a hold that no named person answers: the command that answers with the number of an option.
func answerCommand(item string) string {
	return "\n\nTo answer, run: beehest answer " + item + " <number of the option>"
}

// noteOutcome is what a run of hold_item gave: the error of the run, the comments and the statuses that the tracker writer got, and the step names that the run recorded.
type noteOutcome struct {
	err      error
	notes    []string
	statuses []string
	steps    []string
}

// runHoldItem runs hold_item on the item of the test with the note text raw.
func runHoldItem(t *testing.T, raw string) noteOutcome {
	t.Helper()

	return runHoldItemForbidding(t, raw, "[]")
}

// runHoldItemForbidding runs hold_item with the note text raw and the Starlark list forbid as its forbid_text.
func runHoldItemForbidding(t *testing.T, raw, forbid string) noteOutcome {
	t.Helper()

	return runHoldItemWith(t, raw, "forbid_text = "+forbid)
}

// runHoldItemWith runs hold_item with the note text raw and the keywords in Starlark text.
func runHoldItemWith(t *testing.T, raw, keywords string) noteOutcome {
	t.Helper()

	h := newHarness(t)
	w := newFakeWriter()
	h.writer = w
	engine := h.engine(t)
	client := h.client(t, testVersion)
	text := "load(\"@beehest//hold.star\", \"hold_item\")\n" + bodyFlow(fmt.Sprintf("hold_item(name = \"h\", id = \"1\", raw = %q, %s)\n", raw, keywords))

	done := startRun(t, engine, writeFlow(t, text))

	// A refused note ends the run before the wait. A good note waits, and the first option of holdNote answers it.
	deadline := time.Now().Add(eventTimeout)
	var outcome runOutcome

	for answered := false; !answered; {
		select {
		case outcome = <-done:
			answered = true
		default:
			replyErr := client.Reply(testItem, Reply{Text: "Drop after a day"})

			switch {
			case replyErr == nil:
				outcome = receive(t, done)
				answered = true
			case time.Now().After(deadline):
				t.Fatalf("the run neither ended nor took the answer: %v", replyErr)
			default:
				time.Sleep(10 * time.Millisecond)
			}
		}
	}

	return noteOutcome{err: outcome.err, notes: w.notes, statuses: w.statuses, steps: stepNames(t, engine)}
}

func TestHold_AHoldWithNoRecommendationIsRefused(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, raw, field string }{
		{"no recommendation", `{"question":"q","options":["a","b"]}`, "no recommendation"},
		{"a blank recommendation", `{"question":"q","options":["a","b"],"recommendation":"  "}`, "no recommendation"},
		{"a recommendation that is not text", `{"question":"q","options":["a","b"],"recommendation":7}`, "no recommendation"},
		{"one option", `{"question":"q","options":["a"],"recommendation":"a"}`, "fewer than two options"},
		{"no options", `{"question":"q","recommendation":"a"}`, "fewer than two options"},
		{"options that are not a list", `{"question":"q","options":"a b","recommendation":"a"}`, "fewer than two options"},
		{"a repeated option", `{"question":"q","options":["a","b","a"],"recommendation":"a"}`, "repeats option 1 as option 3"},
		{"a repeated option that differs in the blanks only", `{"question":"q","options":["a"," a "],"recommendation":"a"}`, "repeats option 1 as option 2"},
		{"an empty option", `{"question":"q","options":["a",""],"recommendation":"a"}`, "no option 2"},
		{"an option that is not text", `{"question":"q","options":["a",5],"recommendation":"a"}`, "no option 2"},
		{"a blank question", `{"question":" ","options":["a","b"],"recommendation":"a"}`, "no question"},
		{"a question that is not text", `{"question":5,"options":["a","b"],"recommendation":"a"}`, "no question"},
		{"text that is not JSON", `we need a ruling`, "not a JSON object"},
		{"text that is not JSON shows its start", `we need a ruling`, "we need a ruling"},
		{"a JSON list", `["a","b"]`, "not a JSON object"},
		{"long text that is not JSON shows 200 characters and ends", strings.Repeat("x", 300), strings.Repeat("x", 200) + "..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runHoldItem(t, tc.raw)

			require.Error(t, got.err)
			assert.Contains(t, got.err.Error(), "REFUSE:")
			assert.Contains(t, got.err.Error(), tc.field, "the error names the field that the note lacks")
			assert.Empty(t, got.notes, "a refused note writes no comment")
			assert.Empty(t, got.statuses, "a refused note sets no status")
			assert.Empty(t, got.steps, "a refused note starts no step")
		})
	}
}

func TestHold_ANoteWithOptionsAndARecommendationIsCommentedHoldsTheItemWaitsAndOpensItAgain(t *testing.T) {
	t.Parallel()

	got := runHoldItem(t, holdNote)

	require.NoError(t, got.err)
	assert.Equal(t, []string{testProject + "|1|" + testRun + ":hold-note|" + holdText + answerCommand("1")}, got.notes, "one comment with the question, each option and the recommendation, under the key hold-note")
	assert.Equal(t, []string{testProject + "|1|hold", testProject + "|1|open"}, got.statuses, "the status hold, then open after the answer")
	require.GreaterOrEqual(t, len(got.steps), 4, "the comment, the status, the wait and the status again: %v", got.steps)
	assert.Equal(t, "item_comment:h-note#1", got.steps[0], "the comment comes first")
	assert.Contains(t, strings.Join(got.steps[1:len(got.steps)-1], " "), "item_status:h-answer-hold#", "the wait sets the status hold once it is open")
	assert.Contains(t, strings.Join(got.steps[1:len(got.steps)-1], " "), "h-answer", "the wait takes the answer")
	assert.Contains(t, got.steps[len(got.steps)-1], "item_status:h-open#", "the status open comes after the answer")
}

func TestHold_AShownTextStillReplacesTheNoteAndTheWaitStillOffersTheOptions(t *testing.T) {
	t.Parallel()

	got := runHoldItemWith(t, holdNote, `shown = "A fixed sentence."`)

	require.NoError(t, got.err, "the answer is the first option of the note, so the wait offered the real options")
	assert.Equal(t, []string{testProject + "|1|" + testRun + ":hold-note|A fixed sentence." + answerCommand("1")}, got.notes, "the comment holds the fixed sentence and no part of the note")
}

func TestHold_AShownTextReplacesTheNoteInTheCommentAndTheItemStillGoesOnHold(t *testing.T) {
	t.Parallel()

	got := runHoldItemWith(t, holdNote, `shown = "A fixed sentence."`)

	require.NoError(t, got.err)
	assert.Equal(t, []string{testProject + "|1|" + testRun + ":hold-note|A fixed sentence." + answerCommand("1")}, got.notes, "the comment holds the shown text and no part of the note")
	assert.Equal(t, []string{testProject + "|1|hold", testProject + "|1|open"}, got.statuses, "the status is hold, then open")
}

func TestHold_ANoteThatIsNotWholeIsRefusedEvenWhenAShownTextIsGiven(t *testing.T) {
	t.Parallel()

	got := runHoldItemWith(t, `{"question":"q","options":["a","b"]}`, `shown = "A fixed sentence."`)

	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "no recommendation", "the note is checked as before")
	assert.Empty(t, got.notes, "a refused note writes no comment")
	assert.Empty(t, got.statuses, "a refused note sets no status")
}

func TestHold_ABlankAroundTheQuestionTheOptionsAndTheRecommendationIsTrimmedInTheComment(t *testing.T) {
	t.Parallel()

	got := runHoldItem(t, `{"question":"  Should the cache drop old entries?\n","options":[" Drop after a day ","\tKeep them for ever"],"recommendation":" Drop after a day: the store grows without a bound. "}`)

	require.NoError(t, got.err)
	assert.Equal(t, []string{testProject + "|1|" + testRun + ":hold-note|" + holdText + answerCommand("1")}, got.notes, "the comment holds each field with no blank around it")
}

func TestHold_ANoteWithALineThatMatchesAForbiddenPatternWritesNoCommentAndNoStatus(t *testing.T) {
	t.Parallel()

	raw := `{"question":"Should the cache drop old entries?","options":["Drop after a day","Keep them for ever"],"recommendation":"Drop after a day.\nCo-Authored-By: Claude"}`

	got := runHoldItemForbidding(t, raw, `["(?i)uthored-By: Claude"]`)

	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "forbid_text", "the comment refuses the line that matches the pattern")
	assert.Empty(t, got.notes, "a refused comment is not written")
	assert.Empty(t, got.statuses, "the item is not put on hold when the comment is refused")

	clean := runHoldItemForbidding(t, holdNote, `["(?i)uthored-By: Claude"]`)

	require.NoError(t, clean.err, "the same pattern lets a clean note through")
	assert.Equal(t, []string{testProject + "|1|hold", testProject + "|1|open"}, clean.statuses)
}

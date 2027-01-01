package flow

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestChoiceCodes_TheLettersFollowTheQuestionAndItsChoices(t *testing.T) {
	t.Parallel()

	codes := choiceCodes("Ship it?", []string{"yes", "no"})
	require.Len(t, codes, 2)
	assert.Regexp(t, `^1-[bcdfghjklmnpqrstvwxz]{4}$`, codes[0])
	assert.Equal(t, "2"+codes[0][1:], codes[1], "all choices of one question have the same letters")
	assert.Equal(t, codes, choiceCodes("Ship it?", []string{"yes", "no"}), "the same question has the same codes")
	assert.Nil(t, choiceCodes("Ship it?", nil))

	for name, other := range map[string][]string{
		"another_question":   choiceCodes("Ship it now?", []string{"yes", "no"}),
		"another_choice":     choiceCodes("Ship it?", []string{"yes", "not"}),
		"another_order":      choiceCodes("Ship it?", []string{"no", "yes"}),
		"text_moved_between": choiceCodes("Ship it?y", []string{"es", "no"}),
	} {
		assert.NotEqual(t, codes[0], other[0], name)
	}
}

func TestIsCode_ANumberADashAndFourConsonants(t *testing.T) {
	t.Parallel()

	for word, want := range map[string]bool{
		"1-kfmt": true, "12-KFMT": true,
		"kfmt": false, "1-kfm": false, "1-kfmtq": false, "1-days": false, "x-kfmt": false, "-1-kfmt": false, "2": false, "": false,
	} {
		assert.Equal(t, want, IsCode(word), "%q", word)
	}
}

func TestPick_ReadsACodeWithItsReason(t *testing.T) {
	t.Parallel()

	asked := Asked{Question: "Ship it?", Choices: []string{"yes", "no, not yet", "1-bcdf"}, Codes: []string{"1-kfmt", "2-kfmt", "3-kfmt"}}

	for name, test := range map[string]struct {
		text, choice, reason string
	}{
		"code":                              {text: "2-kfmt", choice: "no, not yet"},
		"code_in_capitals":                  {text: "2-KFMT", choice: "no, not yet"},
		"code_and_reason":                   {text: "1-kfmt only after the release", choice: "yes", reason: "only after the release"},
		"reason_on_the_next_lines":          {text: "1-kfmt\n\nafter\nthe release\n", choice: "yes", reason: "after\nthe release"},
		"a_choice_with_the_form_of_a_code":  {text: "1-bcdf", choice: "1-bcdf"},
		"number":                            {text: "2", choice: "no, not yet"},
		"number_and_text_is_left_as_it_is":  {text: "2 because of the freeze", choice: "2 because of the freeze"},
		"any_other_text_is_left_as_it_is":   {text: "maybe", choice: "maybe"},
		"a_word_that_only_looks_like_a_day": {text: "3-days later", choice: "3-days later"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			choice, reason, err := asked.pick(test.text)
			require.NoError(t, err)
			assert.Equal(t, test.choice, choice)
			assert.Equal(t, test.reason, reason)
		})
	}
}

func TestPick_RefusesACodeThatPicksNothingAndShowsHowToAnswer(t *testing.T) {
	t.Parallel()

	coded := []string{"1-kfmt", "2-kfmt"}
	withCodes := `Answer with 1-kfmt (yes) or 2-kfmt (no, not yet). The open question is "Ship it?".`

	for name, test := range map[string]struct {
		codes      []string
		text, want string
	}{
		"code_of_another_question": {codes: coded, text: "2-bcdr because", want: "the code 2-bcdr belongs to another question. " + withCodes},
		"number_with_no_choice":    {codes: coded, text: "3-KFMT", want: "the question has no choice with the code 3-KFMT. " + withCodes},
		// A wait that an older build opened stores no codes.
		"wait_with_no_codes": {text: "1-kfmt", want: `the code 1-kfmt belongs to another question. Answer with yes or no, not yet. The open question is "Ship it?".`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			asked := Asked{Question: "Ship it?", Choices: []string{"yes", "no, not yet"}, Codes: test.codes}

			_, _, err := asked.pick(test.text)
			require.ErrorIs(t, err, errRefusedAnswer)
			require.EqualError(t, err, errRefusedAnswer.Error()+": "+test.want)
		})
	}
}

func TestRefuses_AWaitWithNoCodesListsItsChoices(t *testing.T) {
	t.Parallel()

	asked := Asked{Question: "Ship it?", Choices: []string{"yes", "no"}}

	require.EqualError(t, asked.refuses("", "later"),
		errRefusedAnswer.Error()+`: "later" is not one of the choices. Answer with yes or no. The open question is "Ship it?".`)
}

// codedOpen waits until the run asks on a wait other than past, and returns what it asks.
func codedOpen(t *testing.T, client *Client, past string) Asked {
	t.Helper()

	var found Asked

	waitOn(t, condition(func() bool {
		asked := askedOf(t, client)
		if asked == nil || asked.Wait == past {
			return false
		}

		found = *asked

		return true
	}))

	return found
}

func TestReply_ACodeOfAnEarlierQuestionPicksNothing(t *testing.T) {
	t.Parallel()

	for name, second := range map[string]string{
		"another_question":     `question = "Delete the tag?", choices = ["delete", "keep"]`,
		"the_choices_moved":    `question = "Delete the branch?", choices = ["delete", "keep"]`,
		"the_question_changed": `question = "Keep the backup?", choices = ["keep", "delete"]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, "def main(item):\n    wait(name = \"one\", question = \"Delete the branch?\", choices = [\"keep\", \"delete\"])\n"+
				"    r = wait(name = \"two\", "+second+")\n    if r.answer != \"delete\":\n        fail(\"WRONG \" + r.answer)\n")

			engine, client := h.engine(t), h.client(t, testVersion)
			done := runInBackground(engine, testItem)

			first := codedOpen(t, client, "")
			require.Len(t, first.Codes, 2)
			require.NoError(t, client.Reply(testItem, Reply{Text: first.Codes[0]}))
			now := codedOpen(t, client, first.Wait)

			_, err := client.Answer(testItem, Reply{Text: first.Codes[0]})
			require.ErrorContains(t, err, "belongs to another question")

			_, err = client.Answer(testItem, Reply{Text: now.Codes[slices.Index(now.Choices, "delete")]})
			require.NoError(t, err)
			require.NoError(t, receive(t, done).err)
		})
	}
}

func TestReply_ACodeWithAReasonGivesTheChoiceAndTheReason(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, numberedFlow)

	var got []agent.Message

	h.agents.talk = func(ctx context.Context, request AgentRequest) { got = request.Talk.Due(ctx, "") }

	engine, client := h.engine(t), h.client(t, testVersion)
	done := runInBackground(engine, testItem)
	codes := codedOpen(t, client, "").Codes

	_, err := client.Answer(testItem, Reply{Text: "2 because of the freeze"})
	require.ErrorContains(t, err, "Answer with "+codes[0]+" (yes) or "+codes[1]+" (no, not yet).", "a number with a text is never guessed")

	_, err = client.Answer(testItem, Reply{Text: codes[1] + " after the freeze", Note: "and after the release"})
	require.ErrorContains(t, err, "give the reason after the code or with --note, not both")

	choice, err := client.Answer(testItem, Reply{Text: codes[1] + " only after the release", Key: strings.Repeat("k", 64)})
	require.NoError(t, err)
	assert.Equal(t, "no, not yet", choice)
	require.NoError(t, receive(t, done).err)

	require.Len(t, got, 1)
	assert.Contains(t, got[0].Text, "The answer to the question of this run is \"no, not yet\". The note with the answer is:\nonly after the release")
}

func TestWait_AWaitWithViaStoresTheCodesOfItsChoices(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "no"}`))

	asked := codedOpen(t, client, "")
	assert.Equal(t, choiceCodes(asked.Question, asked.Choices), asked.Codes)
	require.Len(t, asked.Codes, 2)

	h.forge.say(7, "bo", "no")
	require.NoError(t, receive(t, done).err)
}

package remediation_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A lane writes the words of the draft only when the run declares the outputs for them: a foreign item and a run of an older file have none.
func TestLanePrompts_AskForTheWordsOfTheDraftOnlyWhenTheRunReadsThem(t *testing.T) {
	t.Parallel()

	const rule = "Write the outputs `pr_title` and `pr_text`"

	for _, prompt := range []string{"implement", "answer"} {
		data := promptData(facts())
		assert.NotContains(t, fillPrompt(t, prompt, data), rule, prompt)

		data["draft_text"] = true
		assert.Contains(t, fillPrompt(t, prompt, data), rule, prompt)
	}

	data := promptData(facts())
	assert.NotContains(t, fillPrompt(t, "settle", data), rule)

	data["draft"] = map[string]any{"title": "Add both forms", "text": "The change adds both forms."}
	settle := fillPrompt(t, "settle", data)
	assert.Contains(t, settle, rule)
	assert.Contains(t, settle, "The last title of the lanes is: Add both forms")
	assert.Contains(t, settle, "The change adds both forms.")
}

func TestAnswerPrompt_NamesThePersonOnlyWhenTheRecordDoes(t *testing.T) {
	t.Parallel()

	data := promptData(facts())
	unnamed := fillPrompt(t, "answer", data)
	assert.Contains(t, unnamed, "A person answered your question. The record names nobody, so do not write who decided.")
	assert.NotContains(t, unnamed, "The owner")

	data["by"] = "ann"
	named := fillPrompt(t, "answer", data)
	assert.Contains(t, named, "ann answered your question.")
	assert.NotContains(t, named, "names nobody")
}

// The review loop sets older_apart when it keeps the older faults out of the fixes. A run with the old rules must not read the rule: its loop would lose the finding that the review leaves out of the output open.
func TestReviewPrompt_TellsAnOlderFaultApartOnlyWhenTheLoopFilesIt(t *testing.T) {
	t.Parallel()

	const rule = "An older fault is no work for this item."

	data := promptData(facts())
	before := fillPrompt(t, "review", data)
	assert.NotContains(t, before, rule)
	assert.Contains(t, before, "`state` (`open`, `fixed` or `wontfix`) and `reason`")

	data["older_apart"] = true
	text := fillPrompt(t, "review", data)
	assert.Contains(t, text, rule)
	assert.Contains(t, text, "the base has the fault too, this change does not make it worse, and this change does not need the repair to be correct")
	assert.Contains(t, text, "Leave it out of `open`, of `mechanism` and of `dependency`.")
	assert.Contains(t, text, "`state` (`open`, `fixed`, `wontfix` or `older`) and `reason`")
}

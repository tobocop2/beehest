package remediation_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	design     = "design"
	settle     = "settle"
	syncReview = "sync_review"
)

// proofRules lists the rules on what counts as proof, each with the prompts of the agents that give it.
func proofRules() []rule {
	work := []string{implement, fix, review}
	writers := []string{implement, fix, review, settle}

	return []rule{
		{"arm_rules", "A mutation arm says how many tests ran. A build failure, a panic or 0 tests makes the arm VOID, not red.", work},
		{"arm_rules", "Name the head that each arm ran on, and run each arm again at each new head. Change one site at a time.", work},
		{"public_text_rules", "A reproducer goes into a public text only after it ran at the commit that the text names. Quote its output, and show a control row that changes.", writers},
		{"public_text_rules", "A public text holds no text of a private document.", append(writers, plan, design)},
		{"public_text_rules", "No public name or text carries a private name. A branch, a commit, a pull request, a comment, an issue, a test and a file name hold no name of a customer, of a private round or of a private data set.", append(writers, plan, design)},
		{"base_red_rules", "A step that stops at its first failure hides the reds after it. Name in the report the parts that did not run, and do not call them green.", work},
		{"mark_rules", "`measured` or `by reading`. `measured` means that you ran it at this head.", []string{review, takeReview, syncReview}},
		{"context_rules", "`handoff_percent` percent of your context window", everyLane()},
		{"cache_rules", "Lanes share a compile cache, not a build directory or a target directory.", workLanes()},
	}
}

// generalRules lists the rules that keep one domain out of the product, each with the prompt of the agent that applies it.
func generalRules() []rule {
	return []rule{
		{"general_rules", "name two unrelated domains that the change serves, with one acceptance row for each", []string{plan}},
		{"general_rules", "say at the top of the plan that the implement lane writes the output `hold`", []string{plan}},
		{"general_rules", "Name two unrelated domains that the mechanism serves, with one acceptance row for each", []string{design}},
		{"general_rules", "A test or a document that only uses one domain as its example is not such a hunk", []string{review, takeReview}},
		{"general_rules", "the key `answers`", []string{review}},
		{"general_rules", "A hunk that holds a value, a word list or a rule for one domain is a blocking finding", []string{review}},
		{"general_rules", "A hunk that holds a value, a word list or a rule for one domain is a `P1` finding", []string{takeReview}},
		{"general_rules", "`domain_ruling`", []string{plan, review}},
	}
}

func TestPrompts_HoldTheProofRules(t *testing.T) {
	t.Parallel()

	texts := loadPrompts(t, implement, fix, plan, review, design, settle, takeReview, syncReview)

	assert.Positive(t, checkRules(t, texts, proofRules()))
}

func TestPrompts_HoldTheProductStaysGeneralRules(t *testing.T) {
	t.Parallel()

	texts := loadPrompts(t, plan, design, review, takeReview)

	assert.Positive(t, checkRules(t, texts, generalRules()))
}

func TestPrompts_NoneNamesAFixedContextNumber(t *testing.T) {
	t.Parallel()

	for name, text := range loadPrompts(t, everyLane()...) {
		assert.NotContains(t, text, "150000", name)
	}
}

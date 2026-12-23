package remediation_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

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

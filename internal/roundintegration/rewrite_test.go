package roundintegration_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRun_ALineOfAPersonInAGeneratedPartKeepsNoLineOfARevertedMember(t *testing.T) {
	t.Parallel()

	first := member(7, "12", "Closes #12")
	second := member(8, "13", "Closes #13")
	third := member(9, "14", "Closes #14")
	revert := member(10, "revert-8", "Reverts #8")
	body := rewritten(t, "", first, second, third)

	cases := map[string]struct {
		after, edit, stays string
	}{
		"a_line_between_two_lines":      {after: "- Closes #12\n", edit: "Check the next one.\n", stays: "Check the next one."},
		"a_remark_on_a_line":            {after: "- Closes #13", edit: " (only in part)"},
		"a_line_changed_to_refs":        {after: "- Closes #12\n", edit: "Note.\n- Refs #13\n", stays: "Note."},
		"a_note_inside_the_table":       {after: "|---|---|\n", edit: "These three go together.\n", stays: "These three go together."},
		"a_heading_of_a_person_follows": {after: "- Closes #14\n", edit: "\n## Mine\n\n- Closes #99\n", stays: "## Mine\n\n- Closes #99"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			edited := strings.Replace(body, tc.after, tc.after+tc.edit, 1)
			got := rewritten(t, edited, first, second, third, revert)

			assert.NotContains(t, got, "Closes #13", "the reverted member closes nothing")
			assert.NotContains(t, got, "Refs #13\n- Closes")
			assert.Equal(t, 1, strings.Count(got, "Closes #14"), "no line stands twice")
			assert.Equal(t, 1, strings.Count(got, "| #9 |"), "no row stands twice")
			assert.Contains(t, got, tc.stays)
			assert.Equal(t, got, rewritten(t, got, first, second, third, revert), "a second run writes nothing")
		})
	}
}

func TestRun_ARevertThatNamesAnotherRepositoryTakesNoMemberOut(t *testing.T) {
	t.Parallel()

	first := member(7, "12", "Closes #12")

	assert.Contains(t, rewritten(t, "", first, member(9, "revert-7", "Reverts other/repo#7")), "- Closes #12")
	assert.NotContains(t, rewritten(t, "", first, member(9, "revert-7", "Reverts Acme/Tools#7")), "- Closes #12")
}

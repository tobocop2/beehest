package remediation_test

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/workflow/workflowtest"
)

// loadedPatterns reads the `forbid_text` patterns of the batch_merge call of the remediation example once.
var loadedPatterns = sync.OnceValues(func() ([]string, error) {
	text, err := os.ReadFile("workflow.star")
	if err != nil {
		return nil, err
	}

	listed, err := workflowtest.CallsTo("workflow.star", text, "batch_merge")
	if err != nil {
		return nil, err
	}

	patterns, err := workflowtest.Constant("workflow.star", text, "ATTRIBUTION")
	if err != nil {
		return nil, err
	}

	if len(listed) != 2 {
		return nil, fmt.Errorf("the example has %d batch_merge calls, and the patterns are read from the two of the gate of a hand-off round and the landing", len(listed))
	}

	if !slices.Equal(workflowtest.Literals(listed[0].Args["forbid_text"]), workflowtest.Literals(listed[1].Args["forbid_text"])) {
		return nil, errors.New("the two batch_merge calls of the example forbid different text")
	}

	patterns = append(patterns, workflowtest.Literals(listed[1].Args["forbid_text"])...)

	return patterns, nil
})

func TestAttribution_TheExampleForbidsTheFourAttributionMarksAndAPhaseNumber(t *testing.T) {
	t.Parallel()

	patterns, err := loadedPatterns()

	require.NoError(t, err)
	assert.Equal(t,
		[]string{"(?i)noreply@anthropic", "(?i)laude-Session", "(?i)uthored-By: Claude", "(?i)Generated with \\[Claude", "(?i)\\bphase [0-9]+\\b"},
		patterns)
}

// Each call that writes public text passes the list of public_rules, which holds the names of vars.private_names.
func TestPublicRules_EveryForbidTextOfTheExampleHoldsThePrivateNames(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	calls, err := workflowtest.CallsTo("workflow.star", text, "item_create", "item_comment", "pr_comment", "pr_review", "pr_open", "pr_edit", "hold_item", "batch_merge", "hand_off", "hand_to_owner")
	require.NoError(t, err)
	require.NotEmpty(t, calls)

	for i, call := range calls {
		assert.Contains(t, call.Args, "forbid_text", "call %d in the order of the file", i+1)
	}

	given := regexp.MustCompile(`(?:forbid_text|forbidden) = (\w+)`).FindAllStringSubmatch(string(text), -1)
	require.GreaterOrEqual(t, len(given), len(calls))

	for _, one := range given {
		// `forbidden` holds the list of the hand-off, and `forbid_text` is the parameter that hand_to_owner passes on.
		// `body_rules` and `rules` hold the list of a text with a closing line. The assertions below tie both to public_rules.
		assert.Contains(t, []string{"public_rules", "body_rules", "rules", "forbidden", "forbid_text"}, one[1], one[0])
	}

	assert.Regexp(t, `(?s)\ndef body_rules\(project, base\):.{0,800}?\n    return public_rules\(project\) \+ `, string(text))

	for _, set := range regexp.MustCompile(`(?m)^ +rules = (.+)$`).FindAllStringSubmatch(string(text), -1) {
		// public_rules itself starts its list with ATTRIBUTION and holds the names of vars.private_names.
		assert.Regexp(t, `^(body_rules\(|ATTRIBUTION \+ .*private_names)`, set[1], set[0])
	}
}

// The pattern reads one space and digits. The forms that pass do so by choice, and the row S1-F-08 says that the ban reads no other form.
func TestAttribution_ThePhasePatternReadsOneSpaceAndDigitsAndNoOtherForm(t *testing.T) {
	t.Parallel()

	patterns, err := loadedPatterns()
	require.NoError(t, err)
	require.Len(t, patterns, 5)

	rule := regexp.MustCompile(patterns[4])

	for _, tc := range []struct {
		text    string
		refused bool
	}{
		{"It spins until Phase 2 of the plan.", true},
		{"as in phase 12.", true},
		{"Phase 3 retry loop", true},
		{"It spins until Phase 2.1 of the plan.", true},
		{"It spins at phase 2/5.", true},
		{"the log line Phase 2: build.", true},
		{"It spins since v1 phase 3.", true},
		{"It spins in the phase of the moon.", false},
		{"It spins 2 times.", false},
		{"It spins in Phase B.", false},
		{"It spins in Phase  2.", false},
		{"It spins in Phase-2.", false},
		{"It spins in Phase #2.", false},
		{"It spins in Phase II.", false},
		{"It spins in Biphase 2.", false},
		{"It spins in phase two.", false},
	} {
		assert.Equal(t, tc.refused, rule.MatchString(tc.text), tc.text)
	}
}

func TestExample_ClosingKeywordsMatchTheGrammarOfTheMerge(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	patterns, err := workflowtest.Constant("workflow.star", text, "CLOSING_KEYWORDS")
	require.NoError(t, err)
	require.Len(t, patterns, 1)

	rule := regexp.MustCompile(patterns[0])
	words := []string{"close", "Closes", "CLOSED", "fix", "fixes", "Fixed", "resolve", "resolves", "resolved", "closing", "unfixed", "prefix", "address", "fixes:", "Fixes:"}
	refs := []string{"#12", "o/r#12", "o.x/r-y_z#7", "https://github.com/o/r/issues/12", "http://github.com/o/r/issues/3", "#", "12", "other#1", "o/r/s#4", "https://example.com/o/r/issues/1"}
	joins := []string{" ", "  ", "\t", ": ", "", "-"}
	frames := []string{"%s", "see %s now", "(%s)", "x%s", "Part of #3. %s", "and %s, %s"}

	checked := 0

	for _, word := range words {
		for _, join := range joins {
			for _, ref := range refs {
				for _, frame := range frames {
					line := strings.ReplaceAll(frame, "%s", word+join+ref)
					want := len(closing.References(line)) > 0

					assert.Equal(t, want, rule.MatchString(line), "%q", line)

					checked++
				}
			}
		}
	}

	assert.Greater(t, checked, 1000)
}

func TestExample_ARoundPrintsTheFlakyLinesOfItsBatchBeforeItReadsTheRejections(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	printed := strings.Index(string(text), "for line in out.flaky:\n        print(line)\n")
	rejected := strings.Index(string(text), "for rejected in out.rejected:")

	require.GreaterOrEqual(t, printed, 0, "the round prints each flaky line of the result of the batch")
	assert.Less(t, printed, rejected, "the flaky lines come before the rejections of the round")
}

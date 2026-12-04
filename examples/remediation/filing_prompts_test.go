package remediation_test

import (
	"bytes"
	"io/fs"
	"os"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"
)

// filingRule is one rule of the filing step that only a prompt holds. The row is the conformance row that the rule closes.
type filingRule struct {
	row     string
	phrase  string
	prompts []string
}

func filingRules() []filingRule {
	return []filingRule{
		{"S1-F-01", "in the issue template of the repository", []string{"settle"}},
		{"S1-F-01", "`found`: how the finding was found", []string{"settle"}},
		{"S1-F-05", "Severity is operator-first", []string{"settle"}},
		{"S1-F-05", "exactly one of `P0`, `P1`, `P2` or `P3`", []string{"settle"}},
		{"S1-F-01", "write each of these headings as a whole line of the `body`", []string{implement, fix}},
		{"S1-Q-27", "Do not assign the issue to anyone", []string{"settle"}},
		{"S1-F-08", "states the problem, the fix and the result", workLanes()},
		{"S1-F-08", "no `Phase N`", workLanes()},
		{"S1-F-18", "gets a changelog entry", workLanes()},
	}
}

func TestPrompts_HoldTheRulesOfTheFilingStepAndTheTextOfAChange(t *testing.T) {
	t.Parallel()

	folder := os.DirFS("prompts")

	for _, rule := range filingRules() {
		for _, name := range rule.prompts {
			raw, err := fs.ReadFile(folder, name+".md")
			require.NoError(t, err)

			if !strings.Contains(squash(string(raw)), rule.phrase) {
				t.Errorf("prompts/%s.md lost the phrase %q of the rule %s", name, rule.phrase, rule.row)
			}
		}
	}
}

// renderWithRound fills the prompt of a lane with the facts of the test and the given round block. A nil block leaves the key `round` out.
func renderWithRound(t *testing.T, name string, round map[string]any) string {
	t.Helper()

	raw, err := fs.ReadFile(os.DirFS("prompts"), name+".md")
	require.NoError(t, err)

	tmpl, err := template.New(name).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
	require.NoError(t, err)

	given := facts()
	if round != nil {
		vars, ok := given["vars"].(map[string]any)
		require.True(t, ok)

		vars["round"] = round
	}

	var out bytes.Buffer

	require.NoError(t, tmpl.Execute(&out, promptData(given)), name)

	return out.String()
}

func TestPrompts_TheImplementAndFixPromptsNameTheIssueHeadingsOfTheRound(t *testing.T) {
	t.Parallel()

	headings := []string{"## Problem", "## How this was found (link)", "## Solution"}
	list := make([]any, 0, len(headings))

	for _, heading := range headings {
		list = append(list, heading)
	}

	for _, name := range []string{implement, fix} {
		text := renderWithRound(t, name, map[string]any{"issue_headings": list})

		require.Contains(t, text, "The round sets `issue_headings`", name)

		for _, heading := range headings {
			require.Contains(t, text, "`"+heading+"`", "prompts/%s.md leaves out the heading %q that the check enforces", name, heading)
		}
	}
}

func TestPrompts_TheImplementAndFixPromptsSayNothingOfIssueHeadingsWhenTheRoundLeavesThemUnset(t *testing.T) {
	t.Parallel()

	for why, round := range map[string]map[string]any{
		"no round block": nil,
		"key left out":   {"base": "integration"},
		"an empty list":  {"issue_headings": []any{}},
	} {
		for _, name := range []string{implement, fix} {
			require.NotContains(t, renderWithRound(t, name, round), "issue_headings", "prompts/%s.md names the setting for %s", name, why)
		}
	}
}

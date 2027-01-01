package remediation_test

import (
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"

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
		{"S1-F-01", "The round sets `issue_headings`", []string{"settle"}},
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

	given := facts()
	if round != nil {
		vars, ok := given["vars"].(map[string]any)
		require.True(t, ok)

		vars["round"] = round
	}

	return fillPrompt(t, name, promptData(given))
}

// ownHeadings are the headings that the implement and fix prompts name in backticks in their own text. Any other heading in backticks comes from the round.
var ownHeadings = map[string]bool{
	"## Expected behavior": true, "## Before review": true, "## Claims": true, "## Hunks": true, "## Inputs": true, "## Siblings": true,
}

var headingInBackticks = regexp.MustCompile("`(## [^`\n]+)`")

// laneHeadings are the headings that the implement and fix prompts write at the start of a line in their own text, in order.
var laneHeadings = []string{
	"## Acceptance: the script decides, before the code and after it", "## When the item needs the owner", "## Before you write",
	"## Before you report: run the call-site arm on your OWN tests", "## Before review", "## Your context cap: a trigger, not a hard stop", "## The gate",
	"## Evidence rules that are not optional", "## Precedence and duplicates", "## Shell commands and background jobs", "## Compiled code",
	"## Merging two branches", "## Brief rules", "## Merge rules", "## Lane boundaries", "## Skills", "## Project rules", "## Facts of the project",
	"## Report",
	// The format of the lane report, in a fence.
	"## Claims", "## Hunks", "## Inputs", "## Siblings", "## Before review",
	"## Lane layout", "## The item",
}

// ownBareHeadings pins the bare headings of each prompt. A bare heading outside the pin is written into the prompt, so no round setting can own it.
var ownBareHeadings = map[string][]string{implement: laneHeadings, fix: laneHeadings}

var bareHeading = regexp.MustCompile(`(?m)^#{1,6} .+$`)

// bareHeadings returns, in order, each line of the text that is a heading.
func bareHeadings(text string) []string {
	return bareHeading.FindAllString(text, -1)
}

// roundHeadings returns, in order, the headings in backticks that the text names and that the prompt does not own.
func roundHeadings(text string) []string {
	var found []string

	for _, match := range headingInBackticks.FindAllStringSubmatch(text, -1) {
		if !ownHeadings[match[1]] {
			found = append(found, match[1])
		}
	}

	return found
}

// The lists are ones that no project owns, so a list written into the prompt cannot pass.
func TestPrompts_TheImplementAndFixPromptsNameTheIssueHeadingsOfTheRound(t *testing.T) {
	t.Parallel()

	for _, headings := range [][]string{
		{"## Alpha", "## Beta heading (x)"},
		{"## Gamma", "## Delta", "## Epsilon (link)"},
	} {
		list := make([]any, 0, len(headings))

		for _, heading := range headings {
			list = append(list, heading)
		}

		for _, name := range []string{implement, fix} {
			text := renderWithRound(t, name, map[string]any{"issue_headings": list})

			require.Contains(t, text, "The round sets `issue_headings`", name)
			require.Equal(t, headings, roundHeadings(text), "prompts/%s.md names headings other than the list of the round", name)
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
			text := renderWithRound(t, name, round)

			require.NotContains(t, text, "issue_headings", "prompts/%s.md names the setting for %s", name, why)
			require.Empty(t, roundHeadings(text), "prompts/%s.md names a heading for %s", name, why)
			require.NotContains(t, text, "twice.\n\n\n", "prompts/%s.md adds a blank line for %s", name, why)
			require.Equal(t, ownBareHeadings[name], bareHeadings(text), "prompts/%s.md holds a bare heading beyond its own for %s", name, why)
		}
	}
}

func TestPrompts_TheSettlePromptNamesTheIssueHeadingsOfTheRound(t *testing.T) {
	t.Parallel()

	for _, headings := range [][]string{
		{"## Alpha", "## Beta heading (x)"},
		{"## Gamma", "## Delta", "## Epsilon (link)"},
	} {
		list := make([]any, 0, len(headings))

		for _, heading := range headings {
			list = append(list, heading)
		}

		text := renderWithRound(t, "settle", map[string]any{"issue_headings": list})

		require.Contains(t, text, "The round sets `issue_headings`")
		require.Equal(t, headings, roundHeadings(text), "prompts/settle.md names headings other than the list of the round")
	}
}

func TestPrompts_TheSettlePromptSaysNothingOfIssueHeadingsWhenTheRoundLeavesThemUnset(t *testing.T) {
	t.Parallel()

	for why, round := range map[string]map[string]any{
		"no round block": nil,
		"key left out":   {"base": "integration"},
		"an empty list":  {"issue_headings": []any{}},
	} {
		text := renderWithRound(t, "settle", round)

		require.NotContains(t, text, "issue_headings", "prompts/settle.md names the setting for %s", why)
		require.Empty(t, roundHeadings(text), "prompts/settle.md names a heading for %s", why)
	}
}

func TestPrompts_TheImplementAndFixPromptsHoldNoBareHeadingBeyondTheirOwn(t *testing.T) {
	t.Parallel()

	list := []any{"## Alpha", "## Problem"}

	for _, name := range []string{implement, fix} {
		for _, round := range []map[string]any{nil, {"issue_headings": list}} {
			bare := bareHeadings(renderWithRound(t, name, round))

			require.Equal(t, ownBareHeadings[name], bare, "prompts/%s.md holds a bare heading beyond its own", name)

			for _, heading := range list {
				require.NotContains(t, bare, heading, "prompts/%s.md writes a heading of the round as a bare line", name)
			}
		}
	}
}

func TestPrompts_ABareHeadingOfTheRoundInAPromptIsFound(t *testing.T) {
	t.Parallel()

	text := "intro\n## Alpha\nA heading in `## Beta` backticks, an indented\n  ## Gamma line and a #hashtag stay out.\n###### Deep\n"

	require.Equal(t, []string{"## Alpha", "###### Deep"}, bareHeadings(text))
}

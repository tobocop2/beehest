package closing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/closing"
)

func TestReferences_ListsEachClosingKeywordAndIgnoresAPlainNumber(t *testing.T) {
	t.Parallel()

	text := "Fixes #12 and resolves other/repo#3.\nSee #99.\nCloses https://github.com/Owner/Repo/issues/7"

	assert.Equal(t, []string{"#12", "other/repo#3", "owner/repo#7"}, closing.References(text))
	assert.Empty(t, closing.References("Part of #5, no keyword."))
}

func TestReferences_AKeywordAtTheEndOfALineClosesTheIssueOnTheNextLine(t *testing.T) {
	t.Parallel()

	text := "add a\n\nCloses\n#12\nfixes:\n\towner/repo#3\nsee #4"

	assert.Equal(t, []string{"#12", "owner/repo#3"}, closing.References(text), "GitHub reads a line break after the keyword as a space")
}

func TestReferences_AllNineKeywordsInAnyCaseAndAnOptionalColonCount(t *testing.T) {
	t.Parallel()

	text := "close #1 Closes #2 CLOSED #3 fix #4 Fixes: #5 fixed #6 resolve #7 RESOLVES #8 Resolved: #9 unfixed #10"

	assert.Equal(t, []string{"#1", "#2", "#3", "#4", "#5", "#6", "#7", "#8", "#9"}, closing.References(text))
}

func TestLines_ReadsOnlyTheLinesThatStartWithAKeywordOrAWordOfMention(t *testing.T) {
	t.Parallel()

	body := "Closes #1 and fixes #2\r\n- fixes: owner/repo#3\n  * Resolves https://github.com/Owner/Repo/issues/4\n" +
		"Refs #5, #6\n+ Addresses: other/repo#7\nPart of #8\n" +
		"This does not close #9.\nSee refs #10.\n<!-- Closes #11\nRefs #12 -->\n```\nCloses #13\n```\nRefs no issue\n"

	closed, mentioned := closing.Lines(body)

	assert.Equal(t, []string{"#1", "#2", "owner/repo#3", "owner/repo#4"}, closed)
	assert.Equal(t, []string{"#5", "#6", "other/repo#7", "#8"}, mentioned)

	closed, mentioned = closing.Lines("")

	assert.Empty(t, closed)
	assert.Empty(t, mentioned)
}

func TestLines_ReadsNoKeywordInACommentOrAFencedBlock(t *testing.T) {
	t.Parallel()

	for name, hidden := range map[string]string{
		"an indented fence":                         "- an example:\n  ```\n  Closes #9\n  ```",
		"a fence of tildes":                         "~~~\nCloses #9\n~~~",
		"a fence with no end":                       "```text\nCloses #9",
		"a tilde fence with no end":                 "~~~\nCloses #9",
		"a comment with no end":                     "  <!-- a note\nCloses #9",
		"a longer fence that holds a shorter one":   "````markdown\n```\nCloses #9\n```\n````",
		"a fence that a longer one ends":            "```\nCloses #9\n````",
		"a fence in a list item":                    "- ```\n  Closes #9\n  ```",
		"a fence in a numbered item":                "1. ```\n   Closes #9\n   ```",
		"an indented block in a list item":          "- a step:\n\n      Closes #9",
		"an indented block after a list":            "- a step\n\ntext\n\n    Closes #9",
		"an indented block after a heading":         "- a step\n## Example\n\n    Closes #9",
		"an indented code block":                    "\n    Closes #9\n\n    Closes #10",
		"an indented code block with a tab":         "\n\tCloses #9",
		"a comment over lines after text":           "a note <!--\nCloses #9\n-->",
		"a quote block":                             "\n> Closes #9",
		"a line of a quote block":                   "\n> a note\nCloses #9",
		"a code span over lines":                    "\na `code\nCloses #9\n` span",
		"a heading":                                 "\n## Closes #9",
		"a mark that starts no list item":           "+Closes #9",
		"an indented line directly under a heading": "\n## Example\n    Closes #9",
		"a fence with CRLF ends":                    "\r\n```\r\nCloses #9\r\n```\r\n",
		"a comment with no end and CRLF ends":       "\r\n<!-- a note\r\nCloses #9",
	} {
		closed, _ := closing.Lines("Closes #1\n" + hidden)

		assert.Equal(t, []string{"#1"}, closed, name)
	}

	closed, _ := closing.Lines("  <!-- a note -->\nthe `<!--` mark stays text\n~~~\n```\n~~~\nCloses #2")

	assert.Equal(t, []string{"#2"}, closed, "a comment that ends, a mark in a line and a block of the other fence hide nothing after them")

	for name, shown := range map[string]string{
		"an indented line that goes on a paragraph": "text\n    Closes #2",
		"after a block with a longer fence":         "````\n```\n````\nCloses #2",
		"after an indented block":                   "\n    code\n\nCloses #2",
		"after a fence in a comment":                "<!--\n```\n-->\nCloses #2",
		"after a code span of three marks":          "```x``` is the mark\nCloses #2",
		"after a fence in a numbered item":          "1. ```\n   make\n   ```\n\nCloses #2",
		"a nested list item":                        "- Changes:\n\n    - Closes #2",
		"a numbered list item":                      "1. Closes #2",
		"a fold after an empty line":                "<details>\n<summary>more</summary>\n\nCloses #2\n\n</details>",
		"a later line of a paragraph":               "Some text\nthat goes on.\nCloses #2",
		"a list item with CRLF ends":                "- Changes:\r\n\r\n    - Closes #2\r\n",
		"after a quote block":                       "> a note\n\nCloses #2",
		"after a comment in a line":                 "a <!-- note --> b\nCloses #2",
		"after a comment mark with no end in text":  "a note <!--\nCloses #2",
	} {
		closed, _ = closing.Lines(shown)

		assert.Equal(t, []string{"#2"}, closed, name)
	}
}

func TestLines_ParsesNoBodyAboveTheLimitOfAForge(t *testing.T) {
	t.Parallel()

	const limit, line = 65536, "\n\nCloses #5"

	// The padding has two bytes for each character, so the limit is one of characters.
	longest := strings.Repeat("é", limit-len(line)) + line

	closed, mentioned := closing.Lines(longest)

	assert.Equal(t, []string{"#5"}, closed)
	assert.Empty(t, mentioned)

	closed, mentioned = closing.Lines("é" + longest)

	assert.Empty(t, closed)
	assert.Equal(t, []string{"#5"}, mentioned, "an issue of a long body is not lost")

	// Many list marks on one line take the parser minutes at this length, and a body that is not parsed takes milliseconds.
	start := time.Now()
	closed, mentioned = closing.Lines(strings.Repeat("- ", 1<<18) + "x" + line)

	assert.Less(t, time.Since(start), 20*time.Second)
	assert.Empty(t, closed)
	assert.Equal(t, []string{"#5"}, mentioned)
}

func TestQuote_PutsEachKeywordWithItsIssueInACodeSpan(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "add a, `closes #1` and `Fixes: owner/repo#2`, see #3", closing.Quote("add a, closes #1 and Fixes: owner/repo#2, see #3"))
	assert.Equal(t, "`Closes GH-5` and see x", closing.Quote("Closes GH-5 and see `x`"), "a forge reads GH-5 as an issue, and a title with a keyword loses its code spans")
	assert.Equal(t, "use `closes #5` here", closing.Quote("use `closes #5` here"), "a code span of the title stays one code span")
	assert.Equal(t, "`closes #5` in the read", closing.Quote("`closes` #5 in the read"))
	assert.Equal(t, "keep `a` as it is", closing.Quote("keep `a` as it is"))
}

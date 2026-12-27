package closing_test

import (
	"testing"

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
		"an indented fence":                       "- an example:\n  ```\n  Closes #9\n  ```",
		"a fence of tildes":                       "~~~\nCloses #9\n~~~",
		"a fence with no end":                     "```text\nCloses #9",
		"a tilde fence with no end":               "~~~\nCloses #9",
		"a comment with no end":                   "  <!-- a note\nCloses #9",
		"a longer fence that holds a shorter one": "````markdown\n```\nCloses #9\n```\n````",
		"a fence that a longer one ends":          "```\nCloses #9\n````",
		"a fence in a list item":                  "- ```\n  Closes #9\n  ```",
		"an indented code block":                  "\n    Closes #9\n\n    Closes #10",
		"an indented code block with a tab":       "\n\tCloses #9",
		"a comment over lines after text":         "a note <!--\nCloses #9\n-->",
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
	} {
		closed, _ = closing.Lines(shown)

		assert.Equal(t, []string{"#2"}, closed, name)
	}
}

func TestQuote_PutsEachKeywordWithItsIssueInACodeSpan(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "add a, `closes #1` and `Fixes: owner/repo#2`, see #3", closing.Quote("add a, closes #1 and Fixes: owner/repo#2, see #3"))
	assert.Equal(t, "`Closes GH-5` and see x", closing.Quote("Closes GH-5 and see `x`"), "a forge reads GH-5 as an issue, and a title with a keyword loses its code spans")
	assert.Equal(t, "use `closes #5` here", closing.Quote("use `closes #5` here"), "a code span of the title stays one code span")
	assert.Equal(t, "`closes #5` in the read", closing.Quote("`closes` #5 in the read"))
	assert.Equal(t, "keep `a` as it is", closing.Quote("keep `a` as it is"))
}

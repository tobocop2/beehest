// Package closing reads the closing keywords of GitHub in a text.
package closing

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// keyword finds a closing keyword of GitHub in a text and the issue it names, as "#N", "owner/repo#N" or an issue URL.
// The keywords are the nine that GitHub documents, in any case, with an optional colon:
// https://docs.github.com/en/issues/tracking-your-work-with-issues/using-issues/linking-a-pull-request-to-an-issue
// A plain "#N" with no keyword closes nothing, so it does not match.
var keyword = regexp.MustCompile(`(?i)\b(?:close|closes|closed|fix|fixes|fixed|resolve|resolves|resolved):?\s+((?:[a-z0-9_.-]+/[a-z0-9_.-]+)?#\d+|https?://github\.com/[a-z0-9_.-]+/[a-z0-9_.-]+/issues/\d+)`)

// References lists the issues that a text closes with a closing keyword, each as "#N" or "owner/repo#N", in the order of the text.
func References(text string) []string {
	var refs []string

	for _, found := range keyword.FindAllStringSubmatch(text, -1) {
		refs = append(refs, issueRef(found[1]))
	}

	return refs
}

// shownLines returns the source lines of each paragraph and list item of a CommonMark text, with each code span and each HTML comment or tag in them
// blanked. A code block, an HTML block, a quote block and a heading give no line.
func shownLines(body string) []string {
	source := []byte(body)
	shown := bytes.Clone(source)

	var lines []string

	for _, block := range shownBlocks(goldmark.DefaultParser().Parse(text.NewReader(source)), shown) {
		for i := range block.Lines().Len() {
			at := block.Lines().At(i)
			lines = append(lines, string(shown[at.Start:at.Stop]))
		}
	}

	return lines
}

// shownBlocks returns the paragraphs and list items at and under node, and blanks in shown each code span and each HTML comment or tag there.
func shownBlocks(node ast.Node, shown []byte) []ast.Node {
	if _, quote := node.(*ast.Blockquote); quote {
		return nil
	}

	var blocks []ast.Node

	switch node.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		blocks = append(blocks, node)
	default:
		blankHidden(node, shown)
	}

	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		blocks = append(blocks, shownBlocks(child, shown)...)
	}

	return blocks
}

// blankHidden blanks in shown the bytes of node when it is the text of a code span, or an HTML comment or tag.
func blankHidden(node ast.Node, shown []byte) {
	switch node := node.(type) {
	case *ast.Text:
		if _, code := node.Parent().(*ast.CodeSpan); code {
			blank(shown, node.Segment)
		}
	case *ast.RawHTML:
		for i := range node.Segments.Len() {
			blank(shown, node.Segments.At(i))
		}
	}
}

func blank(shown []byte, at text.Segment) {
	copy(shown[at.Start:at.Stop], bytes.Repeat([]byte(" "), at.Len()))
}

// mention finds a line that names an issue and closes nothing, and named each issue of such a line.
var (
	mention = regexp.MustCompile(`(?i)^(?:refs|addresses|part of):?\s`)
	named   = regexp.MustCompile(`(?i)(?:[a-z0-9_.-]+/[a-z0-9_.-]+)?#\d+`)
)

// bodyLimit is the most characters that GitHub takes in a body. The time of the parser grows with the square of the length for some texts, and the
// author of a member writes its body, so a longer body is not parsed.
const bodyLimit = 65536

// Lines reads the closing lines of a body, which are the lines of a paragraph or a list item that start with a keyword. closed lists the issues of
// those lines, and mentioned the issues of the lines that start with Refs, Addresses or Part of. A keyword later in a line gives nothing,
// so a sentence such as "this does not close #5" closes nothing. A body above bodyLimit closes nothing: mentioned lists the issues that a
// keyword in it names.
func Lines(body string) (closed, mentioned []string) {
	if utf8.RuneCountInString(body) > bodyLimit {
		return nil, References(body)
	}

	for _, line := range shownLines(body) {
		line = strings.TrimSpace(line)

		if at := keyword.FindStringIndex(line); at != nil && at[0] == 0 {
			closed = append(closed, References(line)...)
		} else if mention.MatchString(line) {
			mentioned = append(mentioned, named.FindAllString(line, -1)...)
		}
	}

	return closed, mentioned
}

// shortKeyword is keyword with the form GH-N of an issue, which a forge also reads.
var shortKeyword = regexp.MustCompile(strings.Replace(keyword.String(), `|https?://`, `|gh-\d+|https?://`, 1))

// Quote returns the text with each closing keyword and its issue in a code span, where a forge reads no keyword. A text with such a keyword loses
// its own code spans, because a span in a span shows the keyword again.
func Quote(text string) string {
	plain := strings.ReplaceAll(text, "`", "")
	if !shortKeyword.MatchString(plain) {
		return text
	}

	return shortKeyword.ReplaceAllString(plain, "`$0`")
}

// issueRef writes an issue URL as "owner/repo#N" and returns any other reference unchanged.
func issueRef(found string) string {
	path, ok := strings.CutPrefix(strings.ToLower(found), "https://github.com/")
	if !ok {
		path, ok = strings.CutPrefix(strings.ToLower(found), "http://github.com/")
	}

	if !ok {
		return found
	}

	repo, number, _ := strings.Cut(path, "/issues/")

	return repo + "#" + number
}

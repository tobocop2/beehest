// Package closing reads the closing keywords of GitHub in a text.
package closing

import (
	"regexp"
	"strings"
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

// comment is an HTML comment. A comment with no end that starts its line runs to the end of the text.
var comment = regexp.MustCompile(`(?ms)^[ \t]*<!--.*?(?:-->|\z)|<!--.*?-->`)

// fenceStart finds the line that starts a fenced block, alone or as the first line of a list item. A line of three back quotes with a back quote
// after them is a code span and starts no block.
var fenceStart = regexp.MustCompile("^[ \t]*(?:[-*+] +)?(?:(```+)[^`]*|(~~~+).*)$")

// withoutCode returns the text with no fenced block and no indented code block, where a forge reads no keyword.
func withoutCode(text string) string {
	var shown strings.Builder

	scan := codeScan{blank: true}

	for line := range strings.Lines(text) {
		if scan.shows(line) {
			shown.WriteString(line)
		}
	}

	return shown.String()
}

// codeScan is the state of a read of a text, line by line: the mark of the open fence, or an empty text, whether a comment that starts its line is
// open, whether an indented block is open, and whether the line before is empty.
type codeScan struct {
	fence                      string
	inComment, indented, blank bool
}

// shows takes the line into the state and reports whether it stands outside each code block. A fence ends at a line of the same mark that is at
// least as long, and a block with no end runs to the end of the text. A fence in a comment that starts its line starts no block.
func (s *codeScan) shows(line string) bool {
	bare := strings.TrimSpace(line)

	switch {
	case s.fence != "":
		s.closeFence(bare)

		return false
	case s.inComment:
		s.inComment = !strings.Contains(line, "-->")
	case s.takeIndented(line), s.openFence(line):
		return false
	default:
		s.inComment = startsComment(bare)
	}

	s.blank = bare == ""
	s.indented = s.indented && s.blank

	return true
}

func (s *codeScan) closeFence(bare string) {
	if strings.HasPrefix(bare, s.fence) && strings.Trim(bare, s.fence[:1]) == "" {
		s.fence = ""
	}
}

// takeIndented reports whether the line belongs to an indented code block: it is indented, after an empty line or in such a block.
func (s *codeScan) takeIndented(line string) bool {
	if !s.blank && !s.indented || !indentedCode(line) {
		return false
	}

	s.indented = true

	return true
}

func (s *codeScan) openFence(line string) bool {
	found := fenceStart.FindStringSubmatch(strings.TrimRight(line, "\n"))
	if found == nil {
		return false
	}

	s.fence, s.blank, s.indented = found[1]+found[2], false, false

	return true
}

// indentedCode reports whether the line is indented as a line of an indented code block is.
func indentedCode(line string) bool {
	return strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
}

// startsComment reports whether the line starts a comment that it does not end.
func startsComment(bare string) bool {
	return strings.HasPrefix(bare, "<!--") && !strings.Contains(bare, "-->")
}

// mention finds a line that names an issue and closes nothing, and named each issue of such a line.
var (
	mention = regexp.MustCompile(`(?i)^(?:refs|addresses|part of):?\s`)
	named   = regexp.MustCompile(`(?i)(?:[a-z0-9_.-]+/[a-z0-9_.-]+)?#\d+`)
)

// Lines reads the closing lines of a body, which are the lines that start with a keyword, with or without a list mark. closed lists the issues of
// those lines, and mentioned the issues of the lines that start with Refs, Addresses or Part of. A keyword later in a line gives nothing,
// so a sentence such as "this does not close #5" closes nothing.
func Lines(body string) (closed, mentioned []string) {
	for line := range strings.Lines(comment.ReplaceAllString(withoutCode(strings.ReplaceAll(body, "\r\n", "\n")), "")) {
		line = strings.TrimLeft(strings.TrimSpace(line), "-*+ ")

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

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

// hidden is a part of a text that a forge reads no keyword in: an HTML comment or a fenced block. A block with no end runs to the end of the text,
// and so does a comment with no end that starts its line.
var hidden = regexp.MustCompile("(?ms)^[ \t]*<!--.*?(?:-->|\\z)|<!--.*?-->|^[ \t]*```.*?(?:^[ \t]*```|\\z)|^[ \t]*~~~.*?(?:^[ \t]*~~~|\\z)")

// mention finds a line that names an issue and closes nothing, and named each issue of such a line.
var (
	mention = regexp.MustCompile(`(?i)^(?:refs|addresses|part of):?\s`)
	named   = regexp.MustCompile(`(?i)(?:[a-z0-9_.-]+/[a-z0-9_.-]+)?#\d+`)
)

// Lines reads the closing lines of a body, which are the lines that start with a keyword, with or without a list mark. closed lists the issues of
// those lines, and mentioned the issues of the lines that start with Refs, Addresses or Part of. A keyword later in a line gives nothing,
// so a sentence such as "this does not close #5" closes nothing.
func Lines(body string) (closed, mentioned []string) {
	for line := range strings.Lines(hidden.ReplaceAllString(strings.ReplaceAll(body, "\r\n", "\n"), "")) {
		line = strings.TrimLeft(strings.TrimSpace(line), "-*+ ")

		if at := keyword.FindStringIndex(line); at != nil && at[0] == 0 {
			closed = append(closed, References(line)...)
		} else if mention.MatchString(line) {
			mentioned = append(mentioned, named.FindAllString(line, -1)...)
		}
	}

	return closed, mentioned
}

// Quote returns the text with each closing keyword and its issue in a code span, where a forge reads no keyword.
func Quote(text string) string { return keyword.ReplaceAllString(text, "`$0`") }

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

package roundintegration

import (
	"regexp"
	"slices"
	"strings"
)

// heading is a line that ends a generated part: the parts stand under headings, and so does a new topic of a person.
var heading = regexp.MustCompile(`^#{1,6} `)

// generated is one part of a body that Body writes: the line that starts it, and the lines that can follow it in the same part.
type generated struct {
	start, follows *regexp.Regexp
}

// generatedParts returns the parts of a body of Body.
func generatedParts() []generated {
	// A line of either word counts in either list, also with words of a person after the issue: it names an issue as a generated line does.
	issueLine := regexp.MustCompile(`^- (Closes|Refs) \S`)

	return []generated{
		{start: regexp.MustCompile(`^Round .+ collects the item pull requests merged into .+ when the round lands\.$`)},
		{start: regexp.MustCompile(`^` + regexp.QuoteMeta(noItems) + `$`)},
		{start: regexp.MustCompile(`^` + tableHeading + ` \(\d+ pull requests?\)$`), follows: regexp.MustCompile(`^(\| PR \| Change \||\|---\|---\||\| #\d+ \|.*)$`)},
		{start: regexp.MustCompile(`^` + syncHeading + ` \(\d+ pull requests?\)$`), follows: regexp.MustCompile(`^#\d+(, #\d+)*$`)},
		{start: regexp.MustCompile(`^` + closeHeading + `$`), follows: issueLine},
		{start: regexp.MustCompile(`^` + refsHeading + `$`), follows: issueLine},
	}
}

// rewrite returns old with its generated parts replaced by body, at the place of the first one. Every other line of old stays.
// A body with no generated part keeps all its text, and body follows it.
func rewrite(old, body string) string {
	before, after := personText(old)

	return joinText(strings.Join(before, "\n"), body, strings.Join(after, "\n"))
}

// personText returns the lines of old that no generated part holds: those before the first generated part, and those after it.
// A body with no generated part is all before.
func personText(old string) (before, after []string) {
	reader := partReader{parts: generatedParts()}

	for line := range strings.SplitSeq(strings.ReplaceAll(old, "\r\n", "\n"), "\n") {
		switch {
		case reader.holds(strings.TrimRight(line, " \t")):
		case reader.found:
			after = append(after, line)
		default:
			before = append(before, line)
		}
	}

	return before, after
}

// partReader reads the lines of a body in their order.
type partReader struct {
	parts []generated
	// follows matches the lines that can follow in the part that is open. It is nil outside a part.
	follows *regexp.Regexp
	// found says that a line started a generated part.
	found bool
}

// holds reports whether a generated part holds the line. A part runs to the next heading: a line of a person in it stays, and ends nothing.
func (r *partReader) holds(line string) bool {
	if start := slices.IndexFunc(r.parts, func(p generated) bool { return p.start.MatchString(line) }); start >= 0 {
		r.follows, r.found = r.parts[start].follows, true

		return true
	}

	if line == "" {
		return false
	}

	if r.follows != nil && r.follows.MatchString(line) {
		return true
	}

	if heading.MatchString(line) {
		r.follows = nil
	}

	return false
}

// joinText joins the texts that are not empty with one empty line between them, and ends the result with a new line.
func joinText(texts ...string) string {
	var kept []string

	for _, text := range texts {
		if trimmed := strings.Trim(text, "\n"); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}

	return strings.Join(kept, "\n\n") + "\n"
}

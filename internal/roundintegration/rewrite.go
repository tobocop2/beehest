package roundintegration

import (
	"regexp"
	"slices"
	"strings"
)

// generated is one part of a body that Body writes: the line that starts it, and the lines that can follow it in the same part.
type generated struct {
	start, follows *regexp.Regexp
}

// generatedParts returns the parts of a body of Body.
func generatedParts() []generated {
	none := regexp.MustCompile(`^$`)

	return []generated{
		{start: regexp.MustCompile(`^Round .+ collects the item pull requests merged into .+ when the round lands\.$`), follows: none},
		{start: regexp.MustCompile(`^` + regexp.QuoteMeta(noItems) + `$`), follows: none},
		{start: regexp.MustCompile(`^` + tableHeading + ` \(\d+ pull requests?\)$`), follows: regexp.MustCompile(`^(\| PR \| Change \||\|---\|---\||\| #\d+ \| .*\|)?$`)},
		{start: regexp.MustCompile(`^` + syncHeading + ` \(\d+ pull requests?\)$`), follows: regexp.MustCompile(`^(#\d+(, #\d+)*)?$`)},
		{start: regexp.MustCompile(`^` + closeHeading + `$`), follows: regexp.MustCompile(`^(- Closes \S+)?$`)},
		{start: regexp.MustCompile(`^` + refsHeading + `$`), follows: regexp.MustCompile(`^(- Refs \S+)?$`)},
	}
}

// rewrite returns old with its generated parts replaced by body, at the place of the first one. Every other line of old stays.
// A body with no generated part keeps all its text, and body follows it.
func rewrite(old, body string) string {
	parts := generatedParts()
	follows := regexp.MustCompile(`^$`)

	var before, after []string

	found := false

	for line := range strings.SplitSeq(strings.ReplaceAll(old, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimRight(line, " \t")

		switch start := slices.IndexFunc(parts, func(p generated) bool { return p.start.MatchString(trimmed) }); {
		case start >= 0:
			follows, found = parts[start].follows, true
		case trimmed != "" && follows.MatchString(trimmed):
		case !found:
			before = append(before, line)
		default:
			if trimmed != "" {
				follows = regexp.MustCompile(`^$`)
			}

			after = append(after, line)
		}
	}

	return joinText(strings.Join(before, "\n"), body, strings.Join(after, "\n"))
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

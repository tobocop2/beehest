package agent

import "strings"

// Frontmatter is the head of a skill file.
type Frontmatter struct {
	// Head is the text between the first line and the next line that starts with ---.
	Head string
	// Opened is true when the first line is ---, with or without spaces after it.
	Opened bool
	// Closed is true when a later line is ---, with or without spaces after it, and nothing else.
	Closed bool
}

// ReadFrontmatter returns the frontmatter of the text of a skill file. It is empty for a file whose first line is not ---.
func ReadFrontmatter(text string) Frontmatter {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")

	first, rest, _ := strings.Cut(text, "\n")
	if strings.TrimRight(first, " \t") != "---" {
		return Frontmatter{}
	}

	head, after, found := strings.Cut(rest, "\n---")
	last, _, _ := strings.Cut(after, "\n")

	return Frontmatter{Head: head, Opened: true, Closed: found && strings.TrimRight(last, " \t") == ""}
}

package roundintegration

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/model"
)

var revertLine = regexp.MustCompile(`(?mi)^Reverts (?:[a-z0-9_.-]+/[a-z0-9_.-]+)?#(\d+)\b`)

// standing returns the items that no later item reverts, in the order of items, which is the order of the pull request numbers.
// A revert that is itself reverted takes nothing out.
func standing(items []model.PullRequest) []model.PullRequest {
	reverted := map[string]bool{}

	var kept []model.PullRequest

	for _, pull := range slices.Backward(items) {
		if reverted[strconv.Itoa(pull.Number)] {
			continue
		}

		for _, found := range revertLine.FindAllStringSubmatch(pull.Body, -1) {
			reverted[found[1]] = true
		}

		kept = append(kept, pull)
	}

	slices.Reverse(kept)

	return kept
}

// issuesOf returns the issues that the items close with a closing line, and the other issues that they name: in a line that names them,
// or as the head branch of an item, whose id of digits is the number of its issue. An issue is in one list, once.
func issuesOf(items []model.PullRequest) (closes, refs []string) {
	var named []string

	for _, pull := range standing(items) {
		closed, mentioned := closing.Lines(pull.Body)
		closes = append(closes, closed...)

		if issue := issueOf(pull); issue != "" {
			named = append(named, "#"+issue)
		}

		named = append(named, mentioned...)
	}

	closes = once(closes, nil)

	return closes, once(named, closes)
}

// once returns the references in their order, each once, and none that is in without.
func once(refs, without []string) []string {
	var got []string

	for _, ref := range refs {
		if !slices.Contains(got, ref) && !slices.Contains(without, ref) {
			got = append(got, ref)
		}
	}

	return got
}

// issuesSection is the heading and one `- <word> <issue>` line for each issue, or an empty text when there is none.
func issuesSection(heading, word string, refs []string) string {
	if len(refs) == 0 {
		return ""
	}

	lines := make([]string, len(refs))
	for i, ref := range refs {
		lines[i] = "- " + word + " " + ref
	}

	return heading + "\n\n" + strings.Join(lines, "\n")
}

// issueOf returns the issue number that the head branch of the pull request names, or an empty text when the branch is not an item id of digits.
func issueOf(pull model.PullRequest) string {
	if pull.HeadRefName == nil || !digits.MatchString(*pull.HeadRefName) {
		return ""
	}

	return *pull.HeadRefName
}

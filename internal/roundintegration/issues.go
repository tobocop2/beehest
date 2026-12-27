package roundintegration

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/model"
)

var revertLine = regexp.MustCompile(`(?mi)^Reverts ([a-z0-9_.-]+/[a-z0-9_.-]+)?#(\d+)\b`)

// standing returns the items that no later item reverts, in the order of items, which is the order of the pull request numbers.
// A revert that is itself reverted takes nothing out, and neither does a revert that names a repository other than repo.
func standing(repo string, items []model.PullRequest) []model.PullRequest {
	reverted := map[string]bool{}

	var kept []model.PullRequest

	for _, pull := range slices.Backward(items) {
		if reverted[strconv.Itoa(pull.Number)] {
			continue
		}

		markReverted(reverted, repo, pull.Body)

		kept = append(kept, pull)
	}

	slices.Reverse(kept)

	return kept
}

// markReverted marks each pull request of the repository repo that the body reverts.
func markReverted(reverted map[string]bool, repo, body string) {
	for _, found := range revertLine.FindAllStringSubmatch(body, -1) {
		if found[1] == "" || strings.EqualFold(found[1], repo) {
			reverted[found[2]] = true
		}
	}
}

// issuesOf returns the issues that the items close with a closing line, and the other issues that they name: in a line that names them,
// or as the head branch of an item, whose id of digits is the number of its issue. An issue is in one list, once.
func issuesOf(repo string, items []model.PullRequest) (closes, refs []string) {
	var named []string

	for _, pull := range standing(repo, items) {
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

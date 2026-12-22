package merge

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// shaWidth is how many characters of a commit id a line of an author shows.
const shaWidth = 9

// noLogin stands for a commit author with no linked account, and for a missing address.
const noLogin = "?"

// attribution refuses a line of the body, a commit headline or a commit body that matches a pattern of the request. It names each line by its number
// and the pattern by its position, and never quotes either. A line number counts from the first line of the body, then the commit bodies, then the headlines.
// With no pattern, nothing is forbidden.
func (a *attempt) attribution() *refusal {
	hits := forbiddenLines(a.view, a.req.ForbidText)
	if len(hits) == 0 {
		return nil
	}

	return refuse(append([]string{fmt.Sprintf("REFUSE: forbidden text on #%d. Offending lines:", a.req.PR)}, hits...)...)
}

func forbiddenLines(view model.PullRequest, forbidden []*regexp.Regexp) []string {
	var bodies, headlines []string

	for _, commit := range view.Commits {
		bodies = append(bodies, commit.MessageBody)
		headlines = append(headlines, commit.MessageHeadline)
	}

	whole := view.Body + "\n" + strings.Join(append(bodies, headlines...), "\n") + "\n"

	var hits []string

	for number, line := range strings.Split(whole, "\n")[:strings.Count(whole, "\n")] {
		if i := matchingRule(forbidden, line); i >= 0 {
			hits = append(hits, fmt.Sprintf("  line %d matches %s", number+1, patternWord(i)))
		}
	}

	return hits
}

// authors refuses a commit with no linked account. Its address is never ours, because the own-work guard refuses that first,
// so the commit may still be ours under a wrong address.
func (a *attempt) authors() *refusal {
	if len(a.view.Commits) == 0 {
		return refuse("REFUSE: no commit authors to check; refusing to call that clean")
	}

	shas, authors := unlinkedCommits(a.view)
	if len(shas) == 0 {
		return nil
	}

	head := fmt.Sprintf("REFUSE: these commits have no linked account and carry an address other than %s (%d in all):", strings.Join(a.req.OwnEmails, ", "), len(shas))

	return refuse(append(append([]string{head}, shas...),
		"  They may be OUR commits under a wrong address. If they are, repair them.",
		"  If they are a third party's, link the address to the account, or merge by hand.")...).detailed(authors...)
}

// unlinkedCommits returns, for each commit whose first author has no login, the short id and a detail line `<sha9> <address> ?`.
func unlinkedCommits(view model.PullRequest) (shas, authors []string) {
	for i, commit := range view.Commits {
		email, login := firstAuthor(view, i)
		if login == "" {
			sha := model.FirstRunes(commit.Oid, shaWidth)
			shas = append(shas, "  "+sha)
			authors = append(authors, fmt.Sprintf("  %s %s %s", sha, orUnknown(email), noLogin))
		}
	}

	return shas, authors
}

// firstAuthor returns the address and the login of the first author of the commit at the index. Both are empty when the forge names no author.
func firstAuthor(view model.PullRequest, i int) (email, login string) {
	authors := view.Commits[i].Authors
	if len(authors) == 0 {
		return "", ""
	}

	return authors[0].Email, authors[0].Login
}

func orUnknown(value string) string {
	if value == "" {
		return noLogin
	}

	return value
}

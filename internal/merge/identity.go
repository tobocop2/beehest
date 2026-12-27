package merge

import (
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// identity refuses a pull request of ours with a commit whose first author or committer has an address that is not an owner address.
// A clone with a wrong address makes such a commit, and the account of that address then shows as the author. The forge itself may be the committer.
// Only the author of the pull request makes it ours here: a pull request of another account holds commits of that account.
func (a *attempt) identity() *refusal {
	if !IsOwn(a.view.Author.Login, a.ownLogins()) {
		return nil
	}

	shas, found := strayCommits(a.view, a.committers, ourNames(nil, a.req.OwnEmails, nil), a.req.WebCommitter)
	if len(shas) == 0 {
		return nil
	}

	head := fmt.Sprintf("REFUSE: these commits of ours carry an address other than %s:", strings.Join(a.req.OwnEmails, ", "))

	return refuse(append(append([]string{head}, shas...),
		"  Set the address with `git config --global user.email` in your home folder, write the commits again in a new clone of your own, then push and gate the new head.")...).detailed(found...)
}

// strayCommits returns the short id of each commit with an address that is not in own, and a detail line `<sha9> <role> <address>` for each such address.
// The forge lists the committers in the order of the commits. A commit with no committer in the list has an unknown address.
func strayCommits(view model.PullRequest, committers []model.Committer, own map[string]bool, web string) (shas, found []string) {
	for i, commit := range view.Commits {
		author, _ := firstAuthor(view, i)

		stray := strayRoles(author, committerAt(committers, i), own, web)
		if len(stray) == 0 {
			continue
		}

		sha := "  " + model.FirstRunes(commit.Oid, shaWidth)
		shas = append(shas, sha)

		for _, role := range stray {
			found = append(found, sha+" "+role)
		}
	}

	return shas, found
}

// committerAt returns the committer of the commit at the index, or the zero value when the list is shorter: a commit that arrives between the two reads of the forge has no committer in the list.
func committerAt(committers []model.Committer, i int) model.Committer {
	if i >= len(committers) {
		return model.Committer{}
	}

	return committers[i]
}

// strayRoles returns `<role> <address>` for the author and for the committer of a commit, when the address is not in own.
func strayRoles(author string, by model.Committer, own map[string]bool, web string) []string {
	var stray []string

	if ours(own, author) == "" {
		stray = append(stray, "author "+orUnknown(author))
	}

	if ours(own, by.Email) == "" && !byForge(by, web) {
		stray = append(stray, "committer "+orUnknown(by.Email))
	}

	return stray
}

// byForge says if the forge itself made the commit.
func byForge(by model.Committer, web string) bool {
	return web != "" && strings.EqualFold(by.Login, web)
}

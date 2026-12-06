package merge

import (
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// Route is the recorded event that gave an approval.
type Route string

// The two routes that count: the answer of a person to a wait, and a review that the forge shows on the head.
const (
	RouteAnswer Route = "answer"
	RouteReview Route = "review"
)

// Approval is the event that lifts the own-work rule: the route, the login that approved, and the head it approved.
type Approval struct {
	Route Route
	Login string
	Head  string
}

// FindApproval returns the first approval of the head that counts, or false. The answered logins come first, then each review.
// A review counts when it is APPROVED, names the head, and its reviewer is trusted by the forge. A login in excluded never counts.
func FindApproval(head string, answered []string, reviews []model.Review, excluded map[string]bool) (Approval, bool) {
	for _, login := range answered {
		if counts(login, excluded) {
			return Approval{Route: RouteAnswer, Login: login, Head: head}, true
		}
	}

	for _, review := range reviews {
		if review.State == model.ReviewApproved && review.CommitID == head && review.AuthorAssociation.Trusted() && counts(review.User.Login, excluded) {
			return Approval{Route: RouteReview, Login: review.User.Login, Head: head}, true
		}
	}

	return Approval{}, false
}

// counts is true for a login that is not empty and not excluded. Case does not count.
func counts(login string, excluded map[string]bool) bool {
	return login != "" && !excluded[strings.ToLower(login)]
}

// Excluded returns the names that may not approve, in lower case: the own names, the author of the pull request, and the authors and committers of its commits.
func Excluded(view model.PullRequest, committers []model.Committer, own []string) map[string]bool {
	names := append([]string{view.Author.Login}, own...)

	for _, commit := range view.Commits {
		for _, author := range commit.Authors {
			names = append(names, author.Login, author.Email)
		}
	}

	for _, committer := range committers {
		names = append(names, committer.Login, committer.Email)
	}

	return ourNames(names, nil, nil)
}

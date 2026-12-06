package merge_test

import (
	"strings"
	"testing"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// tableRoute is how the approval of one cell of the table reaches the merge: the logins that answered, the reviews, and a failing read of the reviews.
type tableRoute struct {
	answered   []string
	reviews    []model.Review
	committers []model.Committer
}

// tableRoutes are the routes of the table that the merge layer reads from its own request and its own forge. The routes that read the Forgejo reader are of the host layer.
func tableRoutes() map[string]tableRoute {
	stale := reviewBy("ann", model.AssociationMember)
	stale.CommitID = moved
	dismissed := reviewBy("ann", model.AssociationMember)
	dismissed.State = model.ReviewDismissed

	return map[string]tableRoute{
		"none":                     {},
		"agent_verdict":            {},
		"answer_ok":                {answered: []string{"ann"}},
		"answer_no_to":             {},
		"answer_unverified":        {},
		"answer_wrong_head":        {},
		"answer_timeout":           {},
		"answer_by_own_login":      {answered: []string{"ME"}},
		"answer_by_runner":         {answered: []string{"Bee-1"}},
		"answer_by_author":         {answered: []string{"DEV"}},
		"rv_owner_github":          {reviews: []model.Review{reviewBy("ann", model.AssociationOwner)}},
		"rv_member_github":         {reviews: []model.Review{reviewBy("ann", model.AssociationMember)}},
		"rv_collab_github":         {reviews: []model.Review{reviewBy("ann", model.AssociationCollaborator)}},
		"rv_contributor_github":    {reviews: []model.Review{reviewBy("eve", model.AssociationContributor)}},
		"rv_firsttimer_github":     {reviews: []model.Review{reviewBy("eve", model.AssociationFirstTimer)}},
		"rv_none_github":           {reviews: []model.Review{reviewBy("eve", model.AssociationNone)}},
		"rv_empty_github":          {reviews: []model.Review{reviewBy("eve", "")}},
		"rv_author":                {reviews: []model.Review{reviewBy("Dev", model.AssociationMember)}},
		"rv_committer":             {reviews: []model.Review{reviewBy("Web-Flow", model.AssociationMember)}, committers: []model.Committer{{Login: "web-flow"}}},
		"rv_own_login":             {reviews: []model.Review{reviewBy("ME", model.AssociationOwner)}},
		"rv_runner":                {reviews: []model.Review{reviewBy("bee-1", model.AssociationCollaborator)}},
		"rv_stale_head":            {reviews: []model.Review{stale}},
		"rv_dismissed":             {reviews: []model.Review{dismissed}},
	}
}

// tableOutcome names what the merge did in the words of the table.
func tableOutcome(result merge.Result, post *poster) string {
	text := strings.Join(result.Lines, "\n")

	switch {
	case result.Stop == merge.Done && len(post.found) == 1 && post.found[0].Head != "":
		return "merge+review_status_after_guards"
	case result.Stop == merge.Done:
		return "merge+no_review_status"
	case result.Stop == merge.OwnWork:
		return "refuse-OwnWork"
	case strings.Contains(text, "could not be read") || strings.Contains(text, "cannot be checked"):
		return "refuse-reviews-unreadable"
	}

	return "other:" + string(result.Reason) + ":" + text
}

// tableSkipped is true for the routes that the flow layer prints for own work: they read a wait record.
func tableSkipped(route string, own bool) bool {
	return own && strings.HasPrefix(route, "answer_")
}

func TestApprovalTable_TheGuardAndTheFinderOfTheMergeDecideEachCell(t *testing.T) {
	t.Parallel()

	for _, own := range []bool{true, false} {
		kind := "foreign"
		if own {
			kind = "own"
		}

		for route, one := range tableRoutes() {
			if tableSkipped(route, own) {
				continue
			}

			world := newWorld(t)
			if own {
				world = world.set(t, ownedPull())
			}

			world.reviews, world.committers = one.reviews, one.committers
			req, post := posting(world)
			req.Answered = one.answered

			result := world.run(req)

			t.Logf("ROW merge %s %s absent head=%s", kind, route, tableOutcome(result, post))
		}
	}
}

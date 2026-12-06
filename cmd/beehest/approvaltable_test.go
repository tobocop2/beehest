package main

import (
	"strings"
	"testing"

	"github.com/tobocop2/beehest/internal/model"
)

// tableLanding is how the approval of one cell reaches the sync landing: the logins that answered and the reviews on the forge.
type tableLanding struct {
	answers []string
	reviews []model.Review
}

// tableLandings are the routes of the table that the sync landing reads. The Forgejo routes are of the package of the Forgejo reader.
func tableLandings() map[string]tableLanding {
	stale := approvedBy("ann", model.AssociationMember)
	stale.CommitID = strings.Repeat("e", 40)
	dismissed := approvedBy("ann", model.AssociationMember)
	dismissed.State = model.ReviewDismissed

	return map[string]tableLanding{
		"none": {}, "agent_verdict": {}, "answer_no_to": {}, "answer_unverified": {}, "answer_wrong_head": {}, "answer_timeout": {},
		"answer_ok":             {answers: []string{"ann"}},
		"answer_by_own_login":   {answers: []string{"WRITER"}},
		"answer_by_runner":      {answers: []string{"Bee-1"}},
		"answer_by_author":      {answers: []string{"DEV"}},
		"rv_owner_github":       {reviews: []model.Review{approvedBy("ann", model.AssociationOwner)}},
		"rv_member_github":      {reviews: []model.Review{approvedBy("ann", model.AssociationMember)}},
		"rv_collab_github":      {reviews: []model.Review{approvedBy("ann", model.AssociationCollaborator)}},
		"rv_contributor_github": {reviews: []model.Review{approvedBy("eve", model.AssociationContributor)}},
		"rv_firsttimer_github":  {reviews: []model.Review{approvedBy("eve", model.AssociationFirstTimer)}},
		"rv_none_github":        {reviews: []model.Review{approvedBy("eve", model.AssociationNone)}},
		"rv_empty_github":       {reviews: []model.Review{approvedBy("eve", "")}},
		"rv_author":             {reviews: []model.Review{approvedBy("Dev", model.AssociationMember)}},
		"rv_committer":          {reviews: []model.Review{approvedBy("Web-Flow", model.AssociationMember)}},
		"rv_own_login":          {reviews: []model.Review{approvedBy("Writer", model.AssociationOwner)}},
		"rv_runner":             {reviews: []model.Review{approvedBy("bee-1", model.AssociationCollaborator)}},
		"rv_stale_head":         {reviews: []model.Review{stale}},
		"rv_dismissed":          {reviews: []model.Review{dismissed}},
	}
}

func TestApprovalTable_TheSyncLandingResolvesTheApprovalOfEachCellAtPostTime(t *testing.T) {
	t.Parallel()

	for route, one := range tableLandings() {
		f := &postedForge{reviews: one.reviews, committers: []model.Committer{{Login: "web-flow"}}}
		f.view.Author = model.Account{Login: "dev"}

		_, err := landingOver(f, one.answers).Post(t.Context())

		head := "gate_status_only"
		if err != nil {
			head = "landing-error"
		}

		for _, line := range f.posted {
			if strings.HasPrefix(line, "beehest/review success "+gated) {
				head = "gate+review_status_after_guards"
			}
		}

		t.Logf("ROW sync own %s absent head=%s", route, head)
	}
}

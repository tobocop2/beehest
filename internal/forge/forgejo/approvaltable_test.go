package forgejo

import (
	"net/http"
	"testing"

	"github.com/tobocop2/beehest/internal/merge"
)

// tableStanding is how the fake instance knows the reviewer of a Forgejo route: an owner, an organisation member, a collaborator, or nobody.
var tableStanding = map[string]string{
	"rv_owner_forgejo": "Owner", "rv_member_forgejo": "mem", "rv_collab_forgejo": "col", "rv_stranger_forgejo": "nobody", "rv_unreadable_forgejo": "boom",
}

// tableHead names the outcome of a cell of the kind in the words of the table, from the real reader and the finder of the merge.
func tableHead(kind string, found bool, err error) string {
	switch {
	case err != nil && kind == "sync":
		return "landing-error-reviews-unreadable"
	case err != nil:
		return "refuse-reviews-unreadable"
	case found && kind == "sync":
		return "gate+review_status_after_guards"
	case found:
		return "merge+review_status_after_guards"
	case kind == "sync":
		return "gate_status_only"
	}

	return "refuse-OwnWork"
}

func TestApprovalTable_TheForgejoReaderGivesTheFinderTheStandingOfEachReviewer(t *testing.T) {
	t.Parallel()

	for route, login := range tableStanding {
		_, f := serve(t, map[string]http.HandlerFunc{
			"GET " + apiRoot + "pulls/5/reviews":    jsonOf([]obj{review(1, login, "APPROVED", "2026-01-01T00:00:00Z")}),
			"GET /api/v1/orgs/owner/members/mem":    answer(http.StatusNoContent, ``),
			"GET " + apiRoot + "collaborators/col":  answer(http.StatusNoContent, ``),
			"GET /api/v1/orgs/owner/members/boom":   answer(http.StatusInternalServerError, `{}`),
			"GET " + apiRoot + "collaborators/boom": answer(http.StatusInternalServerError, `{}`),
		})

		reviews, err := f.Reviews(t.Context(), 5)
		_, found := merge.FindApproval(testTip, nil, reviews, map[string]bool{})

		for _, cell := range []struct{ kind, own string }{{"merge", "own"}, {"merge", "foreign"}, {"sync", "own"}} {
			head := tableHead(cell.kind, found, err)
			if head == "refuse-OwnWork" && cell.own == "foreign" {
				head = "merge+no_review_status"
			}

			t.Logf("ROW %s %s %s absent head=%s", cell.kind, cell.own, route, head)
		}
	}
}

package forgejo

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestReviews_TheAssociationOfEachKindOfReviewerIsTheOneTheMergeTrusts(t *testing.T) {
	t.Parallel()

	for login, want := range map[string]model.Association{
		"Owner": model.AssociationOwner, "mem": model.AssociationMember, "col": model.AssociationCollaborator, "nobody": model.AssociationNone,
	} {
		_, f := serve(t, map[string]http.HandlerFunc{
			"GET " + apiRoot + "pulls/5/reviews":   jsonOf([]obj{review(1, login, "APPROVED", "2026-01-01T00:00:00Z")}),
			"GET /api/v1/orgs/owner/members/mem":   answer(http.StatusNoContent, ``),
			"GET " + apiRoot + "collaborators/col": answer(http.StatusNoContent, ``),
		})

		got, err := f.Reviews(t.Context(), 5)

		require.NoError(t, err, login)
		require.Len(t, got, 1, login)
		assert.Equal(t, want, got[0].AuthorAssociation, login)
		assert.Equal(t, want == model.AssociationNone, !got[0].AuthorAssociation.Trusted(), login)
	}
}

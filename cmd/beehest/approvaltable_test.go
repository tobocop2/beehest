package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge/forgejo"
	"github.com/tobocop2/beehest/internal/merge"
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

// forgejoRoutes are the routes of the Forgejo cells: the standing of the reviewer is read from the instance, as the engine reads it.
var forgejoRoutes = map[string]string{
	"rv_owner_forgejo": "Owner", "rv_member_forgejo": "mem", "rv_collab_forgejo": "col", "rv_stranger_forgejo": "nobody", "rv_unreadable_forgejo": "boom",
}

// forgejoReviews reads the reviews of the login through the real Forgejo reader over a test instance.
func forgejoReviews(t *testing.T, login string) ([]model.Review, error) {
	t.Helper()

	reply := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, err := io.WriteString(w, body)
			assert.NoError(t, err)
		}
	}

	list := `[{"id":1,"user":{"login":"` + login + `"},"body":"b","state":"APPROVED","submitted_at":"2026-01-01T00:00:00Z","commit_id":"` + gated + `"}]`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/owner/name/pulls/5/reviews", reply(http.StatusOK, list))
	mux.HandleFunc("GET /api/v1/orgs/owner/members/mem", reply(http.StatusNoContent, ``))
	mux.HandleFunc("GET /api/v1/repos/owner/name/collaborators/col", reply(http.StatusNoContent, ``))
	mux.HandleFunc("GET /api/v1/orgs/owner/members/boom", reply(http.StatusInternalServerError, `{}`))
	mux.HandleFunc("GET /api/v1/repos/owner/name/collaborators/boom", reply(http.StatusInternalServerError, `{}`))

	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)

	reader, err := forgejo.New(server.URL, "owner/name", "token", server.Client())
	require.NoError(t, err)

	return reader.Reviews(t.Context(), number)
}

// mergeHead names what the merge did in the words of the table, from the writes of the fake forge.
func mergeHead(result merge.Result, f *shipForge) string {
	posted := false

	for _, line := range f.writes {
		posted = posted || strings.HasPrefix(line, "PostStatus beehest/review success")
	}

	switch {
	case result.Stop == merge.Done && posted:
		return "merge+review_status_after_guards"
	case result.Stop == merge.Done:
		return "merge+no_review_status"
	case result.Stop == merge.OwnWork:
		return "refuse-OwnWork"
	case strings.Contains(strings.Join(result.Lines, "\n"), "could not be read"):
		return "refuse-reviews-unreadable"
	}

	return "other:" + strings.Join(result.Lines, ";")
}

func TestApprovalTable_TheForgejoReaderFeedsTheMergeAndTheLandingOfEachCell(t *testing.T) {
	t.Parallel()

	for route, login := range forgejoRoutes {
		reviews, readErr := forgejoReviews(t, login)

		for _, own := range []bool{true, false} {
			over, kind := map[string]any(nil), "foreign"
			if own {
				over, kind = map[string]any{"commits": []any{commit("me@x", "linked", "fix", "")}}, "own"
			}

			p, f, settings := statusMerge(t, true, over, nil)
			f.reviews, f.reviewsErr = reviews, readErr

			result, err := p.Merge(t.Context(), "p", "item", gated, settings)
			require.NoError(t, err)

			t.Logf("ROW merge %s %s absent head=%s", kind, route, mergeHead(result, f))
		}

		posted := &postedForge{reviews: reviews}
		posted.view.Author = model.Account{Login: "dev"}

		if readErr != nil {
			posted.failing = "Reviews"
		}

		reads := landingOver(posted, nil)
		_, err := reads.Post(t.Context())

		head := "gate_status_only"

		switch {
		case readErr != nil:
			require.Error(t, err)

			head = "landing-error-reviews-unreadable"
		case slices.Contains(posted.posted, "beehest/review success "+gated):
			head = "gate+review_status_after_guards"
		}

		t.Logf("ROW sync own %s absent head=%s", route, head)
	}
}

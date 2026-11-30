package forgejo

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestPostReview_SendsTheCommitIdAndTheEvent(t *testing.T) {
	t.Parallel()

	words := map[model.ReviewEvent]string{model.ReviewEventApprove: "APPROVED", model.ReviewEventRequestChanges: "REQUEST_CHANGES", model.ReviewEventComment: "COMMENT"}

	for event, word := range words {
		inst, f := serve(t, map[string]http.HandlerFunc{"POST " + apiRoot + "pulls/9/reviews": answer(http.StatusOK, `{}`)})

		require.NoError(t, f.PostReview(t.Context(), model.NewReview{PR: 9, SHA: testTip, Event: event, Body: "looks wrong"}), word)
		assert.JSONEq(t, `{"body":"looks wrong","commit_id":"`+testTip+`","event":"`+word+`"}`, inst.last(t).body, word)
	}
}

func TestPostReview_RefusesAShortCommitId(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, nil)

	for name, review := range map[string]model.NewReview{
		"a short commit id": {PR: 9, SHA: testTip[:7], Event: model.ReviewEventComment, Body: "b"},
		"an empty id":       {PR: 9, Event: model.ReviewEventComment, Body: "b"},
		"an unknown event":  {PR: 9, SHA: testTip, Event: "dismiss", Body: "b"},
	} {
		require.Error(t, f.PostReview(t.Context(), review), name)
	}

	assert.Empty(t, inst.requests(), "no request is sent for a review that is refused")
}

func TestPostReview_AFailedCallIsAnError(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	err := f.PostReview(t.Context(), model.NewReview{PR: 9, SHA: testTip, Event: model.ReviewEventComment, Body: "b"})
	require.ErrorContains(t, err, "cannot review pull request 9")
}

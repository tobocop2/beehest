package github_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestPostReview_SendsTheCommitIdAndTheEvent(t *testing.T) {
	t.Parallel()

	words := map[model.ReviewEvent]string{model.ReviewEventApprove: "APPROVE", model.ReviewEventRequestChanges: "REQUEST_CHANGES", model.ReviewEventComment: "COMMENT"}

	for event, word := range words {
		f, run := fixed(t, "")

		require.NoError(t, f.PostReview(context.Background(), model.NewReview{PR: 9, SHA: tip, Event: event, Body: "looks wrong"}), word)
		assert.Equal(t, [][]string{{"api", "-X", "POST", "repos/" + repo + "/pulls/9/reviews", "-f", "commit_id=" + tip, "-f", "event=" + word, "-f", "body=looks wrong"}}, run.Calls, word)
	}
}

func TestPostReview_RefusesAShortCommitId(t *testing.T) {
	t.Parallel()

	for name, review := range map[string]model.NewReview{
		"a short commit id": {PR: 9, SHA: tip[:7], Event: model.ReviewEventComment, Body: "b"},
		"an empty id":       {PR: 9, Event: model.ReviewEventComment, Body: "b"},
		"an unknown event":  {PR: 9, SHA: tip, Event: "dismiss", Body: "b"},
	} {
		f, run := fixed(t, "")

		require.ErrorAs(t, f.PostReview(context.Background(), review), new(*forge.Error), name)
		assert.Empty(t, run.Calls, name)
	}
}

func TestPostReview_AFailedPostIsARefusalThatKeepsTheMessageOfTheForge(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "gh: Unprocessable Entity (HTTP 422)")

	err := f.PostReview(context.Background(), model.NewReview{PR: 9, SHA: tip, Event: model.ReviewEventComment, Body: "b"})
	require.ErrorAs(t, err, new(*forge.Error))
	require.ErrorContains(t, err, "cannot review pull request 9")
	assert.ErrorContains(t, err, "Unprocessable Entity (HTTP 422)")
}

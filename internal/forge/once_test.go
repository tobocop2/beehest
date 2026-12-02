package forge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

var errRead = errors.New("read failed")

// notes is an Activity that keeps the comments that PostComment adds. Only the three methods of PostOnce are live.
type notes struct {
	forge.Activity

	rows    []model.Comment
	posted  []string
	readErr error
}

func (n *notes) Comments(context.Context, int) ([]model.Comment, error) { return n.rows, n.readErr }

func (n *notes) PostComment(_ context.Context, _ int, body string) error {
	n.posted = append(n.posted, body)
	n.rows = append(n.rows, model.Comment{Body: body})

	return nil
}

func TestPostOnce_TheSameKeyPostsOneComment(t *testing.T) {
	t.Parallel()

	n := &notes{}

	require.NoError(t, forge.PostOnce(t.Context(), n, 7, "run:note", "one line"))
	require.NoError(t, forge.PostOnce(t.Context(), n, 7, "run:note", "one line"))
	assert.Equal(t, []string{"one line\n\nbeehest-key: run:note"}, n.posted)

	require.NoError(t, forge.PostOnce(t.Context(), n, 7, "run:note2", "other"))
	assert.Len(t, n.posted, 2)
}

func TestPostOnce_AKeyThatIsAPrefixIsAnotherKey(t *testing.T) {
	t.Parallel()

	n := &notes{rows: []model.Comment{{Body: "text\r\n\r\nbeehest-key: run:10"}}}

	require.NoError(t, forge.PostOnce(t.Context(), n, 7, "run:1", "text"))
	assert.Len(t, n.posted, 1)

	require.NoError(t, forge.PostOnce(t.Context(), n, 7, "run:10", "text"))
	assert.Len(t, n.posted, 1)
}

func TestPostOnce_AFailedReadPostsNothing(t *testing.T) {
	t.Parallel()

	n := &notes{readErr: errRead}

	err := forge.PostOnce(t.Context(), n, 7, "k", "text")
	require.ErrorIs(t, err, errRead)
	assert.Empty(t, n.posted)
}

// reviewed is a forge that keeps the reviews that PostReview posts. Only the two methods of PostReviewOnce are live.
type reviewed struct {
	rows    []model.Review
	posted  []model.NewReview
	readErr error
}

func (r *reviewed) Reviews(context.Context, int) ([]model.Review, error) { return r.rows, r.readErr }

func (r *reviewed) PostReview(_ context.Context, review model.NewReview) error {
	r.posted = append(r.posted, review)
	r.rows = append(r.rows, model.Review{Body: &review.Body})

	return nil
}

func TestPostReviewOnce_TheSameKeyPostsOneReview(t *testing.T) {
	t.Parallel()

	r := &reviewed{}
	review := model.NewReview{SHA: "0123456789abcdef0123456789abcdef01234567", Event: model.ReviewEventComment, Body: "one line"}

	require.NoError(t, forge.PostReviewOnce(t.Context(), r, 7, "run:note", review))
	require.NoError(t, forge.PostReviewOnce(t.Context(), r, 7, "run:note", review))
	require.Len(t, r.posted, 1)
	assert.Equal(t, model.NewReview{PR: 7, SHA: review.SHA, Event: model.ReviewEventComment, Body: "one line\n\nbeehest-key: run:note"}, r.posted[0])

	require.NoError(t, forge.PostReviewOnce(t.Context(), r, 7, "run:note2", review))
	assert.Len(t, r.posted, 2)
}

func TestPostReviewOnce_AReviewWithNoBodyDoesNotHoldTheKeyAndAKeyThatIsAPrefixIsAnotherKey(t *testing.T) {
	t.Parallel()

	other := "text\r\n\r\nbeehest-key: run:10"
	r := &reviewed{rows: []model.Review{{Body: nil}, {Body: &other}}}

	require.NoError(t, forge.PostReviewOnce(t.Context(), r, 7, "run:1", model.NewReview{Body: "text"}))
	assert.Len(t, r.posted, 1)

	require.NoError(t, forge.PostReviewOnce(t.Context(), r, 7, "run:10", model.NewReview{Body: "text"}))
	assert.Len(t, r.posted, 1)
}

func TestPostReviewOnce_AFailedReadPostsNothing(t *testing.T) {
	t.Parallel()

	r := &reviewed{readErr: errRead}

	err := forge.PostReviewOnce(t.Context(), r, 7, "k", model.NewReview{Body: "text"})
	require.ErrorIs(t, err, errRead)
	assert.Empty(t, r.posted)
}

package forge

import (
	"context"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// PostOnce comments on a pull request once for each key. A step can run twice after a crash, so it reads the comments first and posts nothing when a comment
// already holds the marker line of the key. The marker is the line that the trackers write, so the same key means the same note on every surface.
// A failed read is an error and posts nothing.
func PostOnce(ctx context.Context, target Activity, pr int, key, text string) error {
	rows, err := target.Comments(ctx, pr)
	if err != nil {
		return fmt.Errorf("read the comments of pull request %d: %w", pr, err)
	}

	for _, row := range rows {
		if store.HasMarker(strings.ReplaceAll(row.Body, "\r\n", "\n"), key) {
			return nil
		}
	}

	return target.PostComment(ctx, pr, store.WithMarker(text, key))
}

// ReviewTarget is a forge that PostReviewOnce can use: it reads the reviews of a pull request and posts one.
type ReviewTarget interface {
	Reviews(ctx context.Context, pr int) ([]model.Review, error)
	Reviewer
}

// PostReviewOnce posts a review on a pull request once for each key. It reads the reviews first and posts nothing when a review already holds the marker line of the key.
// A failed read is an error and posts nothing. The marker is added to the body of the review.
func PostReviewOnce(ctx context.Context, target ReviewTarget, pr int, key string, review model.NewReview) error {
	rows, err := target.Reviews(ctx, pr)
	if err != nil {
		return fmt.Errorf("read the reviews of pull request %d: %w", pr, err)
	}

	for _, row := range rows {
		if row.Body != nil && store.HasMarker(strings.ReplaceAll(*row.Body, "\r\n", "\n"), key) {
			return nil
		}
	}

	review.PR = pr
	review.Body = store.WithMarker(review.Body, key)

	return target.PostReview(ctx, review)
}

package main

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// Review posts a review on the pull request pr of the project, or on the pull request of the item when pr is 0, once for each key.
// The check of the ability comes first, before any read. The review is posted only if the pull request is open and its head is req.Head, and it is attached to that commit.
func (p pulls) Review(ctx context.Context, project, item string, pr int, req flow.ReviewRequest) (int, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return 0, err
	}

	reviewer, err := sideOf[forge.Reviewer](ctx, built.Forge, forge.AbilityReviews)
	if err != nil {
		return 0, err
	}

	number := pr
	if number == 0 {
		if _, number, err = p.find(ctx, project, item); err != nil {
			return 0, err
		}
	}

	if err = headStill(ctx, built, number, req.Head); err != nil {
		return 0, err
	}

	target := struct {
		forge.PullReads
		forge.Reviewer
	}{built.Forge, reviewer}

	return number, forge.PostReviewOnce(ctx, target, number, req.Key, model.NewReview{SHA: req.Head, Event: req.Event, Body: req.Text})
}

// headStill returns nil when the pull request is open and its head is head. A pull request that moved is an error that matches forge.ErrHeadMoved.
func headStill(ctx context.Context, built forge.Forge, number int, head string) error {
	facts, err := built.PullRead(ctx, number)
	if err != nil {
		return fmt.Errorf("read pull request %d: %w", number, err)
	}

	switch {
	case facts.State != stateOpen:
		return fmt.Errorf("pull request %d is %s, not open. No review was posted", number, facts.State)
	case facts.Head != head:
		return fmt.Errorf("pull request %d: %w from %s to %s. No review was posted", number, forge.ErrHeadMoved, head, facts.Head)
	}

	return nil
}

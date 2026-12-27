package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// History lists the pull requests of the item in every state: those on its branch and, for an item that is a forge number, those that name it.
// Each closed or merged one gets the body of its last comment made at or before its close as its closing comment. A project with no forge has none.
func (p pulls) History(ctx context.Context, project, item string) ([]model.PriorPull, error) {
	built, err := p.forgeOf(project)
	if errors.Is(err, forge.ErrNoForge) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	rows, err := historyRows(ctx, built, item)
	if err != nil {
		return nil, err
	}

	return priorPulls(ctx, built, rows)
}

// historyRows lists the pull requests on the branch of the item and adds, by number, those whose title or body names the item as a whole run.
func historyRows(ctx context.Context, built forge.Forge, item string) ([]model.PullRequest, error) {
	rows, err := built.BranchPulls(ctx, model.ItemBranch(item))
	if err != nil {
		return nil, fmt.Errorf("list the pull requests on the branch of item %s: %w", item, err)
	}

	named, err := forge.NamingPulls(ctx, built, item)
	if err != nil {
		return nil, err
	}

	rows = append(rows, named...)
	slices.SortStableFunc(rows, func(a, b model.PullRequest) int { return cmp.Compare(a.Number, b.Number) })

	return slices.CompactFunc(rows, func(a, b model.PullRequest) bool { return a.Number == b.Number }), nil
}

// priorPulls makes the history from the listed rows, with the closing comment of each pull request that is not open.
func priorPulls(ctx context.Context, built forge.Forge, rows []model.PullRequest) ([]model.PriorPull, error) {
	prior := make([]model.PriorPull, 0, len(rows))

	for _, row := range rows {
		pull, err := priorPull(ctx, built, row)
		if err != nil {
			return nil, err
		}

		prior = append(prior, pull)
	}

	return prior, nil
}

// priorPull makes one row of the history, with the closing comment when the pull request is not open.
func priorPull(ctx context.Context, built forge.Forge, row model.PullRequest) (model.PriorPull, error) {
	branch, err := branchHere(row)
	if err != nil {
		return model.PriorPull{}, err
	}

	closing, err := closingComment(ctx, built, row)
	if err != nil {
		return model.PriorPull{}, err
	}

	return model.PriorPull{
		Number: row.Number, Title: row.Title, State: model.Deref(row.State), Branch: branch,
		Base: model.Deref(row.BaseRefName), MergedAt: model.Deref(row.MergedAt),
		Foreign:        row.Foreign(),
		ClosingComment: closing.Body,
		ClosingForeign: closing.Body != "" && closing.Foreign(),
	}, nil
}

// branchHere is the head branch of the pull request, or empty when that branch is in another repository, such as a fork. Its name is then no branch of an item.
func branchHere(row model.PullRequest) (string, error) {
	here, err := row.HeadHere()
	if err != nil || !here {
		return "", err
	}

	return model.Deref(row.HeadRefName), nil
}

// closingComment is the last comment made at or before the close of a pull request that is not open.
// It is empty for an open one and for one with no comment until its close. A comment after the close is a later remark, so it does not count.
func closingComment(ctx context.Context, built forge.Forge, row model.PullRequest) (model.Comment, error) {
	if model.Deref(row.State) == stateOpen {
		return model.Comment{}, nil
	}

	closed, err := time.Parse(time.RFC3339, model.Deref(row.ClosedAt))
	if err != nil {
		return model.Comment{}, fmt.Errorf("pull request %d is %s but the forge gave no valid close time: %w", row.Number, model.Deref(row.State), err)
	}

	comments, err := built.Comments(ctx, row.Number)
	if err != nil {
		return model.Comment{}, fmt.Errorf("read the closing comment of pull request %d: %w", row.Number, err)
	}

	return lastCommentBy(comments, closed, row.Number)
}

// lastCommentBy is the last comment made at or before the time. The forge lists the comments oldest first, so the last match wins.
func lastCommentBy(comments []model.Comment, by time.Time, number int) (model.Comment, error) {
	var last model.Comment

	for _, comment := range comments {
		at, err := time.Parse(time.RFC3339, comment.CreatedAt)
		if err != nil {
			return model.Comment{}, fmt.Errorf("a comment of pull request %d has no valid time: %w", number, err)
		}

		if !at.After(by) {
			last = comment
		}
	}

	return last, nil
}

package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// Checks reads the checks and the commit statuses of the head of the pull request pr of the project, or of the pull request of the item when pr is 0.
// It reads the head, then the checks, then the head again, so a head that moved during the read shows as Moved. An item with no pull request gives Number 0.
// A forge that cannot tell who wrote the pull request is an error, so no pull request is read as the owner's by default.
// A row with an engine name is the engine's own only when the account of the writer role posted its status, where the forge reports the poster.
func (p pulls) Checks(ctx context.Context, project, item string, pr int) (flow.PullChecks, error) {
	built, number, err := p.feedbackNumber(ctx, project, item, pr)
	if err != nil || number == 0 {
		return flow.PullChecks{}, err
	}

	return p.checksOf(ctx, built, project, number)
}

// checksOf reads the head, the checks, the author and the posters of the engine names of the pull request.
func (p pulls) checksOf(ctx context.Context, built opened, project string, number int) (flow.PullChecks, error) {
	head, moved, rows, err := readChecked(ctx, built, number)
	if err != nil {
		return flow.PullChecks{}, err
	}

	association, err := built.Association(ctx, number)
	if err != nil {
		return flow.PullChecks{}, fmt.Errorf("read who wrote pull request %d: %w", number, err)
	}

	known, posted, err := (gateStatusReads{pulls: p}).engineRows(ctx, project, head, rows)
	if err != nil {
		return flow.PullChecks{}, err
	}

	return flow.PullChecks{Number: number, Head: head, Moved: moved, Foreign: association.Foreign(), PosterKnown: known, Posted: posted, Rows: rows}, nil
}

// engineRows says which engine names of the rows the account of the writer role posted on the commit. known is false when the project has no writer role,
// or its forge cannot read statuses or cannot tell its login, or no row has an engine name: the name alone then says whether a row is the engine's own.
func (g gateStatusReads) engineRows(ctx context.Context, project, head string, rows []model.Check) (bool, []string, error) {
	names := engineNames(rows)
	if len(names) == 0 {
		return false, nil, nil
	}

	side, ok, err := g.sideOfProject(ctx, project)
	if err != nil || !ok {
		return false, nil, err
	}

	posted, err := postedNames(ctx, side, head, names)
	if err != nil {
		return false, nil, fmt.Errorf("read the statuses of %s on project %s: %w", head, project, err)
	}

	return true, posted, nil
}

// postedNames lists the names whose newest status on the commit is the status of the writer account.
func postedNames(ctx context.Context, side statusSide, head string, names []string) ([]string, error) {
	posted := []string{}

	for _, name := range names {
		_, found, newest, err := side.writerStatus(ctx, head, name)
		if err != nil {
			return nil, fmt.Errorf("read the status %s: %w", name, err)
		}

		if found && newest {
			posted = append(posted, name)
		}
	}

	return posted, nil
}

// engineNames lists the engine names that the rows carry, once each.
func engineNames(rows []model.Check) []string {
	names := []string{}

	for _, row := range rows {
		if slices.Contains(model.RequiredContexts(), row.Name) && !slices.Contains(names, row.Name) {
			names = append(names, row.Name)
		}
	}

	return names
}

// readChecked reads the head of the pull request, then its checks, then the head again. It returns the first head, whether the second head differs, and the checks.
func readChecked(ctx context.Context, built opened, number int) (string, bool, []model.Check, error) {
	before, err := built.PullRead(ctx, number)
	if err != nil {
		return "", false, nil, fmt.Errorf("read pull request %d: %w", number, err)
	}

	rows, err := built.PRChecks(ctx, number)
	if err != nil {
		return "", false, nil, fmt.Errorf("read the checks of pull request %d: %w", number, err)
	}

	after, err := built.PullRead(ctx, number)
	if err != nil {
		return "", false, nil, fmt.Errorf("read pull request %d: %w", number, err)
	}

	return before.Head, after.Head != before.Head, rows, nil
}

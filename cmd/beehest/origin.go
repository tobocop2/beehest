package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
)

// errNoIssueReads is the refusal of a build that cannot read who wrote the issue of an item, so the engine never reads an issue as the owner's by default.
var errNoIssueReads = errors.New("this build cannot read who wrote an issue")

// errNoAuthorReads is the refusal of a build that cannot open the tracker of a project to read who created an item.
var errNoAuthorReads = errors.New("this build cannot read who created an item of the tracker")

// Association reads who wrote an issue or a pull request, when the forge can. A forge that cannot is an error, so the engine never reads an item as the owner's by default.
func (o opened) Association(ctx context.Context, number int) (model.Association, error) {
	reads, err := sideOf[forge.AssociationReads](ctx, o.Forge, forge.AbilityAssociation)
	if err != nil {
		return "", err
	}

	return reads.Association(ctx, number)
}

// IssueAuthor reads who wrote the item. An item of the GitHub tracker reads through the GitHub access of the tracker, so a project with no forge key reads it too.
// An item of any other tracker asks that tracker. An item of a round has no tracker issue, so it has none.
func (p pulls) IssueAuthor(ctx context.Context, project, item string) (model.Authored, error) {
	found, err := p.projectOf(project)
	if err != nil {
		return model.Authored{}, err
	}

	if found.Tracker == storegithub.Tracker {
		return p.githubAuthor(ctx, found, item)
	}

	return p.trackerAuthor(ctx, found, item)
}

// githubAuthor reads who wrote the issue of the item through the GitHub access of the tracker. An item that is not an issue has none.
func (p pulls) githubAuthor(ctx context.Context, project config.Project, item string) (model.Authored, error) {
	number, err := issueNumber(p.claims, project.Tracker, item)
	if err != nil || number == 0 {
		return model.Authored{}, err
	}

	if p.issues == nil {
		return model.Authored{}, errNoIssueReads
	}

	reads, err := p.issues(project.Project)
	if err != nil {
		return model.Authored{}, err
	}

	return authored(ctx, opened{reads}, number)
}

// trackerAuthor asks the tracker of the project who created the item. A tracker that cannot name an author is an error, so no item is read as the owner's by default.
func (p pulls) trackerAuthor(ctx context.Context, project config.Project, item string) (model.Authored, error) {
	if model.IsRoundItem(item) {
		return model.Authored{}, nil
	}

	association, err := p.authorOf(ctx, project, item)
	if err != nil {
		return model.Authored{}, err
	}

	return model.Authored{Association: association, Named: true}, nil
}

// authorOf opens the tracker of the project, asks it who created the item, and closes it.
func (p pulls) authorOf(ctx context.Context, project config.Project, item string) (model.Association, error) {
	if p.tracker == nil {
		return "", errNoAuthorReads
	}

	built, err := p.tracker(ctx, project.Project)
	if err != nil {
		return "", err
	}

	association, err := askAuthor(ctx, built, project, item)

	return association, closeAfter(err, built)
}

// askAuthor asks the tracker who created the item. A tracker with no such read is an error.
func askAuthor(ctx context.Context, built store.Tracker, project config.Project, item string) (model.Association, error) {
	reads, ok := built.(store.AuthorReader)
	if !ok {
		return "", fmt.Errorf("project %s: the tracker %q cannot read who created an item", project.Name, project.Tracker)
	}

	return reads.Author(ctx, item)
}

// claimResolver is the part of the claim table that the issue number reads.
type claimResolver interface {
	NumbersTracker() (model.TrackerName, bool)
	TrackerOf(id string) (model.TrackerName, error)
}

// issueNumber returns the number of the issue of the item, or 0 when the tracker keeps no numbered issues or the item is not one.
// The item id check runs first, so the claim table is never asked about a text that is no item id. The tracker must hold the numbers claim, and the claim table must give it the item.
func issueNumber(claims claimResolver, tracker model.TrackerName, item string) (int, error) {
	if !model.ValidItemID(item) {
		return 0, nil
	}

	if numbers, held := claims.NumbersTracker(); !held || numbers != tracker {
		return 0, nil
	}

	// A text that no tracker claims has no owner, so it gives no number.
	if owner, err := claims.TrackerOf(item); err == nil && owner == tracker {
		return atoiIssue(item)
	}

	return 0, nil
}

// atoiIssue reads the number of an issue from an item id that a tracker with the numbers claim owns.
func atoiIssue(item string) (int, error) {
	number, err := strconv.Atoi(item)
	if err != nil {
		return 0, fmt.Errorf("item %s is not the number of an issue: %w", item, err)
	}

	return number, nil
}

// PullAuthor reads who wrote the pull request with the number pr, or, when pr is 0, the pull request of the item, found as Preflight finds it.
func (p pulls) PullAuthor(ctx context.Context, project, item string, pr int) (model.Authored, error) {
	if pr == 0 {
		_, pull, err := p.authoredPull(ctx, project, item, nil, true)

		return pull, err
	}

	built, err := p.forgeOf(project)
	if err != nil {
		return model.Authored{}, err
	}

	return authored(ctx, built, pr)
}

// SameItem reports whether two item ids name one item: the same text, or, when the tracker keeps GitHub issues, two numbers of one issue, as 0412 and 412.
// An id that is the number of no issue, such as one past the range of an issue, names only itself.
func (p pulls) SameItem(project, a, b string) (bool, error) {
	if a == b {
		return true, nil
	}

	found, err := p.projectOf(project)
	if err != nil {
		return false, err
	}

	numberA, errA := issueNumber(p.claims, found.Tracker, a)
	numberB, errB := issueNumber(p.claims, found.Tracker, b)

	return errA == nil && errB == nil && numberA != 0 && numberA == numberB, nil
}

// authored reads who wrote the issue or pull request with the number.
func authored(ctx context.Context, built opened, number int) (model.Authored, error) {
	association, err := built.Association(ctx, number)
	if err != nil {
		return model.Authored{}, err
	}

	return model.Authored{Number: number, Association: association}, nil
}

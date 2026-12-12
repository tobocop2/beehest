package github

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// issueTags is the answer of the read of an issue or a pull request: its labels and its milestone, which is null when it has none.
type issueTags struct {
	Labels    []labelRow      `json:"labels"`
	Milestone *milestoneTitle `json:"milestone"`
}

// milestoneTitle is the milestone of an issue as the read of the issue gives it.
type milestoneTitle struct {
	Title string `json:"title"`
}

// milestoneRow is one milestone of the repository.
type milestoneRow struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// tags is the typed form of the answer. The labels are never nil.
func (i issueTags) tags() model.Tags {
	tags := model.Tags{Labels: []string{}}
	for _, one := range i.Labels {
		tags.Labels = append(tags.Labels, one.Name)
	}

	if i.Milestone != nil {
		tags.Milestone = i.Milestone.Title
	}

	return tags
}

// issueRoute is the REST route of an issue. A pull request has the same route for its labels and its milestone.
func (f *Forge) issueRoute(number int) string {
	return "repos/" + f.repo + "/issues/" + strconv.Itoa(number)
}

// Tags reads the labels and the milestone of the issue or the pull request with the number.
// https://docs.github.com/en/rest/issues/issues#get-an-issue
func (f *Forge) Tags(ctx context.Context, number int) (model.Tags, error) {
	base := "cannot read the labels and the milestone of #" + strconv.Itoa(number)

	done := f.run.Run(ctx, []string{argAPI, f.issueRoute(number)})
	if done.ExitCode != 0 {
		return model.Tags{}, refused(done, "%s", base)
	}

	issue, err := model.Decode[issueTags](cmdAPI, done.Stdout)
	if err != nil {
		return model.Tags{}, forge.Refusal(base, err)
	}

	return issue.tags(), nil
}

// AddLabels puts the labels on the issue or the pull request. It lists the labels of the repository first and refuses a name that has no label, so no write runs for an unknown name:
// the route of GitHub takes an unknown name and may make the label.
// https://docs.github.com/en/rest/issues/labels#add-labels-to-an-issue
func (f *Forge) AddLabels(ctx context.Context, number int, names []string) error {
	if err := f.requireLabels(ctx, names); err != nil {
		return err
	}

	args := []string{argAPI, "-X", argPost, f.issueRoute(number) + "/labels"}
	for _, name := range names {
		args = append(args, flagRaw, "labels[]="+name)
	}

	if done := f.run.Run(ctx, args); done.ExitCode != 0 {
		return refused(done, "cannot add labels to #%d", number)
	}

	return nil
}

// RemoveLabels takes the labels off the issue or the pull request, one call for each name. A failure leaves the names before it removed.
// The name is one segment of the route, so a slash in it is escaped.
// https://docs.github.com/en/rest/issues/labels#remove-a-label-from-an-issue
func (f *Forge) RemoveLabels(ctx context.Context, number int, names []string) error {
	for _, name := range names {
		route := f.issueRoute(number) + "/labels/" + url.PathEscape(name)

		if done := f.run.Run(ctx, []string{argAPI, "-X", argDelete, route}); done.ExitCode != 0 {
			return refused(done, "cannot remove the label %q from #%d", name, number)
		}
	}

	return nil
}

// SetMilestone sets the milestone of the issue or the pull request to the milestone with the title, open or closed. A title that no milestone has is refused before any write.
// https://docs.github.com/en/rest/issues/issues#update-an-issue
func (f *Forge) SetMilestone(ctx context.Context, number int, title string) error {
	milestone, err := f.milestoneNumber(ctx, title)
	if err != nil {
		return err
	}

	done := f.run.Run(ctx, []string{argAPI, "-X", argPatch, f.issueRoute(number), flagTyped, "milestone=" + strconv.Itoa(milestone)})
	if done.ExitCode != 0 {
		return refused(done, "cannot set the milestone of #%d to %q", number, title)
	}

	return nil
}

// Require refuses a label or a milestone title that the repository lacks, and writes nothing. No labels and an empty title ask for nothing.
func (f *Forge) Require(ctx context.Context, labels []string, milestone string) error {
	if len(labels) > 0 {
		if err := f.requireLabels(ctx, labels); err != nil {
			return err
		}
	}

	if milestone == "" {
		return nil
	}

	_, err := f.milestoneNumber(ctx, milestone)

	return err
}

// requireLabels refuses a name that the repository has no label of. It reads every page of the labels, and GitHub compares the names without case.
func (f *Forge) requireLabels(ctx context.Context, names []string) error {
	rows, err := readPages[labelRow](ctx, f, "labels")
	if err != nil {
		return forge.Refusal("cannot list the labels of "+f.repo, err)
	}

	for _, name := range names {
		if !slices.ContainsFunc(rows, func(row labelRow) bool { return strings.EqualFold(row.Name, name) }) {
			return forge.Refuse("the label %q does not exist in %s", name, f.repo)
		}
	}

	return nil
}

// milestoneNumber returns the number of the milestone with the title, in any state. A title that no milestone has is a refusal.
func (f *Forge) milestoneNumber(ctx context.Context, title string) (int, error) {
	rows, err := readPages[milestoneRow](ctx, f, "milestones?state=all")
	if err != nil {
		return 0, forge.Refusal("cannot list the milestones of "+f.repo, err)
	}

	index := slices.IndexFunc(rows, func(row milestoneRow) bool { return row.Title == title })
	if index < 0 {
		return 0, forge.Refuse("the milestone %q does not exist in %s", title, f.repo)
	}

	return rows[index].Number, nil
}

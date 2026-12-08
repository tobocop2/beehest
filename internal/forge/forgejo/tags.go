package forgejo

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// milestoneRow is one milestone of the repository.
type milestoneRow struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// issueTags is the answer of the read of an issue or a pull request: its labels and its milestone, which is null when it has none.
type issueTags struct {
	Labels    []labelRow    `json:"labels"`
	Milestone *milestoneRow `json:"milestone"`
}

// labelsBody is the body of the call that puts labels on an issue. The labels go as ids.
type labelsBody struct {
	Labels []int64 `json:"labels"`
}

// milestoneBody is the body of the call that sets the milestone of an issue.
type milestoneBody struct {
	Milestone int64 `json:"milestone"`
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

// issueRoute is the path of an issue. A pull request has the same path for its labels and its milestone.
func (f *Forge) issueRoute(number int) string {
	return f.repoPath("issues/" + strconv.Itoa(number))
}

// Tags reads the labels and the milestone of the issue or the pull request with the number.
// https://codeberg.org/swagger.v1.json, operation issueGetIssue
func (f *Forge) Tags(ctx context.Context, number int) (model.Tags, error) {
	var issue issueTags
	if err := getJSON(ctx, f, f.issueRoute(number), nil, "the labels and the milestone of #"+strconv.Itoa(number), &issue); err != nil {
		return model.Tags{}, err
	}

	return issue.tags(), nil
}

// AddLabels puts the labels on the issue or the pull request. It reads every label of the repository first, and a name that has no label is refused before any write. No label is made.
// https://codeberg.org/swagger.v1.json, operation issueAddLabel
func (f *Forge) AddLabels(ctx context.Context, number int, names []string) error {
	refs, err := f.labelIDs(ctx, names)
	if err != nil {
		return err
	}

	ids := make([]int64, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.id)
	}

	_, err = f.call(ctx, methodPost, f.issueRoute(number)+"/labels", nil, labelsBody{Labels: ids})

	return refuseWrite(err, "cannot add labels to #"+strconv.Itoa(number))
}

// RemoveLabels takes the labels off the issue or the pull request, one call for each label id. A failure leaves the names before it removed.
// https://codeberg.org/swagger.v1.json, operation issueRemoveLabel
func (f *Forge) RemoveLabels(ctx context.Context, number int, names []string) error {
	refs, err := f.labelIDs(ctx, names)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		_, err = f.call(ctx, methodDelete, f.issueRoute(number)+"/labels/"+strconv.FormatInt(ref.id, 10), nil, nil)
		if err != nil {
			return forge.Refusal("cannot remove the label "+strconv.Quote(ref.name)+" from #"+strconv.Itoa(number), err)
		}
	}

	return nil
}

// SetMilestone sets the milestone of the issue or the pull request to the milestone with the title, open or closed. A title that no milestone has is refused before any write.
// https://codeberg.org/swagger.v1.json, operation issueEditIssue
func (f *Forge) SetMilestone(ctx context.Context, number int, title string) error {
	id, err := f.milestoneID(ctx, title)
	if err != nil {
		return err
	}

	_, err = f.call(ctx, methodPatch, f.issueRoute(number), nil, milestoneBody{Milestone: id})

	return refuseWrite(err, "cannot set the milestone of #"+strconv.Itoa(number)+" to "+strconv.Quote(title))
}

// Require refuses a label or a milestone title that the repository lacks, and writes nothing. No labels and an empty title ask for nothing.
func (f *Forge) Require(ctx context.Context, labels []string, milestone string) error {
	if len(labels) > 0 {
		if _, err := f.labelIDs(ctx, labels); err != nil {
			return err
		}
	}

	if milestone == "" {
		return nil
	}

	_, err := f.milestoneID(ctx, milestone)

	return err
}

// labelRef is the id of a label with the name that the caller gave for it.
type labelRef struct {
	id   int64
	name string
}

// labelIDs returns the id of the label of each name, in the order of the names. The instance compares no case, so this does. A name that has no label is a refusal, and no label is made.
func (f *Forge) labelIDs(ctx context.Context, names []string) ([]labelRef, error) {
	rows, err := getPages[labelRow](ctx, f, f.repoPath("labels"), nil, "the labels")
	if err != nil {
		return nil, err
	}

	refs := make([]labelRef, 0, len(names))

	for _, name := range names {
		index := slices.IndexFunc(rows, func(row labelRow) bool { return strings.EqualFold(row.Name, name) })
		if index < 0 {
			return nil, forge.Refuse("the label %q does not exist in %s", name, f.repo)
		}

		refs = append(refs, labelRef{id: rows[index].ID, name: name})
	}

	return refs, nil
}

// milestoneID returns the id of the milestone with the title, in any state. A title that no milestone has is a refusal.
func (f *Forge) milestoneID(ctx context.Context, title string) (int64, error) {
	rows, err := getPages[milestoneRow](ctx, f, f.repoPath("milestones"), url.Values{"state": {"all"}}, "the milestones")
	if err != nil {
		return 0, err
	}

	index := slices.IndexFunc(rows, func(row milestoneRow) bool { return row.Title == title })
	if index < 0 {
		return 0, forge.Refuse("the milestone %q does not exist in %s", title, f.repo)
	}

	return rows[index].ID, nil
}

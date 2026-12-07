package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// noWriterNote is why no status was posted for a project with no writer role.
const noWriterNote = "no commit status was posted: the project has no `credentials` key, so the engine has no writer to post as"

// noStatusNote is why no status was posted for a forge that cannot post one.
const noStatusNote = "no commit status was posted: the forge of the project cannot post commit statuses"

// statusPost posts the statuses of one merge through the forge of the project, which runs as the writer role of a project that declares one.
type statusPost struct {
	project  model.Project
	forge    forge.Forge
	statuses []model.CommitStatus
}

// posting is the poster of a merge request, or nil when it posts no status.
func posting(project model.Project, built forge.Forge, statuses []model.CommitStatus) merge.Poster { //nolint:ireturn // the request holds the poster as its interface
	if len(statuses) == 0 {
		return nil
	}

	return statusPost{project: project, forge: built, statuses: statuses}
}

// Post sets each status as the writer role, and beehest/review on the approved head when the merge found an approval.
// A project with no writer role posts none, and neither does a forge that cannot post one: the answer says why.
func (s statusPost) Post(ctx context.Context, found merge.Approval) (string, error) {
	poster, note := s.poster()
	if poster == nil {
		return note, nil
	}

	for _, status := range s.with(found) {
		if err := poster.PostStatus(ctx, status); err != nil {
			return "", fmt.Errorf("post the status %s on %s: %w", status.Context, status.SHA, err)
		}
	}

	return "", nil
}

// poster is the forge as a poster of statuses, or nil with the note that says why it posts none.
func (s statusPost) poster() (forge.Statuses, string) { //nolint:ireturn // the forge is held as its interface
	if !s.project.HasWriter() {
		return nil, noWriterNote
	}

	poster, ok := s.forge.(forge.Statuses)
	if !ok {
		return nil, noStatusNote
	}

	return poster, ""
}

// with lists the statuses to post: the ones of the merge, and the review status on the head of the approval when there is one.
func (s statusPost) with(found merge.Approval) []model.CommitStatus {
	if found.Head == "" {
		return s.statuses
	}

	review := model.CommitStatus{SHA: found.Head, Context: model.ContextReview, State: model.StatusSuccess, Description: model.ReviewApprovedDescription}

	return append(slices.Clone(s.statuses), review)
}

// approvalReads is what the landing of a sync reads to find an approval of the head.
type approvalReads interface {
	PRView(ctx context.Context, pr int, fields ...string) (model.PullRequest, error)
	Committers(ctx context.Context, pr int) ([]model.Committer, error)
	Reviews(ctx context.Context, pr int) ([]model.Review, error)
}

// landPost is the poster of the landing of a sync pull request. It runs after the guards of the landing, looks for an approval of the head,
// and posts the review status with the statuses of the landing when it finds one. own are the names that may not approve besides the people of the pull request.
type landPost struct {
	post    statusPost
	reads   approvalReads
	pr      int
	head    string
	answers []string
	own     []string
	blind   bool // the login of the writer could not be read, so the approvers cannot be told from it and no approval is looked for
}

// Post finds the approval and posts the statuses. A read that fails is an error, so the landing stops before the ready mark.
// A blind landing looks for no approval and posts the statuses with none.
func (l landPost) Post(ctx context.Context) (string, error) {
	if poster, note := l.post.poster(); poster == nil {
		return note, nil
	}

	if l.blind {
		return l.post.Post(ctx, merge.Approval{})
	}

	found, err := l.find(ctx)
	if err != nil {
		return "", err
	}

	return l.post.Post(ctx, found)
}

// find reads the pull request, its committers and its reviews, and returns the approval of the head, or the zero value when none counts.
func (l landPost) find(ctx context.Context) (merge.Approval, error) {
	view, err := l.reads.PRView(ctx, l.pr, "author", "commits")
	if err != nil {
		return merge.Approval{}, fmt.Errorf("read the author and the commits of #%d: %w", l.pr, err)
	}

	committers, err := l.reads.Committers(ctx, l.pr)
	if err != nil {
		return merge.Approval{}, fmt.Errorf("read the committers of #%d: %w", l.pr, err)
	}

	reviews, err := l.reads.Reviews(ctx, l.pr)
	if err != nil {
		return merge.Approval{}, fmt.Errorf("read the reviews of #%d: %w", l.pr, err)
	}

	found, _ := merge.FindApproval(l.head, l.answers, reviews, merge.Excluded(view, committers, l.own))

	return found, nil
}

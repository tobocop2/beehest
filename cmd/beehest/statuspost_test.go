package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// postedForge is a forge that records each status that it was asked to post and answers the reads of a landing from fixed values.
type postedForge struct {
	forge.Forge

	posted     []string
	view       model.PullRequest
	committers []model.Committer
	reviews    []model.Review
	failing    string
}

func (f *postedForge) PostStatus(_ context.Context, status model.CommitStatus) error {
	f.posted = append(f.posted, status.Context+" "+string(status.State)+" "+status.SHA)

	return nil
}

func (f *postedForge) ReadStatuses(context.Context, string, string) ([]model.PostedStatus, error) {
	return nil, nil
}

func (f *postedForge) Protection(context.Context, string) (model.Protection, error) {
	return model.Protection{}, nil
}

func (f *postedForge) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	return f.view, f.failure("PRView")
}

func (f *postedForge) Committers(context.Context, int) ([]model.Committer, error) {
	return f.committers, f.failure("Committers")
}

func (f *postedForge) Reviews(context.Context, int) ([]model.Review, error) {
	return f.reviews, f.failure("Reviews")
}

func (f *postedForge) failure(name string) error {
	if f.failing == name {
		return errFake
	}

	return nil
}

func approvedBy(login string, standing model.Association) model.Review {
	return model.Review{User: model.Account{Login: login}, State: model.ReviewApproved, CommitID: gated, AuthorAssociation: standing}
}

var writerProject = model.Project{Credentials: map[model.Role]model.Credential{model.RoleWriter: {}}}

func landingOver(f *postedForge, answers []string) landPost {
	statuses := []model.CommitStatus{gateStatus}

	return landPost{post: statusPost{project: writerProject, forge: f, statuses: statuses}, reads: f, pr: 5, head: gated, answers: answers, own: []string{"writer", "bee-1"}}
}

func TestStatusPost_TheReviewStatusIsPostedOnTheHeadOfTheApprovalAndNeverWithoutOne(t *testing.T) {
	t.Parallel()

	f := &postedForge{}
	post := statusPost{project: writerProject, forge: f, statuses: []model.CommitStatus{gateStatus}}

	_, err := post.Post(t.Context(), merge.Approval{Route: merge.RouteReview, Login: "ann", Head: gated})
	require.NoError(t, err)
	assert.Equal(t, []string{"beehest/gate success " + gated, "beehest/review success " + gated}, f.posted)

	f.posted = nil

	_, err = post.Post(t.Context(), merge.Approval{})
	require.NoError(t, err)
	assert.Equal(t, []string{"beehest/gate success " + gated}, f.posted)
	assert.Len(t, post.statuses, 1, "the list of the merge is not changed by a post")
}

func TestLandPost_AnAnswerOfAPersonPostsTheReviewStatus(t *testing.T) {
	t.Parallel()

	f := &postedForge{}

	skipped, err := landingOver(f, []string{"ann"}).Post(t.Context())

	require.NoError(t, err)
	assert.Empty(t, skipped)
	assert.Equal(t, []string{"beehest/gate success " + gated, "beehest/review success " + gated}, f.posted)
}

func TestLandPost_AReviewOfAMemberPostsTheReviewStatusAndOneOfAStrangerDoesNot(t *testing.T) {
	t.Parallel()

	f := &postedForge{reviews: []model.Review{approvedBy("eve", model.AssociationNone), approvedBy("ann", model.AssociationMember)}}

	_, err := landingOver(f, nil).Post(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"beehest/gate success " + gated, "beehest/review success " + gated}, f.posted)

	stranger := &postedForge{reviews: []model.Review{approvedBy("eve", model.AssociationNone)}}

	_, err = landingOver(stranger, nil).Post(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"beehest/gate success " + gated}, stranger.posted)
}

func TestLandPost_NoApprovalFromAnExcludedLoginCounts(t *testing.T) {
	t.Parallel()

	f := &postedForge{
		reviews: []model.Review{
			approvedBy("Writer", model.AssociationOwner), approvedBy("bee-1", model.AssociationCollaborator),
			approvedBy("dev", model.AssociationMember), approvedBy("web-flow", model.AssociationMember),
		},
		committers: []model.Committer{{Login: "web-flow"}},
	}
	f.view.Author = model.Account{Login: "dev"}

	_, err := landingOver(f, []string{"writer", "Bee-1", "DEV"}).Post(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []string{"beehest/gate success " + gated}, f.posted, "the writer, a runner, the author and a committer never approve, by answer or by review")
}

func TestLandPost_AReadThatFailsStopsTheLandingBeforeAnyPost(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"PRView", "Committers", "Reviews"} {
		f := &postedForge{failing: name}

		_, err := landingOver(f, []string{"ann"}).Post(t.Context())

		require.ErrorIs(t, err, errFake, name)
		assert.Empty(t, f.posted, name)
	}
}

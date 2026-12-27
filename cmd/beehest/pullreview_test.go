package main

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	reviewedHead = "0123456789abcdef0123456789abcdef01234567"
	movedHead    = "89abcdef0123456789abcdef0123456789abcdef"
)

// reviewForge is a forge that has the ability to post reviews. Its pull request is on the branch of the item, with the head and the state that the test sets.
type reviewForge struct {
	forge.Forge

	number     int
	forks      []model.PullRequest // pull requests of other repositories, on every branch
	facts      model.PullFacts
	readErr    error
	reviews    []model.Review
	reviewsErr error
	posted     []model.NewReview
}

func (f *reviewForge) BranchPulls(context.Context, string) ([]model.PullRequest, error) {
	if f.number == 0 {
		return f.forks, nil
	}

	return append(slices.Clone(f.forks), pullIn(f.number, "OPEN", false)), nil
}

func (f *reviewForge) PullRead(_ context.Context, pr int) (model.PullFacts, error) {
	facts := f.facts
	facts.Number = pr

	return facts, f.readErr
}

func (f *reviewForge) Reviews(context.Context, int) ([]model.Review, error) {
	return f.reviews, f.reviewsErr
}

func (f *reviewForge) PostReview(_ context.Context, review model.NewReview) error {
	f.posted = append(f.posted, review)
	f.reviews = append(f.reviews, model.Review{Body: &review.Body})

	return nil
}

func reviewsOver(f forge.Forge) pulls {
	return pulls{projects: map[string]config.Project{"p": {}}, forge: func(model.Project) (forge.Forge, error) { return f, nil }}
}

func reviewOf(head string) flow.ReviewRequest {
	return flow.ReviewRequest{Head: head, Event: model.ReviewEventComment, Key: "run:rv", Text: "the review"}
}

func openAt(head string) model.PullFacts { return model.PullFacts{State: stateOpen, Head: head} }

func TestPullsReview_PostsAtThePinnedHead(t *testing.T) {
	t.Parallel()

	f := &reviewForge{number: 12, facts: openAt(reviewedHead)}

	number, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))

	require.NoError(t, err)
	assert.Equal(t, 12, number, "the review goes to the pull request of the item")
	assert.Equal(t, []model.NewReview{{PR: 12, SHA: reviewedHead, Event: model.ReviewEventComment, Body: "the review\n\nbeehest-key: run:rv"}}, f.posted, "the review stands for the commit that the workflow read")
}

func TestPullsReview_APullRequestNumberIsReviewedWithNoLookupOfTheItem(t *testing.T) {
	t.Parallel()

	f := &reviewForge{facts: openAt(reviewedHead)}

	number, err := reviewsOver(f).Review(t.Context(), "p", "round/main", 31, reviewOf(reviewedHead))

	require.NoError(t, err)
	assert.Equal(t, 31, number)
	require.Len(t, f.posted, 1)
	assert.Equal(t, 31, f.posted[0].PR)
}

func TestPullsReview_ARefusedHeadMovePostsNothing(t *testing.T) {
	t.Parallel()

	f := &reviewForge{number: 12, facts: openAt(movedHead)}

	number, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))

	require.ErrorIs(t, err, forge.ErrHeadMoved)
	assert.Zero(t, number)
	assert.Equal(t, "pull request 12: the head of the pull request moved from "+reviewedHead+" to "+movedHead+". No review was posted", err.Error())
	assert.Empty(t, f.posted)
}

func TestPullsReview_APullRequestThatIsNotOpenPostsNothing(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"MERGED", "CLOSED"} {
		f := &reviewForge{number: 12, facts: model.PullFacts{State: state, Head: reviewedHead}}

		_, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))

		require.ErrorContains(t, err, "pull request 12 is "+state+", not open. No review was posted", state)
		assert.Empty(t, f.posted, state)
	}
}

// reading is a forge with no ability to post reviews. It counts the reads, and any other call panics, as the nil forge under it has no method.
type reading struct {
	forge.Forge

	reads int
}

func (f *reading) PullRead(context.Context, int) (model.PullFacts, error) {
	f.reads++

	return openAt(reviewedHead), nil
}

func (f *reading) BranchPulls(context.Context, string) ([]model.PullRequest, error) {
	f.reads++

	return []model.PullRequest{pullIn(12, "OPEN", false)}, nil
}

func TestPullsReview_AForgeWithoutTheAbilityRefusesBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	f := &reading{}

	_, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "posting reviews")
	assert.Zero(t, f.reads, "no read comes before the check of the ability")
}

func TestPullsReview_TheSameKeyPostsOnce(t *testing.T) {
	t.Parallel()

	f := &reviewForge{number: 12, facts: openAt(reviewedHead)}

	for range 2 {
		_, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))
		require.NoError(t, err)
	}

	assert.Len(t, f.posted, 1)

	other := reviewOf(reviewedHead)
	other.Key = "run:other"

	_, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, other)
	require.NoError(t, err)
	assert.Len(t, f.posted, 2, "another key posts another review")
}

func TestPullsReview_AFailedReadPostsNothing(t *testing.T) {
	t.Parallel()

	readFails := &reviewForge{number: 12, facts: openAt(reviewedHead), readErr: errFake}
	_, err := reviewsOver(readFails).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read pull request 12")
	assert.Empty(t, readFails.posted)

	reviewsFail := &reviewForge{number: 12, facts: openAt(reviewedHead), reviewsErr: errFake}
	_, err = reviewsOver(reviewsFail).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))
	require.ErrorIs(t, err, errFake)
	assert.Empty(t, reviewsFail.posted)

	noPull := &reviewForge{facts: openAt(reviewedHead)}
	_, err = reviewsOver(noPull).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))
	require.ErrorIs(t, err, forge.ErrNoPull)
	assert.Empty(t, noPull.posted)

	_, err = reviewsOver(noPull).Review(t.Context(), "unknown", "bb-1", 0, reviewOf(reviewedHead))
	require.ErrorIs(t, err, errUnknownProject)
}

// threadForge is a reviewForge that reads review threads and resolves them.
type threadForge struct {
	reviewForge

	threads    []model.Thread
	threadsErr error
	resolveErr error
	changed    bool
	resolved   []string
}

func (f *threadForge) ReviewThreads(context.Context, int) ([]model.Thread, error) {
	return f.threads, f.threadsErr
}

func (f *threadForge) ResolveThread(_ context.Context, pr int, thread string) (bool, error) {
	f.resolved = append(f.resolved, fmt.Sprintf("%d|%s", pr, thread))

	return f.changed, f.resolveErr
}

func TestPullsFeedback_ReadsTheThreadsAndTheReviewsOfThePullRequestOfTheItemOrOfAGivenNumber(t *testing.T) {
	t.Parallel()

	body := "text"
	f := &threadForge{reviewForge: reviewForge{number: 12, reviews: []model.Review{{Body: &body}}}, threads: []model.Thread{{ID: "t1"}}}

	got, err := reviewsOver(f).Feedback(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.Equal(t, flow.PullFeedback{Number: 12, Threads: f.threads, Reviews: f.reviews}, got)

	got, err = reviewsOver(f).Feedback(t.Context(), "p", "bb-1", 30)

	require.NoError(t, err)
	assert.Equal(t, 30, got.Number, "a given number is read with no lookup of the item")
}

func TestPullsFeedback_AnItemWithNoPullRequestGivesNumberZeroAndNoError(t *testing.T) {
	t.Parallel()

	got, err := reviewsOver(&threadForge{}).Feedback(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.Equal(t, flow.PullFeedback{}, got)
}

func TestPullsFeedback_AFailedReadIsAnErrorAndNeverAnEmptyAnswer(t *testing.T) {
	t.Parallel()

	_, err := reviewsOver(&threadForge{reviewForge: reviewForge{number: 12}, threadsErr: errFake}).Feedback(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read the review threads of pull request 12")

	_, err = reviewsOver(&threadForge{reviewForge: reviewForge{number: 12, reviewsErr: errFake}}).Feedback(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read the reviews of pull request 12")

	_, err = reviewsOver(&threadForge{}).Feedback(t.Context(), "unknown", "bb-1", 0)
	require.ErrorIs(t, err, errUnknownProject)

	_, err = reviewsOver(&threadForge{}).Feedback(t.Context(), "unknown", "bb-1", 5)
	require.ErrorIs(t, err, errUnknownProject)
}

func TestPullsResolveThread_ResolvesTheThreadOnThePullRequestOfTheItemOrOfAGivenNumber(t *testing.T) {
	t.Parallel()

	f := &threadForge{reviewForge: reviewForge{number: 12}, changed: true}

	number, changed, err := reviewsOver(f).ResolveThread(t.Context(), "p", "bb-1", 0, "t1")

	require.NoError(t, err)
	assert.Equal(t, 12, number)
	assert.True(t, changed)

	number, _, err = reviewsOver(f).ResolveThread(t.Context(), "p", "bb-1", 30, "t2")

	require.NoError(t, err)
	assert.Equal(t, 30, number)
	assert.Equal(t, []string{"12|t1", "30|t2"}, f.resolved)
}

func TestPullsResolveThread_ARefusalIsAnErrorAndAnItemWithNoPullRequestIsRefused(t *testing.T) {
	t.Parallel()

	_, _, err := reviewsOver(&threadForge{reviewForge: reviewForge{number: 12}, resolveErr: errFake}).ResolveThread(t.Context(), "p", "bb-1", 0, "t1")
	require.ErrorIs(t, err, errFake)

	noPull := &threadForge{}
	_, _, err = reviewsOver(noPull).ResolveThread(t.Context(), "p", "bb-1", 0, "t1")
	require.ErrorIs(t, err, forge.ErrNoPull)
	assert.Empty(t, noPull.resolved)

	_, _, err = reviewsOver(noPull).ResolveThread(t.Context(), "unknown", "bb-1", 0, "t1")
	require.ErrorIs(t, err, errUnknownProject)
}

func TestPullsResolveThread_AForgeWithoutTheAbilityRefusesBeforeAnyRead(t *testing.T) {
	t.Parallel()

	f := &reading{}

	_, _, err := reviewsOver(f).ResolveThread(t.Context(), "p", "bb-1", 0, "t1")

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "resolving review threads")
	assert.Zero(t, f.reads, "no read comes before the check of the ability")
}

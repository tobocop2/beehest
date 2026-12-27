package merge_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// reviewBy is an approving review of the head by the login, with the association that the forge reports for it.
func reviewBy(login string, standing model.Association) model.Review {
	return model.Review{User: model.Account{Login: login}, State: model.ReviewApproved, CommitID: sha, AuthorAssociation: standing}
}

func TestFindApproval_CountsOnlyAnApprovalOfTheHeadFromATrustedPersonWhoIsNotExcluded(t *testing.T) {
	t.Parallel()

	stale := reviewBy("ann", model.AssociationMember)
	stale.CommitID = moved
	dismissed := reviewBy("ann", model.AssociationMember)
	dismissed.State = model.ReviewDismissed
	commented := reviewBy("ann", model.AssociationMember)
	commented.State = model.ReviewCommented
	listed := reviewBy("eve", model.AssociationNone)
	listed.Listed = true

	cases := map[string]struct {
		answered []string
		reviews  []model.Review
		want     merge.Approval
	}{
		"an answer of a person":                        {answered: []string{"ann"}, want: merge.Approval{Route: merge.RouteAnswer, Login: "ann", Head: sha}},
		"an answer of an excluded login in other case": {answered: []string{"Me"}},
		"an empty answered login":                      {answered: []string{""}},
		"the first answer that is not excluded":        {answered: []string{"me", "ann"}, want: merge.Approval{Route: merge.RouteAnswer, Login: "ann", Head: sha}},
		"a review of the owner":                        {reviews: []model.Review{reviewBy("ann", model.AssociationOwner)}, want: merge.Approval{Route: merge.RouteReview, Login: "ann", Head: sha}},
		"a review of a member":                         {reviews: []model.Review{reviewBy("ann", model.AssociationMember)}, want: merge.Approval{Route: merge.RouteReview, Login: "ann", Head: sha}},
		"a review of a collaborator":                   {reviews: []model.Review{reviewBy("ann", model.AssociationCollaborator)}, want: merge.Approval{Route: merge.RouteReview, Login: "ann", Head: sha}},
		"a review of a contributor":                    {reviews: []model.Review{reviewBy("eve", model.AssociationContributor)}},
		"a review of a first time contributor":         {reviews: []model.Review{reviewBy("eve", model.AssociationFirstTimeContributor)}},
		"a review of a first timer":                    {reviews: []model.Review{reviewBy("eve", model.AssociationFirstTimer)}},
		"a review of a mannequin":                      {reviews: []model.Review{reviewBy("eve", model.AssociationMannequin)}},
		"a review of no association":                   {reviews: []model.Review{reviewBy("eve", model.AssociationNone)}},
		"a review with an empty association":           {reviews: []model.Review{reviewBy("eve", "")}},
		"a review of an account that a project lists":  {reviews: []model.Review{listed}},
		"a review of an earlier head":                  {reviews: []model.Review{stale}},
		"a dismissed review":                           {reviews: []model.Review{dismissed}},
		"a review that only comments":                  {reviews: []model.Review{commented}},
		"a review of the author in other case":         {reviews: []model.Review{reviewBy("DEV", model.AssociationMember)}},
		"a review of an own address":                   {reviews: []model.Review{reviewBy("me@x", model.AssociationMember)}},
		"a stranger and then a member":                 {reviews: []model.Review{reviewBy("eve", model.AssociationNone), reviewBy("ann", model.AssociationMember)}, want: merge.Approval{Route: merge.RouteReview, Login: "ann", Head: sha}},
		"the author and then a member":                 {reviews: []model.Review{reviewBy("dev", model.AssociationMember), reviewBy("ann", model.AssociationMember)}, want: merge.Approval{Route: merge.RouteReview, Login: "ann", Head: sha}},
		"an answer before a review":                    {answered: []string{"bob"}, reviews: []model.Review{reviewBy("ann", model.AssociationMember)}, want: merge.Approval{Route: merge.RouteAnswer, Login: "bob", Head: sha}},
		"an empty reviewer login":                      {reviews: []model.Review{reviewBy("", model.AssociationMember)}},
		"no answer and no review":                      {},
	}

	excluded := merge.Excluded(pullJSON(t, nil), nil, []string{"me", "me@x"})

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, found := merge.FindApproval(sha, one.answered, one.reviews, excluded)

			assert.Equal(t, one.want, got)
			assert.Equal(t, one.want != merge.Approval{}, found)
		})
	}
}

func TestExcluded_HoldsTheOwnNamesTheAuthorAndEachAuthorAndCommitterInLowerCase(t *testing.T) {
	t.Parallel()

	view := pullJSON(t, map[string]any{"author": map[string]any{"login": "Dev"}, "commits": []any{commitJSON("Ada@x", "Ada", "fix", "")}})

	got := merge.Excluded(view, []model.Committer{{Login: "Web-Flow", Email: "Noreply@x"}}, []string{"Me", ""})

	assert.Equal(t, map[string]bool{"dev": true, "ada": true, "ada@x": true, "web-flow": true, "noreply@x": true, "me": true}, got)
}

func TestAssociation_ADecodedReviewKeepsTheAssociationThatTheForgeReports(t *testing.T) {
	t.Parallel()

	var review model.Review

	require.NoError(t, json.Unmarshal([]byte(`{"user":{"login":"ann"},"state":"APPROVED","commit_id":"`+sha+`","author_association":"COLLABORATOR"}`), &review))

	got, found := merge.FindApproval(sha, nil, []model.Review{review}, nil)

	assert.True(t, found)
	assert.Equal(t, merge.RouteReview, got.Route)
}

func TestOwnWork_AnApprovalThatTheMergeReadsLiftsTheRefusal(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		answered []string
		reviews  []model.Review
	}{
		"the answer of a person":           {answered: []string{"ann"}},
		"a review of a member":             {reviews: []model.Review{reviewBy("ann", model.AssociationMember)}},
		"a review of a collaborator":       {reviews: []model.Review{reviewBy("ann", model.AssociationCollaborator)}},
		"a review of the owner":            {reviews: []model.Review{reviewBy("ann", model.AssociationOwner)}},
		"a stranger and then a member":     {reviews: []model.Review{reviewBy("eve", model.AssociationNone), reviewBy("ann", model.AssociationMember)}},
		"the answer of a person with case": {answered: []string{"Ann"}},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t).set(t, ownedPull())
			w.reviews = one.reviews
			req, post := posting(w)
			req.Answered = one.answered
			result := w.run(req)

			assert.Equal(t, merge.Done, result.Stop, all(result))
			require.Len(t, post.found, 1)
			assert.Equal(t, sha, post.found[0].Head, "the poster gets the approval after the guards")
		})
	}
}

func TestOwnWork_AnApprovalThatDoesNotCountLeavesTheRefusal(t *testing.T) {
	t.Parallel()

	stale := reviewBy("ann", model.AssociationMember)
	stale.CommitID = moved
	dismissed := reviewBy("ann", model.AssociationMember)
	dismissed.State = model.ReviewDismissed

	cases := map[string]struct {
		answered []string
		reviews  []model.Review
	}{
		"no approval":                       {},
		"a review of a contributor":         {reviews: []model.Review{reviewBy("eve", model.AssociationContributor)}},
		"a review with no association":      {reviews: []model.Review{reviewBy("eve", "")}},
		"a review of an earlier head":       {reviews: []model.Review{stale}},
		"a dismissed review":                {reviews: []model.Review{dismissed}},
		"a review of an own login in case":  {reviews: []model.Review{reviewBy("ME", model.AssociationOwner)}},
		"a review of a runner":              {reviews: []model.Review{reviewBy("bee-1", model.AssociationCollaborator)}},
		"a review of the writer login":      {reviews: []model.Review{reviewBy("writer", model.AssociationCollaborator)}},
		"a review of a committer":           {reviews: []model.Review{reviewBy("web-flow", model.AssociationMember)}},
		"a review of the author":            {reviews: []model.Review{reviewBy("dev", model.AssociationMember)}},
		"the answer of an own login":        {answered: []string{"me"}},
		"the answer of a runner":            {answered: []string{"bee-1"}},
		"the answer of the writer login":    {answered: []string{"writer"}},
		"the answer of the author":          {answered: []string{"dev"}},
		"the answer of a committer in case": {answered: []string{"Web-Flow"}},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t).set(t, ownedPull())
			w.committers = []model.Committer{{Login: "web-flow"}}
			w.reviews = one.reviews
			req, post := posting(w)
			req.Answered, req.Writer = one.answered, writerNamed("writer")
			result := w.run(req)

			assert.Equal(t, merge.OwnWork, result.Stop, all(result))
			assert.Empty(t, w.writes)
			assert.Empty(t, post.found, "no post for a refused pull request")
		})
	}
}

func TestOwnWork_TheWriterLoginMakesAPullRequestOfTheWriterOwnWork(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"author": map[string]any{"login": "Writer"}})
	req := request()
	req.Writer = writerNamed("writer")

	assert.Equal(t, merge.OwnWork, w.run(req).Stop)
	assert.Empty(t, w.writes)
}

// writerNamed is the read of a writer login that gives the name.
func writerNamed(name string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return name, nil }
}

var errWriterLogin = errors.New("the forge cannot tell who posts")

func TestOwnWork_AFailedReadOfTheWriterLoginRefusesWorkOfOursAndNeverStopsOtherWork(t *testing.T) {
	t.Parallel()

	failing := func(context.Context) (string, error) { return "", errWriterLogin }

	w := newWorld(t).set(t, ownedPull())
	w.reviews = []model.Review{reviewBy("ann", model.AssociationMember)}
	req := request()
	req.Writer = failing
	result := w.run(req)

	assert.Equal(t, merge.Refused, result.Stop, all(result))
	assert.Contains(t, all(result), "the login of the account that posts for beehest could not be read, so the approvers of #5 cannot be told from it")
	assert.Contains(t, all(result), errWriterLogin.Error())
	assert.Empty(t, w.writes)

	w = newWorld(t).set(t, map[string]any{"author": map[string]any{"login": "dev"}})
	req = request()
	req.Writer = failing
	result = w.run(req)

	assert.Equal(t, merge.Done, result.Stop, all(result))
}

func TestOwnWork_ReviewsThatCannotBeReadRefuseWorkOfOursAndNeverMergeIt(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, ownedPull())
	w.fails["Reviews"] = true
	req := request()
	req.Answered = []string{"ann"}
	result := w.run(req)

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, all(result), "the reviews of #5 could not be read, so an approval of its head cannot be found")
	assert.Empty(t, w.writes)
}

func TestOwnWork_AnApprovalOfAPullRequestOfAnotherAuthorGivesItTheReviewStatus(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.reviews = []model.Review{reviewBy("ann", model.AssociationMember)}
	req, post := posting(w)

	assert.Equal(t, merge.Done, w.run(req).Stop)
	require.Len(t, post.found, 1)
	assert.Equal(t, merge.Approval{Route: merge.RouteReview, Login: "ann", Head: sha}, post.found[0])
}

func TestOwnWork_APullRequestOfAnotherAuthorWithNoApprovalGetsNoReviewStatus(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.reviews = []model.Review{reviewBy("eve", model.AssociationNone)}
	req, post := posting(w)

	assert.Equal(t, merge.Done, w.run(req).Stop)
	assert.Equal(t, []merge.Approval{{}}, post.found)
}

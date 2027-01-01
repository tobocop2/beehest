package merge_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func approval(commit string) model.Review {
	return model.Review{User: model.Account{Login: "rev"}, State: model.ReviewApproved, CommitID: commit}
}

func TestRun_AMergedHeadThatIsNotOnTheBaseFailsTheItem(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.behind = true
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason)
	assert.Contains(t, last(result), "is not on main")
	assert.Contains(t, last(result), "ahead by 4, behind by 2", "the refusal prints both counts and not the bare word")
	assert.True(t, w.called("Compare "+sha+" main"))
}

// noHistory is a forge that cannot compare commits: the embedded interface hides Compare.
type noHistory struct{ merge.Forge }

func TestRun_AForgeThatCannotCompareCommitsFailsTheItem(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	result := merge.Run(context.Background(), noHistory{w}, request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "cannot prove that the merge of #5 landed")
	assert.Empty(t, w.writes, "no SetDraft and no MergePR may happen")
}

func TestRun_AMergedHeadThatIsOnTheBasePasses(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop)
	assert.True(t, w.called("Compare "+sha+" main"))
}

func TestRun_AnAncestryThatCannotBeReadFailsTheItem(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.ancestryErr = true
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.TreeProof, result.Reason)
	assert.NotContains(t, last(result), "down", "the error text is not in the refusal")
	assert.Contains(t, last(result), "cannot tell whether")
	assert.Contains(t, result.Lines, "Compare: down", "the error text is in the lines of the run record")
}

func TestRun_AnApprovalOfAnOlderCommitRefusesBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.reviews = []model.Review{approval(moved)}
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "approved "+moved)
	assert.Empty(t, w.writes)
}

func TestRun_AnApprovalThatTheProjectSetsAsideNeitherHoldsNorCountsForTheHead(t *testing.T) {
	t.Parallel()

	older, head := approval(moved), approval(sha)
	head.AuthorAssociation = model.AssociationMember
	older.Aside, head.Aside = true, true

	w := newWorld(t)
	w.reviews = []model.Review{older}
	assert.Equal(t, merge.Done, w.run(request()).Stop)

	w = newWorld(t)
	w.reviews = []model.Review{approval(moved), head}
	assert.Equal(t, merge.Refused, w.run(request()).Stop)
	assert.Empty(t, w.writes)
}

func TestRun_OnlyATrustedApprovalCountsForTheHead(t *testing.T) {
	t.Parallel()

	by := func(association model.Association, listed bool) model.Review {
		review := approval(sha)
		review.AuthorAssociation, review.Listed = association, listed

		return review
	}

	for name, test := range map[string]struct {
		head   model.Review
		counts bool
	}{
		"an owner":                 {by(model.AssociationOwner, false), true},
		"a member":                 {by(model.AssociationMember, false), true},
		"a collaborator":           {by(model.AssociationCollaborator, false), true},
		"a listed account":         {by(model.AssociationNone, true), true},
		"a contributor":            {by(model.AssociationContributor, false), false},
		"a first-time contributor": {by(model.AssociationFirstTimeContributor, false), false},
		"no relation":              {by(model.AssociationNone, false), false},
		"a relation not given":     {by("", false), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t)
			w.reviews = []model.Review{approval(moved), test.head}
			result := w.run(request())

			if test.counts {
				assert.Equal(t, merge.Done, result.Stop)
				assert.Equal(t, []string{"MergePR 5 " + sha}, w.writes)

				return
			}

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Contains(t, last(result), "approved "+moved+", and the head that merges is "+sha)
			assert.Empty(t, w.writes)
		})
	}
}

func TestRun_AnotherApprovalOfTheHeadChangesNothing(t *testing.T) {
	t.Parallel()

	trusted := approval(sha)
	trusted.AuthorAssociation = model.AssociationMember

	for name, reviews := range map[string][]model.Review{
		"alone":                    {approval(sha)},
		"after a trusted approval": {approval(moved), trusted, approval(sha)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t)
			w.reviews = reviews

			assert.Equal(t, merge.Done, w.run(request()).Stop)
		})
	}
}

func TestRun_AnApprovalWithNoCommitRefuses(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.reviews = []model.Review{approval("")}

	assert.Equal(t, merge.Refused, w.run(request()).Stop)
	assert.Empty(t, w.writes)
}

func TestRun_AReviewListThatCannotBeReadRefuses(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.fails["Reviews"] = true

	assert.Equal(t, merge.Refused, w.run(request()).Stop)
	assert.Empty(t, w.writes)
}

func TestRun_AnUnapprovedPullRequestIsNotJudgedByTheCommitGuard(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.reviews = []model.Review{{State: model.ReviewCommented, CommitID: moved}}

	assert.Equal(t, merge.Done, w.run(request()).Stop)
}

func TestRun_ADraftThatWasMergedOrClosedBeforeReadyingStopsBeforeTheWrite(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"MERGED", "CLOSED"} {
		w := newWorld(t).set(t, map[string]any{"isDraft": true})
		later := pullJSON(t, map[string]any{"state": state, "isDraft": true})
		w.later = &later
		req := request()
		req.AllowReady = true
		result := w.run(req)

		assert.Equal(t, merge.Refused, result.Stop, state)
		assert.Contains(t, last(result), state, state)
		assert.Empty(t, w.writes, state)
	}
}

func TestRun_APullRequestThatTurnedDraftBeforeTheMergeCallStopsBeforeIt(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	later := pullJSON(t, map[string]any{"isDraft": true})
	w.later = &later
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "draft")
	assert.Empty(t, merges(w))
}

func TestRun_APullRequestThatWasMergedOrClosedBeforeTheMergeCallStopsBeforeIt(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"MERGED", "CLOSED"} {
		w := newWorld(t)
		later := pullJSON(t, map[string]any{"state": state})
		w.later = &later
		result := w.run(request())

		assert.Equal(t, merge.Refused, result.Stop, state)
		assert.Contains(t, last(result), state, state)
		assert.Empty(t, merges(w), state)
	}
}

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
)

// unnamedForge is an openForge whose text search finds no pull request that names an item.
type unnamedForge struct{ *openForge }

func (unnamedForge) PRList(context.Context, int, ...string) ([]model.PullRequest, error) {
	return nil, nil
}

func TestItemPulls_APullRequestOfThisRepositoryCountsBeforeEveryOneOfAnother(t *testing.T) {
	t.Parallel()

	ours := func(state string) model.PullRequest { return pullIn(7, state, false) }
	other := func(state string) model.PullRequest { return pullIn(66, state, true) }
	noHead, noState := pullIn(8, "OPEN", false), pullIn(8, "OPEN", false)
	noHead.CrossRepository, noState.State = nil, nil

	// number is the answer of the lookup of an open or merged one, and newest is the answer of the lookup in every state.
	for name, tc := range map[string]struct {
		rows           []model.PullRequest
		number, newest int
		numberErr      error
		newestErr      error
	}{
		"an open one beside one":        {rows: []model.PullRequest{other("OPEN"), ours("OPEN")}, number: 7, newest: 7},
		"an open one beside ten":        {rows: append(openForks(60, 10), ours("OPEN")), number: 7, newest: 7},
		"a merged one beside an open":   {rows: []model.PullRequest{other("OPEN"), ours("MERGED")}, number: 7, newest: 7},
		"a merged one beside a merged":  {rows: []model.PullRequest{other("MERGED"), ours("MERGED")}, number: 7, newest: 7},
		"a closed one beside an open":   {rows: []model.PullRequest{other("OPEN"), ours("CLOSED")}, numberErr: forge.ErrNoPull, newest: 7},
		"a closed one beside a closed":  {rows: []model.PullRequest{other("CLOSED"), ours("CLOSED")}, numberErr: forge.ErrNoPull, newest: 7},
		"only an open one of another":   {rows: []model.PullRequest{other("OPEN")}, number: 66, newest: 66},
		"only a merged one of another":  {rows: []model.PullRequest{other("MERGED")}, number: 66, newest: 66},
		"only a closed one of another":  {rows: []model.PullRequest{other("CLOSED")}, numberErr: forge.ErrNoPull, newest: 66},
		"only two open ones of another": {rows: openForks(60, 2), numberErr: errManyPull, newestErr: errManyPull},
		"two open ones here":            {rows: []model.PullRequest{ours("OPEN"), pullIn(8, "OPEN", false)}, numberErr: errManyPull, newestErr: errManyPull},
		"one open one here, twice":      {rows: []model.PullRequest{ours("OPEN"), other("CLOSED"), ours("OPEN")}, number: 7, newest: 7},
		"one of another, twice":         {rows: []model.PullRequest{other("OPEN"), other("OPEN")}, number: 66, newest: 66},
		"none":                          {numberErr: forge.ErrNoPull},
		"no repository of the head":     {rows: []model.PullRequest{ours("OPEN"), noHead}, numberErr: model.ErrHeadUnknown, newestErr: model.ErrHeadUnknown},
		"no state":                      {rows: []model.PullRequest{ours("OPEN"), noState}, numberErr: errNoState, newestErr: errNoState},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newOpenForge()
			f.others = map[string][]model.PullRequest{"bb-1": tc.rows}

			_, number, err := openOver(f).find(t.Context(), "p", "bb-1")

			require.ErrorIs(t, err, tc.numberErr)
			assert.Equal(t, tc.number, number)

			newest, err := anyState(t.Context(), unnamedForge{f}, "bb-1", nil)

			require.ErrorIs(t, err, tc.newestErr)
			assert.Equal(t, tc.newest, newest)
		})
	}
}

func TestItemPulls_TheDraftThatTheRunOpenedIsFoundBesideTheOnesOfOtherRepositories(t *testing.T) {
	t.Parallel()

	for _, count := range []int{1, 10} {
		f := newOpenForge()
		f.others = map[string][]model.PullRequest{"bb-5": openForks(60, count)}

		got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Base: "round-1", Title: "t"})
		require.NoError(t, err)
		require.True(t, got.Created)

		_, number, err := openOver(f).find(t.Context(), "p", "bb-5")
		require.NoError(t, err)
		assert.Equal(t, got.Number, number, "%d of other repositories", count)
	}
}

func TestPreflight_AMergedPullRequestOfTheItemStopsItBesideAnOpenOneOfAnotherRepository(t *testing.T) {
	t.Parallel()

	f := mergedInto(mergedRow(4, "integration/s3"))
	f.listed["open"] = openForks(66, 1)

	result, err := f.over().Preflight(t.Context(), "p", "1115", preflight.Request{ExpectBase: "integration/s3"}, true)

	require.NoError(t, err)
	assert.Equal(t, preflight.Merged, result.Stop)
	assert.Equal(t, []int{4}, f.reads)
}

func TestBatchHost_PullReadsThePullRequestOfThisRepository(t *testing.T) {
	t.Parallel()

	other, closed := pullIn(66, "OPEN", true), pullIn(67, "CLOSED", true)

	got, err := hostOver("", hostForge{state: "OPEN", viewHead: gated, listed: []model.PullRequest{other, {Number: 9}}}, nil).Pull(t.Context(), "p", "item", "o/r", "")
	require.NoError(t, err)
	assert.Equal(t, 9, got.Number)

	got, err = hostOver("", hostForge{listed: []model.PullRequest{other}, closed: []model.PullRequest{closed, {Number: 4}}}, nil).Pull(t.Context(), "p", "item", "o/r", "")
	require.NoError(t, err)
	assert.Equal(t, 4, got.Number, "the closed one of this repository is the pull request of the item")
	assert.True(t, got.Closed)
}

func TestPullsEdit_WritesThePullRequestOfThisRepository(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"], f.forks = 9, openForks(66, 1)
	f.bodies[9], f.bodies[66] = "first", "second"

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Body: "changed"})

	require.NoError(t, err)
	assert.Equal(t, 9, got.Number)
	assert.Equal(t, []string{"body|9|changed"}, f.writes)

	merged := newEditForge()
	merged.merged["bb-1"], merged.forks = 9, openForks(66, 1)

	_, err = openOver(merged).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Body: "changed"})

	require.ErrorIs(t, err, forge.ErrNoPull, "the pull request of the item merged, so none is open")
	assert.Empty(t, merged.writes)
}

func TestPullsReview_PostsOnThePullRequestOfThisRepository(t *testing.T) {
	t.Parallel()

	f := &reviewForge{number: 12, forks: openForks(66, 1), facts: openAt(reviewedHead)}

	_, err := reviewsOver(f).Review(t.Context(), "p", "bb-1", 0, reviewOf(reviewedHead))

	require.NoError(t, err)
	require.Len(t, f.posted, 1)
	assert.Equal(t, 12, f.posted[0].PR)
}

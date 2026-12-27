package main

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
)

// preflightForge answers the pull request read of a preflight with a full row. The owner wrote every pull request, and the read of the author of the
// number failing fails.
type preflightForge struct {
	pullForge

	reads   []int
	body    string
	failing int
}

func (f *preflightForge) Association(_ context.Context, number int) (model.Authored, error) {
	if number == f.failing {
		return model.Authored{}, errFake
	}

	return model.Authored{Association: model.AssociationOwner}, nil
}

func (f *preflightForge) PRView(_ context.Context, pr int, _ ...string) (model.PullRequest, error) {
	f.reads = append(f.reads, pr)

	return model.Decode[model.PullRequest]("test", `{"number":`+strconv.Itoa(pr)+`,"state":"`+f.state+`","isDraft":false,"headRefName":"bb-1","baseRefName":"integration","headRefOid":"abc","labels":[],"assignees":[],"body":"`+f.body+`"}`)
}

// over is the pulls of project p over the forge.
func (f *preflightForge) over() pulls {
	return pulls{
		projects: map[string]config.Project{"p": {}},
		forge:    func(model.Project) (forge.Forge, error) { return f, nil },
	}
}

func (*preflightForge) IssueState(context.Context, int) (string, error) {
	return "", errFake
}

func (*preflightForge) ClosingRefs(context.Context, int) (model.ClosingRefs, error) {
	return model.ClosingRefs{BaseBranch: "main", DefaultBranch: "main"}, nil
}

func (*preflightForge) BranchRef(context.Context, string) (string, bool, error) {
	return "abc", true, nil
}

func TestPulls_PreflightReadsAClosedPullRequestAsAStop(t *testing.T) {
	t.Parallel()

	f := &preflightForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"closed": {{Number: 4}}}, state: "CLOSED"}}

	result, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)

	require.NoError(t, err)
	assert.Equal(t, preflight.Closed, result.Stop)
	assert.Equal(t, []int{4}, f.reads)
}

func TestPulls_PreflightOfAnItemWithManyClosedPullRequestsReadsTheNewestOne(t *testing.T) {
	t.Parallel()

	f := &preflightForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"closed": {{Number: 9}, {Number: 4}}}, state: "CLOSED"}}

	result, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)

	require.NoError(t, err)
	assert.Equal(t, preflight.Closed, result.Stop)
	assert.Equal(t, []int{9}, f.reads, "the forge lists the newest first")
}

func TestPulls_PreflightOfAnItemWithManyOpenPullRequestsStillFails(t *testing.T) {
	t.Parallel()

	f := &preflightForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"open": {{Number: 9}, {Number: 4}}}, state: "OPEN"}}

	_, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)

	require.ErrorIs(t, err, errManyPull)
}

func TestPulls_PreflightPrefersTheOpenPullRequestOverAnOlderClosedOne(t *testing.T) {
	t.Parallel()

	f := &preflightForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"open": {{Number: 8}}, "closed": {{Number: 4}}}, state: "OPEN"}}

	result, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{ExpectBase: "integration", ExpectHead: "abc"}, true)

	require.NoError(t, err)
	assert.Equal(t, []int{8}, f.reads)
	assert.Equal(t, preflight.Refused, result.Stop, "a short head is refused, so the expectation reached the check")
}

func TestPulls_PreflightOfAnItemWithNoPullRequestFindsNothingChanged(t *testing.T) {
	t.Parallel()

	f := &preflightForge{}

	result, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)

	require.NoError(t, err)
	assert.True(t, result.OK())
	assert.Empty(t, f.reads)
}

// closedListFails lets the open and merged lists pass and fails the closed one.
type closedListFails struct {
	preflightForge
}

func (f *closedListFails) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	for i, arg := range args {
		if arg == "--state" && args[i+1] == "closed" {
			return nil, errFake
		}
	}

	return f.preflightForge.PRList(ctx, limit, args...)
}

func TestPulls_PreflightFailsWhenTheClosedListFailsAfterTheOthersFindNothing(t *testing.T) {
	t.Parallel()

	f := &closedListFails{}
	over := pulls{
		projects: map[string]config.Project{"p": {}},
		forge:    func(model.Project) (forge.Forge, error) { return f, nil },
	}

	_, err := over.Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)

	require.ErrorIs(t, err, errFake)
	assert.Contains(t, err.Error(), "find the pull request of item bb-1")
}

func TestPulls_PreflightFailsWhenTheListFailsOrTheProjectIsUnknown(t *testing.T) {
	t.Parallel()

	failing := &preflightForge{pullForge: pullForge{listErr: errFake}}
	_, err := failing.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)
	require.ErrorIs(t, err, errFake)

	_, err = (&preflightForge{}).over().Preflight(t.Context(), "zzz", "bb-1", preflight.Request{}, true)
	require.ErrorIs(t, err, errUnknownProject)
}

// searchForge answers the search for a pull request that names the item, apart from the lists by branch.
type searchForge struct {
	preflightForge

	found    []model.PullRequest
	searched [][]string
}

func (f *searchForge) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	if slices.Contains(args, "--search") {
		f.searched = append(f.searched, args)

		return f.found, nil
	}

	return f.preflightForge.PRList(ctx, limit, args...)
}

func (f *searchForge) run(t *testing.T, item string) preflight.Result {
	t.Helper()

	over := pulls{
		projects: map[string]config.Project{"p": {}},
		forge:    func(model.Project) (forge.Forge, error) { return f, nil },
	}

	result, err := over.Preflight(t.Context(), "p", item, preflight.Request{}, true)
	require.NoError(t, err)

	return result
}

func TestPulls_PreflightFindsAnOpenPullRequestThatNamesTheItemOnAnotherBranch(t *testing.T) {
	t.Parallel()

	f := &searchForge{found: []model.PullRequest{{Number: 31, Title: "Fix the parser", Body: "Closes #7."}}}
	f.state = "OPEN"

	result := f.run(t, "7")

	assert.True(t, result.OK())
	assert.Equal(t, []int{31}, f.reads, "a pull request on a branch that is not the item is the pull request of the item")
	assert.Contains(t, f.searched[0], "open")
}

func TestPulls_PreflightFindsAPullRequestThatNamesAnItemIdInItsTitle(t *testing.T) {
	t.Parallel()

	f := &searchForge{found: []model.PullRequest{{Number: 32, Title: "bb-1: fix the parser"}}}
	f.state = "OPEN"

	f.run(t, "bb-1")

	assert.Equal(t, []int{32}, f.reads)
}

func TestPulls_PreflightIgnoresAPullRequestThatNamesAnotherItemWithTheSameDigits(t *testing.T) {
	t.Parallel()

	f := &searchForge{found: []model.PullRequest{
		{Number: 33, Body: "Closes #70"},
		{Number: 34, Body: "see #7a and bb-17"},
		{Number: 35, Title: "version 7"},
	}}
	f.state = "OPEN"

	result := f.run(t, "7")

	assert.True(t, result.OK(), "#70, #7a and a bare 7 are not the item")
	assert.Empty(t, f.reads)
}

func TestPulls_PreflightSearchesForANamedPullRequestOnlyWhenTheBranchFindsNone(t *testing.T) {
	t.Parallel()

	f := &searchForge{found: []model.PullRequest{{Number: 31, Body: "Closes #7"}}}
	f.state = "OPEN"
	f.listed = map[string][]model.PullRequest{"open": {{Number: 8}}}

	f.run(t, "7")

	assert.Equal(t, []int{8}, f.reads)
	assert.Empty(t, f.searched)
}

// searchFails fails the search for a pull request that names the item.
type searchFails struct {
	preflightForge
}

func (f *searchFails) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	if slices.Contains(args, "--search") {
		return nil, errFake
	}

	return f.preflightForge.PRList(ctx, limit, args...)
}

func TestPulls_PreflightFailsWhenTheSearchFails(t *testing.T) {
	t.Parallel()

	f := &searchFails{}
	over := pulls{
		projects: map[string]config.Project{"p": {}},
		forge:    func(model.Project) (forge.Forge, error) { return f, nil },
	}

	_, err := over.Preflight(t.Context(), "p", "7", preflight.Request{}, true)

	require.ErrorIs(t, err, errFake)
	assert.Contains(t, err.Error(), "search the pull requests that name item 7")
}

func TestPulls_PreflightFindsAnOpenPullRequestThatNamesTheItemBehindAClosedOneOnTheBranch(t *testing.T) {
	t.Parallel()

	f := &searchForge{found: []model.PullRequest{{Number: 31, Body: "Closes #7"}}}
	f.state = "OPEN"
	f.listed = map[string][]model.PullRequest{"closed": {{Number: 5}}}

	f.run(t, "7")

	assert.Equal(t, []int{31}, f.reads, "an old closed pull request on the branch does not hide a live one that names the item")
}

func TestPulls_PreflightFailsWhenTheBranchHasManyMergedPullRequests(t *testing.T) {
	t.Parallel()

	f := &searchForge{}
	f.state = "OPEN"
	f.listed = map[string][]model.PullRequest{"merged": {{Number: 4}, {Number: 5}}}

	_, err := f.over().Preflight(t.Context(), "p", "7", preflight.Request{}, true)

	require.ErrorIs(t, err, errManyPull)
}

func TestPulls_PreflightFindsAnOpenPullRequestThatNamesTheItemBehindAMergedOneOnTheBranch(t *testing.T) {
	t.Parallel()

	f := &searchForge{found: []model.PullRequest{{Number: 31, Body: "Closes #7"}}}
	f.state = "OPEN"
	f.listed = map[string][]model.PullRequest{"merged": {{Number: 4}}}

	f.run(t, "7")

	assert.Equal(t, []int{31}, f.reads)
}

// basedForge answers the list of a state as the forge does: with a base filter in the arguments, only the rows into that base.
// A search for a pull request that names the item finds nothing.
type basedForge struct {
	preflightForge
}

// over is the pulls of project p over the basedForge itself. The over of the embedded forge would hand out the embedded forge, which lists without the base filter.
func (f *basedForge) over() pulls {
	return pulls{
		projects: map[string]config.Project{"p": {}},
		forge:    func(model.Project) (forge.Forge, error) { return f, nil },
	}
}

// mergedInto makes a basedForge whose merged pull requests are the numbers with the base of each, in the order given.
func mergedInto(rows ...model.PullRequest) *basedForge {
	f := &basedForge{}
	f.state = "MERGED"
	f.listed = map[string][]model.PullRequest{"merged": rows}

	return f
}

// mergedRow is a merged pull request with its number and the base it merged into.
func mergedRow(number int, base string) model.PullRequest {
	return model.PullRequest{Number: number, BaseRefName: &base}
}

func (f *basedForge) PRList(_ context.Context, _ int, args ...string) ([]model.PullRequest, error) {
	f.asked = append(f.asked, args)

	state := slices.Index(args, "--state")
	if slices.Contains(args, "--search") {
		return nil, nil
	}

	at := slices.Index(args, "--base")

	var rows []model.PullRequest

	for _, row := range f.listed[args[state+1]] {
		if at >= 0 && *row.BaseRefName != args[at+1] {
			continue
		}

		rows = append(rows, row)
	}

	return rows, nil
}

func TestPulls_PreflightLetsAnItemRunWhoseOnlyMergedPullRequestMergedIntoAnotherBase(t *testing.T) {
	t.Parallel()

	f := mergedInto(mergedRow(4, "integration/s2"))

	result, err := f.over().Preflight(t.Context(), "p", "1115", preflight.Request{ExpectBase: "integration/s3"}, true)

	require.NoError(t, err)
	assert.True(t, result.OK())
	assert.Empty(t, f.reads, "the pull request into the other base is not read")
}

func TestPulls_PreflightStopsAnItemForAMergedPullRequestIntoTheRoundBaseBesideOneIntoAnother(t *testing.T) {
	t.Parallel()

	f := mergedInto(mergedRow(9, "integration/s2"), mergedRow(4, "integration/s3"))

	result, err := f.over().Preflight(t.Context(), "p", "1115", preflight.Request{ExpectBase: "integration/s3"}, true)

	require.NoError(t, err)
	assert.Equal(t, preflight.Merged, result.Stop)
	assert.Equal(t, []int{4}, f.reads, "the merge into the other base does not hide the one into the round base")
}

func TestPulls_PreflightFindsTheMergedPullRequestOfAStackedItemInTheBranchOfItsParentAndInTheBase(t *testing.T) {
	t.Parallel()

	request := preflight.Request{ExpectBase: "integration/s3", StackedOn: "1100"}

	for name, tc := range map[string]struct {
		rows  []model.PullRequest
		reads []int
	}{
		"into the branch of the parent": {rows: []model.PullRequest{mergedRow(9, "integration/s2"), mergedRow(4, "1100")}, reads: []int{4}},
		"into the base":                 {rows: []model.PullRequest{mergedRow(9, "integration/s2"), mergedRow(5, "integration/s3")}, reads: []int{5}},
		"into neither":                  {rows: []model.PullRequest{mergedRow(9, "integration/s2")}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := mergedInto(tc.rows...)

			result, err := f.over().Preflight(t.Context(), "p", "1115", request, true)

			require.NoError(t, err)
			assert.Equal(t, tc.reads == nil, result.OK())
			assert.Equal(t, tc.reads, f.reads)
		})
	}
}

func TestPulls_PreflightThatNamesNoBaseListsTheMergedPullRequestsOfEveryBase(t *testing.T) {
	t.Parallel()

	f := mergedInto(mergedRow(4, "integration/s2"))

	result, err := f.over().Preflight(t.Context(), "p", "1115", preflight.Request{}, true)

	require.NoError(t, err)
	assert.Equal(t, preflight.Merged, result.Stop)
	assert.Equal(t, []int{4}, f.reads)
}

func TestPulls_PreflightFindsTheOpenPullRequestOfTheItemWhateverItsBase(t *testing.T) {
	t.Parallel()

	f := mergedInto()
	f.state = "OPEN"
	f.listed = map[string][]model.PullRequest{"open": {mergedRow(8, "integration/s2")}}

	result, err := f.over().Preflight(t.Context(), "p", "1115", preflight.Request{ExpectBase: "integration/s3"}, true)

	require.NoError(t, err)
	assert.Equal(t, 8, result.Pull.Number, "the open lookup has no base filter, so an open pull request into another base still claims the item")
	assert.Equal(t, []int{8}, f.reads)
}

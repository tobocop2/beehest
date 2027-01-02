package roundintegration_test

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundintegration"
)

const (
	round = "integration/s1"
	trunk = "integration/r1"
)

var errForge = errors.New("the forge failed")

// world is a forge that answers the lookup (found), the list of merged pull requests (merged) and the view of a given number (view), and records each write.
// As the real forge does, it refuses a lookup that fills its limit.
type world struct {
	found, merged          []model.PullRequest
	view                   model.PullRequest
	listed                 [][]string
	created                []model.NewPull
	bodies                 []string
	failView, failFind     error
	failMerged, failCreate error
	failBody, failTitle    error
	titles, order          []string
	nextPR                 int
	viewedWith             []string

	// noCommits makes the round branch hold no commit that the trunk lacks, and branchGone makes it missing on the remote.
	// failRef and failAhead fail the read of the branch and the count of its commits. compared holds the arguments of each count, and refRead counts the reads of the branch.
	noCommits, branchGone bool
	failRef, failAhead    error
	compared              []string
	refRead               int
}

func (w *world) PRView(_ context.Context, _ int, fields ...string) (model.PullRequest, error) {
	w.viewedWith = fields

	return w.view, w.failView
}

func (w *world) PRList(_ context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	w.listed = append(w.listed, args)

	if slices.Contains(args, "merged") {
		return w.merged, w.failMerged
	}

	if len(w.found) >= limit {
		return nil, errors.New("the list fills its limit")
	}

	return w.found, w.failFind
}

func (w *world) CreatePR(_ context.Context, req model.NewPull) (int, error) {
	w.created = append(w.created, req)

	return w.nextPR, w.failCreate
}

func (w *world) SetBody(_ context.Context, _ int, body string) error {
	w.bodies = append(w.bodies, body)
	w.order = append(w.order, "body")

	return w.failBody
}

func (w *world) SetTitle(_ context.Context, _ int, title string) error {
	if w.failTitle != nil {
		return w.failTitle
	}

	w.titles = append(w.titles, title)
	w.order = append(w.order, "title")

	return nil
}

func (w *world) BranchRef(context.Context, string) (string, bool, error) {
	w.refRead++

	return "tip", !w.branchGone, w.failRef
}

func (w *world) CommitsAhead(_ context.Context, base, head string) (int, error) {
	w.compared = append(w.compared, "base="+base+" head="+head)

	if w.noCommits {
		return 0, w.failAhead
	}

	return 3, w.failAhead
}

func text(s string) *string { return &s }

func pull(number int, state string) model.PullRequest {
	return model.PullRequest{Number: number, State: text(state), CrossRepository: new(bool)}
}

// otherPull is a pull request whose head is in another repository.
func otherPull(number int, state string) model.PullRequest {
	other := true

	return model.PullRequest{Number: number, State: text(state), CrossRepository: &other}
}

func TestRun_APullRequestOfAnotherRepositoryIsNotTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		found []model.PullRequest
		want  int
	}{
		"beside the open one":   {found: []model.PullRequest{otherPull(66, "OPEN"), pull(5, "OPEN")}, want: 5},
		"beside the merged one": {found: []model.PullRequest{otherPull(66, "OPEN"), pull(4, "MERGED")}, want: 4},
		"alone":                 {found: []model.PullRequest{otherPull(66, "OPEN")}, want: 21},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := &world{found: tc.found, merged: []model.PullRequest{item(7, "Fix it", "x")}, nextPR: 21}

			got, err := roundintegration.Run(t.Context(), w, request())

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.PR)
		})
	}

	_, err := roundintegration.Run(t.Context(), &world{found: []model.PullRequest{{Number: 5, State: text("OPEN")}}}, request())

	require.ErrorIs(t, err, model.ErrHeadUnknown)
}

func TestRun_TheSearchAsksInWhichRepositoryTheHeadIs(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		req  roundintegration.Request
		want string
	}{
		"with no title": {req: request(), want: "number,state,body,isCrossRepository"},
		"with a title":  {req: titledRequest(), want: "number,state,body,isCrossRepository,title"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := &world{found: []model.PullRequest{pull(5, "OPEN")}}

			_, err := roundintegration.Run(t.Context(), w, tc.req)

			require.NoError(t, err)
			assert.Equal(t, []string{"--state", "all", "--head", round, "--base", trunk, "--json", tc.want}, w.listed[0])
		})
	}
}

func TestRun_FindsTheIntegrationPullRequestBesideAHundredOfAnotherRepository(t *testing.T) {
	t.Parallel()

	w := &world{}
	for number := range 100 {
		w.found = append(w.found, otherPull(number+100, "OPEN"))
	}

	w.found = append(w.found, pull(5, "OPEN"))

	got, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Equal(t, 5, got.PR)
}

func item(number int, title, branch string) model.PullRequest {
	return model.PullRequest{Number: number, Title: title, HeadRefName: text(branch), State: text("MERGED")}
}

// repo is the repository of the pull requests of a test.
const repo = "acme/tools"

func request() roundintegration.Request {
	return roundintegration.Request{Base: round, Into: trunk, Label: "made-by-beehest", Repo: repo}
}

func TestRun_FindsTheOpenPullRequestBeforeAMergedOneAndWritesItsBody(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{pull(4, "MERGED"), pull(5, "OPEN")}, merged: []model.PullRequest{item(7, "Fix it", "12")}}

	got, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 5, State: "OPEN"}, got)
	require.Len(t, w.bodies, 1)
	assert.Contains(t, w.bodies[0], "| #7 | Fix it |")
	assert.Contains(t, w.bodies[0], "- Refs #12")
	assert.Empty(t, w.created)
}

func TestRun_ATitleThatMatchesAForbiddenPatternIsNotCopiedIntoTheBody(t *testing.T) {
	t.Parallel()

	for name, found := range map[string][]model.PullRequest{"an open pull request": {pull(5, "OPEN")}, "a new one": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := &world{found: found, merged: []model.PullRequest{item(7, "Fix the sync of Acme", "12"), item(8, "Fix it", "13")}, nextPR: 21}
			req := request()
			req.Forbid = []*regexp.Regexp{regexp.MustCompile(`(?i)acme`)}

			_, err := roundintegration.Run(t.Context(), w, req)

			require.NoError(t, err)

			var body string

			if found == nil {
				require.Len(t, w.created, 1)
				body = w.created[0].Body
			} else {
				require.Len(t, w.bodies, 1)
				body = w.bodies[0]
			}

			assert.NotContains(t, body, "Acme")
			assert.Contains(t, body, "| #7 | (title not copied) |")
			assert.Contains(t, body, "| #8 | Fix it |")
			assert.Contains(t, body, "- Refs #12")
		})
	}
}

func TestRun_ReportsAMergedPullRequestAndLeavesItsBodyAlone(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{pull(4, "MERGED")}}

	got, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 4, State: "MERGED"}, got)
	assert.Empty(t, w.bodies)
	assert.Len(t, w.listed, 1)
}

func TestRun_AnOpenOnlySearchPassesAMergedPullRequestAndOpensANewOne(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{pull(4, "MERGED")}, nextPR: 8}
	req := request()
	req.OpenOnly = true

	got, err := roundintegration.Run(t.Context(), w, req)

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 8, State: "OPEN"}, got, "the merged pull request is of an earlier round")
	assert.Len(t, w.created, 1)
}

func TestRun_UsesTheGivenNumberAndSearchesForNoOther(t *testing.T) {
	t.Parallel()

	w := &world{view: pull(0, "OPEN")}
	req := request()
	req.PR = 9

	got, err := roundintegration.Run(t.Context(), w, req)

	require.NoError(t, err)
	assert.Equal(t, 9, got.PR)
	assert.Equal(t, []string{"number", "state", "body"}, w.viewedWith)
	assert.Len(t, w.listed, 1)
	assert.Contains(t, w.listed[0], "merged")
}

func TestRun_AGivenPullRequestWithNoStateIsUnknownAndKeepsItsBody(t *testing.T) {
	t.Parallel()

	w := &world{view: model.PullRequest{}}
	req := request()
	req.PR = 9

	got, err := roundintegration.Run(t.Context(), w, req)

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 9, State: roundintegration.StateUnknown}, got)
	assert.Empty(t, w.bodies)
}

func TestRun_OpensTheDraftWithTheLabelAndTheMergedRowsWhenNoneExists(t *testing.T) {
	t.Parallel()

	w := &world{merged: []model.PullRequest{item(7, "Fix it", "x")}, nextPR: 21}

	got, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 21, State: "OPEN"}, got)
	require.Len(t, w.created, 1)
	assert.Equal(t, model.NewPull{Head: round, Base: trunk, Title: "Integration round s1", Body: w.created[0].Body, Label: "made-by-beehest"}, w.created[0])
	assert.Contains(t, w.created[0].Body, "| #7 | Fix it |")
}

func TestRun_ABranchWithNoCommitThatTheTrunkLacksOpensNoPullRequestAndIsEmpty(t *testing.T) {
	t.Parallel()

	w := &world{noCommits: true, nextPR: 21}

	got, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 0, State: roundintegration.StateEmpty}, got)
	assert.Empty(t, w.created, "no pull request opens")
	assert.Empty(t, w.bodies)
	assert.Equal(t, []string{"base=" + trunk + " head=" + round}, w.compared, "the count asks for the commits of the round branch that the trunk lacks")
}

func TestRun_ABranchWithCommitsIsCountedOnceThenOpensTheDraft(t *testing.T) {
	t.Parallel()

	w := &world{nextPR: 21}

	got, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 21, State: "OPEN"}, got)
	assert.Len(t, w.compared, 1)
	assert.Len(t, w.created, 1)
}

func TestRun_APullRequestThatExistsIsNeverCountedWhateverTheBranchHolds(t *testing.T) {
	t.Parallel()

	given := request()
	given.PR = 12

	cases := map[string]struct {
		w   *world
		req roundintegration.Request
		got roundintegration.Result
	}{
		"found_open":    {&world{noCommits: true, found: []model.PullRequest{pull(12, "OPEN")}}, request(), roundintegration.Result{PR: 12, State: "OPEN"}},
		"found_merged":  {&world{noCommits: true, found: []model.PullRequest{pull(12, "MERGED")}}, request(), roundintegration.Result{PR: 12, State: "MERGED"}},
		"given_open":    {&world{noCommits: true, view: pull(12, "OPEN")}, given, roundintegration.Result{PR: 12, State: "OPEN"}},
		"given_closed":  {&world{noCommits: true, view: pull(12, "CLOSED")}, given, roundintegration.Result{PR: 12, State: "CLOSED"}},
		"gone_and_open": {&world{branchGone: true, found: []model.PullRequest{pull(12, "OPEN")}}, request(), roundintegration.Result{PR: 12, State: "OPEN"}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := roundintegration.Run(t.Context(), c.w, c.req)

			require.NoError(t, err)
			assert.Equal(t, c.got, got)
			assert.Empty(t, c.w.compared)
			assert.Zero(t, c.w.refRead)
			assert.Empty(t, c.w.created)
		})
	}
}

func TestRun_ABranchThatIsNotOnTheRemoteOpensNothingAndSaysToPushIt(t *testing.T) {
	t.Parallel()

	w := &world{branchGone: true, nextPR: 21}

	_, err := roundintegration.Run(t.Context(), w, request())

	var refusal *forge.Error

	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, forge.CodeRefused, refusal.Code)
	require.ErrorContains(t, err, round)
	require.ErrorContains(t, err, "Push the branch first")
	assert.Empty(t, w.created)
	assert.Empty(t, w.compared, "a missing branch is not counted")
}

func TestRun_AFailedReadOfTheBranchOrOfItsCommitsOpensNothingAndGivesNoPushAdvice(t *testing.T) {
	t.Parallel()

	cases := map[string]*world{
		"the_branch_read": {failRef: errForge, nextPR: 21},
		"the_count":       {failAhead: errForge, nextPR: 21},
	}

	for name, w := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := roundintegration.Run(t.Context(), w, request())

			require.ErrorIs(t, err, errForge)
			assert.NotContains(t, err.Error(), "Push")
			assert.Empty(t, w.created)
		})
	}
}

func TestRun_WritesNothingWhenTheBodyIsAlreadyTheOneTheMergedPullRequestsGive(t *testing.T) {
	t.Parallel()

	merged := []model.PullRequest{item(7, "Fix it", "x")}
	open := pull(5, "OPEN")
	open.Body = roundintegration.Body(repo, round, trunk, merged)
	w := &world{found: []model.PullRequest{open}, merged: merged}

	_, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Empty(t, w.bodies)
}

func TestRun_TheListOfMergedPullRequestsIsAskedForTheRoundBranch(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{{Number: 7, State: text("OPEN"), Body: "old", CrossRepository: new(bool)}}}

	_, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)

	var asked []string

	for _, args := range w.listed {
		if slices.Contains(args, "merged") {
			asked = args
		}
	}

	require.NotEmpty(t, asked, "the merged list was read")
	at := slices.Index(asked, "--base")
	require.GreaterOrEqual(t, at, 0, "the merged list is filtered by a base")
	assert.Equal(t, round, asked[at+1], "the base is the round branch, so no other pull request of the repository is listed")
}

func TestRun_AFullListOfMergedPullRequestsIsARefusalAndWritesNothing(t *testing.T) {
	t.Parallel()

	full := make([]model.PullRequest, 100)
	w := &world{found: []model.PullRequest{pull(5, "OPEN")}, merged: full}

	_, err := roundintegration.Run(t.Context(), w, request())

	require.ErrorIs(t, err, roundintegration.ErrFullList)
	assert.Empty(t, w.bodies)
}

func TestRun_AFailedListOfMergedPullRequestsBeforeANewPullRequestOpensNothing(t *testing.T) {
	t.Parallel()

	w := &world{failMerged: errForge}

	_, err := roundintegration.Run(t.Context(), w, request())

	require.ErrorIs(t, err, errForge)
	assert.Empty(t, w.created, "no pull request is opened when the list of merged pull requests is not known")
	assert.Len(t, w.compared, 1, "the branch held commits, so the failure came from the merged list")
}

func TestRun_AFailedCallIsAnErrorAndWritesNothing(t *testing.T) {
	t.Parallel()

	open := []model.PullRequest{pull(5, "OPEN")}
	given := request()
	given.PR = 5

	cases := map[string]struct {
		w   *world
		req roundintegration.Request
	}{
		"the_lookup":      {&world{failFind: errForge}, request()},
		"the_view":        {&world{failView: errForge}, given},
		"the_merged_list": {&world{found: open, failMerged: errForge}, request()},
		"the_open_call":   {&world{failCreate: errForge}, request()},
		"the_body_write":  {&world{found: open, merged: []model.PullRequest{item(7, "t", "x")}, failBody: errForge}, request()},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := roundintegration.Run(t.Context(), c.w, c.req)

			require.ErrorIs(t, err, errForge)
		})
	}
}

func TestBody_ListsItemsApartFromSyncsAndNamesEachIssueOnce(t *testing.T) {
	t.Parallel()

	merged := []model.PullRequest{
		item(9, "Pipe | title", "12"),
		item(3, "First", "12"),
		item(4, "Sync", "sync/"+round+"/abc12345"),
		item(5, "Other round", "sync/integration/s10/abc"),
		item(6, "Ends in digits", "fix-34"),
		{Number: 8, Title: "No branch"},
	}

	body := roundintegration.Body(repo, round, trunk, merged)

	assert.Contains(t, body, "Round s1 collects the item pull requests merged into integration/s1.")
	assert.Contains(t, body, "## Pull requests merged into this branch (5 pull requests)")
	assert.Less(t, strings.Index(body, "| #3 |"), strings.Index(body, "| #9 |"))
	assert.Contains(t, body, `| #9 | Pipe \| title |`)
	assert.Contains(t, body, "## Syncs with the trunk (1 pull request)\n\n#4")
	assert.Equal(t, 1, strings.Count(body, "- Refs #12"))
	assert.NotContains(t, body, "#34")
}

func TestBody_ARoundWithNoItemsSaysSo(t *testing.T) {
	t.Parallel()

	body := roundintegration.Body(repo, round, trunk, nil)

	assert.Contains(t, body, "No item pull request has merged into this branch yet.")
	assert.NotContains(t, body, "## Syncs")
	assert.NotContains(t, body, "## Issues")
}

func TestBody_ManySyncsAreNumberedOnOneLine(t *testing.T) {
	t.Parallel()

	merged := []model.PullRequest{item(4, "s", "sync/"+round+"/a"), item(6, "s", "sync/"+round+"/b")}

	assert.Contains(t, roundintegration.Body(repo, round, trunk, merged), "## Syncs with the trunk (2 pull requests)\n\n#4, #6")
}

// titled is a pull request that is open with the title and the body that it has now.
func titled(number int, title, body string) model.PullRequest {
	return model.PullRequest{Number: number, State: text("OPEN"), Title: title, Body: body, CrossRepository: new(bool)}
}

func titledRequest() roundintegration.Request {
	req := request()
	req.Title = "Round s1: {count} merged"

	return req
}

func syncPull(number int) model.PullRequest {
	return item(number, "merge the trunk", "sync/"+round+"/"+strconv.Itoa(number))
}

func TestRun_WritesTheBodyThenTheTitleWithTheCountOfItemsAndNoSync(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "Round s1: 1 merged", "old")}, merged: []model.PullRequest{item(7, "Fix it", "12"), item(8, "Fix more", "13"), syncPull(9)}}

	got, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 5, State: "OPEN"}, got)
	assert.Equal(t, []string{"body", "title"}, w.order)
	assert.Equal(t, []string{"Round s1: 2 merged"}, w.titles)
	assert.Contains(t, w.listed[0][len(w.listed[0])-1], "title", "the lookup asks for the title now")
}

func TestRun_WritesNoTitleWhenTheTitleIsAlreadyTheCount(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "Round s1: 1 merged", "")}, merged: []model.PullRequest{item(7, "Fix it", "12")}}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.NoError(t, err)
	assert.Empty(t, w.titles)
}

func TestRun_WritesTheLowerCountWhenAMemberLeftTheMergedList(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "Round s1: 3 merged", "old")}, merged: []model.PullRequest{item(7, "Fix it", "12"), item(8, "Fix more", "13")}}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.NoError(t, err)
	assert.Equal(t, []string{"Round s1: 2 merged"}, w.titles)
}

func TestRun_OverwritesATitleThatSomebodyEditedByHand(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "My own words", "old")}, merged: []model.PullRequest{item(7, "Fix it", "12")}}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.NoError(t, err)
	assert.Equal(t, []string{"Round s1: 1 merged"}, w.titles)
}

func TestRun_CountsAPullRequestThatRevertsAnotherAsOneMergedPullRequest(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "Round s1: 1 merged", "old")}, merged: []model.PullRequest{item(7, "Fix it", "12"), item(8, `Revert "Fix it"`, "revert-12")}}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.NoError(t, err)
	assert.Equal(t, []string{"Round s1: 2 merged"}, w.titles)
}

func TestRun_WritesNoTitleAndAsksForNoTitleWhenTheRequestHasNoTitleText(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "Integration round s1", "")}, merged: []model.PullRequest{item(7, "Fix it", "12")}}

	_, err := roundintegration.Run(t.Context(), w, request())

	require.NoError(t, err)
	assert.Empty(t, w.titles)
	assert.NotContains(t, w.listed[0][len(w.listed[0])-1], "title")

	byNumber := &world{view: titled(0, "Integration round s1", "")}
	req := request()
	req.PR = 9

	_, err = roundintegration.Run(t.Context(), byNumber, req)

	require.NoError(t, err)
	assert.Equal(t, []string{"number", "state", "body"}, byNumber.viewedWith)
	assert.Empty(t, byNumber.titles)
}

func TestRun_AsksForTheTitleOfAGivenNumberWhenTheRequestHasTitleText(t *testing.T) {
	t.Parallel()

	w := &world{view: titled(0, "old", "")}
	req := titledRequest()
	req.PR = 9

	_, err := roundintegration.Run(t.Context(), w, req)

	require.NoError(t, err)
	assert.Equal(t, []string{"number", "state", "body", "title"}, w.viewedWith)
	assert.Equal(t, []string{"Round s1: 0 merged"}, w.titles, "no pull request merged yet is a count of 0")
}

func TestRun_OpensThePullRequestWithTheTitleOfTheMembersThatMerged(t *testing.T) {
	t.Parallel()

	empty := &world{nextPR: 8}
	three := &world{nextPR: 8, merged: []model.PullRequest{item(7, "a", "1"), item(8, "b", "2"), item(9, "c", "3"), syncPull(10)}}

	for _, w := range []*world{empty, three} {
		_, err := roundintegration.Run(t.Context(), w, titledRequest())
		require.NoError(t, err)
	}

	assert.Equal(t, "Round s1: 0 merged", empty.created[0].Title)
	assert.Equal(t, "Round s1: 3 merged", three.created[0].Title)
	assert.Empty(t, three.titles, "the title is made at the opening, not written after it")
}

func TestRun_AnotherPlaceholderIsRefusedBeforeAnyReadOrWrite(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"Round {name}", "{count} of {total}", "{}"} {
		w := &world{found: []model.PullRequest{titled(5, "old", "")}}
		req := request()
		req.Title = bad

		_, err := roundintegration.Run(t.Context(), w, req)

		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "{count}", "the error names the placeholder that is allowed")
		assert.Empty(t, w.listed, bad)
		assert.Empty(t, w.created, bad)
		assert.Empty(t, w.order, bad)
	}
}

func TestRun_AStrayBraceAndAnyNumberOfCountPlaceholdersAreAllowed(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "old", "")}, merged: []model.PullRequest{item(7, "a", "1")}}
	req := request()
	req.Title = "{count} of {count} { open"

	_, err := roundintegration.Run(t.Context(), w, req)

	require.NoError(t, err)
	assert.Equal(t, []string{"1 of 1 { open"}, w.titles)
}

func TestRun_AFailedTitleWriteIsAnErrorAndTheNextRunCountsAgain(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "Round s1: 0 merged", "")}, merged: []model.PullRequest{item(7, "a", "1")}, failTitle: errForge}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.ErrorIs(t, err, errForge)

	w.failTitle = nil
	w.merged = append(w.merged, item(8, "b", "2"))

	_, err = roundintegration.Run(t.Context(), w, titledRequest())

	require.NoError(t, err)
	assert.Equal(t, []string{"Round s1: 2 merged"}, w.titles)
}

func TestRun_ARefusalOfANotOwnPullRequestReachesTheCaller(t *testing.T) {
	t.Parallel()

	refusal := &model.NotAuthorError{Reason: "its author is someone else"}
	w := &world{found: []model.PullRequest{titled(5, "old", "")}, failTitle: refusal}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	var got *model.NotAuthorError

	require.ErrorAs(t, err, &got)
}

func TestRun_AFailedBodyWriteWritesNoTitle(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{titled(5, "old", "old body")}, failBody: errForge}

	_, err := roundintegration.Run(t.Context(), w, titledRequest())

	require.ErrorIs(t, err, errForge)
	assert.Empty(t, w.titles)
}

func TestRun_AMergedPullRequestAndAFullListKeepTheTitle(t *testing.T) {
	t.Parallel()

	closed := &world{found: []model.PullRequest{pull(4, "MERGED")}}

	_, err := roundintegration.Run(t.Context(), closed, titledRequest())

	require.NoError(t, err)
	assert.Empty(t, closed.titles)

	full := &world{found: []model.PullRequest{titled(5, "old", "")}}
	for n := range 100 {
		full.merged = append(full.merged, item(n+1, "x", "1"))
	}

	_, err = roundintegration.Run(t.Context(), full, titledRequest())

	require.ErrorIs(t, err, roundintegration.ErrFullList)
	assert.Empty(t, full.titles)
}

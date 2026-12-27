package forgetest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/ifacetest"
	"github.com/tobocop2/beehest/internal/model"
)

var errDown = errors.New("down")

// recorder is a Reporter that keeps the failures instead of failing the test.
type recorder struct {
	failures []string
}

func (*recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// memForge serves pull request 7. wrong changes the body; down fails every call.
type memForge struct {
	wrong     bool
	down      bool
	wrongGone bool
	noFields  bool
	noURL     bool
	dropped   string
	extra     bool
	wrongPR   bool
	// holeAccepted makes the typed read answer a pull request with no head instead of an error.
	holeAccepted bool
	// wrongHole makes the typed read of such a pull request fail with an error that does not name the missing field.
	wrongHole bool
	// emptyOn names the read that answers an empty value and no error.
	emptyOn string
	// ignoresBase makes the list of open pull requests answer every pull request whatever base it is asked for.
	ignoresBase bool
	// allElsewhere makes the list of open pull requests say that every head is in another repository. headsUnsaid makes it leave out where the heads are.
	allElsewhere, headsUnsaid bool
	// holeListed makes the list answer a pull request with no head branch instead of an error.
	holeListed bool
	// holeDropped makes the list answer the error of a pull request with no head branch and leave the pull request out.
	holeDropped bool
	// closingDropsElsewhere makes the closing read of pull request 7 leave out the issue of another repository.
	closingDropsElsewhere bool
	// closingNil makes the closing read of a pull request that closes none answer nil lists.
	closingNil bool
	// issueAlwaysOpen makes the state read answer OPEN for a closed issue.
	issueAlwaysOpen bool
	// movesNothing makes the merge that deletes the branch succeed and move no child. movesWrong makes it move the other pull request instead of the child.
	movesNothing, movesWrong bool
	// shifts records which pull request the merge that deletes the branch moved onto the base. A forge with none has moved nothing yet.
	shifts *shifts
}

// shifts is the one pull request that the merge moved.
type shifts struct{ moved int }

// fresh gives a forge its own record of the pull request that the merge moves.
func fresh(m memForge) memForge {
	m.shifts = &shifts{}

	return m
}

// pullOfMove is the typed read of a pull request of the child move. The child is on the branch of its parent and the other pull request is on OtherBase, until the merge moves one onto the base.
func (m memForge) pullOfMove(pr int) model.PullFacts {
	facts := forgetest.SevenFacts()
	facts.Number = pr
	facts.Base = forgetest.ParentBranch

	if pr == forgetest.StaysPull {
		facts.Base = forgetest.OtherBase
	}

	if m.shifts != nil && m.shifts.moved == pr {
		facts.Base = forgetest.SevenBase
	}

	return facts
}

func (m memForge) fail() error {
	if m.down {
		return errDown
	}

	return nil
}

func (m memForge) Reviews(context.Context, int) ([]model.Review, error) {
	return []model.Review{{User: model.Account{Login: forgetest.SevenReviewer}, State: model.ReviewApproved}}, m.fail()
}

func (m memForge) PRBody(context.Context, int) (string, error) {
	if m.wrong {
		return "wrong", nil
	}

	return forgetest.SevenBody, m.fail()
}

func (m memForge) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	return model.PullRequest{Title: forgetest.SevenTitle}, m.fail()
}

func (m memForge) PullRead(_ context.Context, pr int) (model.PullFacts, error) {
	if holes := map[int]string{
		forgetest.NoHeadPull: "head", forgetest.NoStatePull: "state", forgetest.NoBasePull: "base",
		forgetest.NoDraftPull: "draft", forgetest.NoLabelsPull: "labels", forgetest.NoAssigneesPull: "assignees",
	}; holes[pr] != "" {
		if m.holeAccepted {
			return model.PullFacts{Number: pr}, nil
		}

		if m.wrongHole {
			return model.PullFacts{}, errors.New("the read is bad")
		}

		return model.PullFacts{}, &model.IncompletePull{Facts: model.PullFacts{Number: pr}, Missing: []string{holes[pr]}}
	}

	if pr == forgetest.ChildPull || pr == forgetest.StaysPull {
		return m.pullOfMove(pr), m.fail()
	}

	return forgetest.SevenFacts(), m.fail()
}

// OpenPulls serves the open pull requests that the suite describes: pull request 7 on main and another on dev.
func (m memForge) OpenPulls(_ context.Context, base string) ([]model.OpenPull, error) {
	if base == forgetest.HoleBase {
		if m.holeListed {
			return []model.OpenPull{{Number: forgetest.OtherPull, Base: base, CrossRepository: new(bool)}}, m.fail()
		}

		hole := model.OpenPull{Number: forgetest.OtherPull, Base: base, CrossRepository: new(bool)}
		if m.holeDropped {
			return nil, hole.Check()
		}

		return []model.OpenPull{hole}, hole.Check()
	}

	var kept []model.OpenPull

	for _, pull := range []model.OpenPull{forgetest.SevenOpen(), forgetest.OtherOpen()} {
		if base == "" || m.ignoresBase || pull.Base == base {
			pull.CrossRepository = m.head()
			kept = append(kept, pull)
		}
	}

	return kept, m.fail()
}

// head is whether the head of a listed pull request is in another repository, or nil when the list leaves it out.
func (m memForge) head() *bool {
	if m.headsUnsaid {
		return nil
	}

	elsewhere := m.allElsewhere

	return &elsewhere
}

func (m memForge) ItemFields() []string {
	if m.noFields {
		return nil
	}

	return []string{"branch", "head_sha", "pr", "author"}
}

func (m memForge) Item(context.Context, int) (map[string]string, error) {
	if err := m.fail(); err != nil {
		return nil, err
	}

	got := map[string]string{}

	for _, name := range m.ItemFields() {
		got[name] = "value of " + name
	}

	got["pr"] = "7"
	if m.wrongPR {
		got["pr"] = "8"
	}

	delete(got, m.dropped)

	if m.extra {
		got["undeclared"] = "x"
	}

	return got, nil
}

func TestCheckItem_AcceptsAForgeThatReturnsTheDeclaredFields(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItem(r, memForge{})
	assert.Empty(t, r.failures)
}

func TestCheckItem_FailsAForgeThatDropsADeclaredField(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItem(r, memForge{dropped: "author"})
	assert.Equal(t, []string{`Item: want a value for the declared field "author", got map[branch:value of branch head_sha:value of head_sha pr:7]`}, r.failures)
}

func TestCheckItem_FailsAForgeThatReturnsAnUndeclaredField(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItem(r, memForge{extra: true})
	assert.Equal(t, []string{`Item: got the field "undeclared", which ItemFields does not declare ([branch head_sha pr author])`}, r.failures)
}

func TestCheckItem_FailsAForgeThatReturnsAnotherNumber(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItem(r, memForge{wrongPR: true})
	assert.Equal(t, []string{`Item: want pr "7", got "8"`}, r.failures)
}

func TestCheckItem_ReportsAnErrorOfAForge(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItem(r, memForge{down: true})
	assert.Equal(t, []string{"Item: unexpected error: down"}, r.failures)
}

func TestCheckItem_FailsAForgeThatDeclaresNoFieldButReturnsOne(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItem(r, memForge{noFields: true})
	assert.Equal(t, []string{`Item: got the field "pr", which ItemFields does not declare ([])`}, r.failures)
}

func (m memForge) CloneURL() string {
	if m.noURL {
		return ""
	}

	return "https://example.test/owner/name.git"
}

func TestCheckCloneURL_AcceptsAForgeThatNamesAURL(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckCloneURL(r, memForge{})
	assert.Empty(t, r.failures)
}

func TestCheckCloneURL_FailsAForgeThatNamesNone(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckCloneURL(r, memForge{noURL: true})
	assert.Equal(t, []string{"CloneURL: want the URL to clone the repository from, got none"}, r.failures)
}

func TestCheckItemFields_AcceptsAForgeThatDeclaresFields(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItemFields(r, memForge{})
	assert.Empty(t, r.failures)
}

func TestCheckItemFields_FailsAForgeThatDeclaresNone(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckItemFields(r, memForge{noFields: true})
	assert.Equal(t, []string{"ItemFields: want at least one declared field, got none"}, r.failures)
}

func (m memForge) PRList(context.Context, int, ...string) ([]model.PullRequest, error) {
	return []model.PullRequest{{Number: forgetest.Seven}}, m.fail()
}

func (m memForge) BranchPulls(context.Context, string) ([]model.PullRequest, error) {
	return []model.PullRequest{{Number: forgetest.Seven}}, m.fail()
}

func (m memForge) SearchPulls(context.Context, string) ([]model.PullRequest, error) {
	return []model.PullRequest{{Number: forgetest.Seven}}, m.fail()
}

func (m memForge) PullCounts(context.Context, int) (commits, files int, err error) {
	return forgetest.SevenCommits, forgetest.SevenFiles, m.fail()
}

func (m memForge) Committers(context.Context, int) ([]model.Committer, error) {
	return make([]model.Committer, forgetest.SevenCommits), m.fail()
}

func (m memForge) PRChecks(context.Context, int) ([]model.Check, error) {
	return []model.Check{{Name: forgetest.SevenCheck, Bucket: model.CheckPass, State: "SUCCESS"}}, m.fail()
}

func (m memForge) OpenChangeRequests(context.Context, int) ([]model.ChangeRequest, error) {
	return nil, m.fail()
}

func (m memForge) UnresolvedThreads(context.Context, int) ([]model.ReviewThread, error) {
	return nil, m.fail()
}

func (m memForge) ReviewThreads(context.Context, int) ([]model.Thread, error) {
	return nil, m.fail()
}

func (m memForge) StackID(context.Context, int) (string, error) { return "", m.fail() }

func (m memForge) ExistingReview(context.Context, int) ([]string, error) { return nil, m.fail() }

func (m memForge) Overlap(context.Context, model.OverlapRequest) (model.Overlap, error) {
	return model.Overlap{}, m.fail()
}

func (m memForge) Comments(context.Context, int) ([]model.Comment, error) {
	return []model.Comment{{ID: 1, Body: forgetest.SevenComment}}, m.fail()
}

func (m memForge) ReviewComments(context.Context, int) ([]model.Comment, error) {
	return []model.Comment{{Body: forgetest.SevenInline}}, m.fail()
}

func (m memForge) Search(context.Context, model.SearchRequest) ([]int, error) {
	return []int{forgetest.Seven}, m.fail()
}

func (m memForge) DefaultBranch(context.Context) (string, error) {
	return forgetest.DefaultBranch, m.fail()
}

func (m memForge) IssueState(_ context.Context, number int) (string, error) {
	if m.emptyOn == "IssueState" {
		return "", nil
	}

	if err := m.fail(); err != nil {
		return "", err
	}

	if number == forgetest.ClosedIssue && !m.issueAlwaysOpen {
		return forgetest.IssueClosed, nil
	}

	return forgetest.IssueOpen, nil
}

func (m memForge) ClosingRefs(_ context.Context, pr int) (model.ClosingRefs, error) {
	if m.emptyOn == "ClosingRefs" {
		return model.ClosingRefs{}, nil
	}

	if err := m.fail(); err != nil {
		return model.ClosingRefs{}, err
	}

	refs := forgetest.NoClosingRefs()
	if pr == forgetest.Seven {
		refs = forgetest.SevenClosingRefs()
	}

	if m.closingDropsElsewhere {
		refs.Elsewhere = []model.IssueRef{}
	}

	if m.closingNil && pr == forgetest.NoClosingPull {
		refs.Issues, refs.Elsewhere = nil, nil
	}

	return refs, nil
}

func (m memForge) BranchRef(_ context.Context, branch string) (string, bool, error) {
	if branch == forgetest.SevenBranch {
		return forgetest.SevenTip, true, m.fail()
	}

	return "", m.wrongGone, m.fail()
}

func (m memForge) Title(context.Context, int) (string, error) {
	return forgetest.SevenTitle, m.fail()
}

func (m memForge) OwnPulls(context.Context, string) ([]model.OwnPull, error) {
	return []model.OwnPull{{Number: forgetest.Seven}}, m.fail()
}

func (m memForge) CheckNotStarted(context.Context, string) (bool, error) { return false, m.fail() }

func (m memForge) PostComment(context.Context, int, string) error { return m.fail() }

func (m memForge) SetDraft(context.Context, int, bool) error { return m.fail() }

func (m memForge) MergePR(context.Context, int, string) error { return m.fail() }

// MergeAndDeleteBranch moves the child of the parent onto the base, or nothing, or the other pull request, as the forge is set.
func (m memForge) MergeAndDeleteBranch(_ context.Context, pr int, _ string) error {
	if m.shifts != nil && pr == forgetest.ParentPull && !m.movesNothing {
		m.shifts.moved = forgetest.ChildPull

		if m.movesWrong {
			m.shifts.moved = forgetest.StaysPull
		}
	}

	return m.fail()
}

func (m memForge) CreateBranch(context.Context, string, string) error { return m.fail() }

func (m memForge) SetBase(context.Context, int, string) error { return m.fail() }

func (m memForge) SetBody(context.Context, int, string) error { return m.fail() }

func (m memForge) SetTitle(context.Context, int, string) error { return m.fail() }

func (m memForge) CanWriteCI(context.Context) (model.CIWrite, error) {
	return model.CIWriteYes, m.fail()
}

func TestCheckForgeReads_ReportsAMissingBranchThatReadsAsPresent(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{wrongGone: true}))
	assert.Contains(t, r.failures, "missing branch: got [ true], want [ false]")
}

func TestCheckForgeReads_FailsAForgeThatReturnsAWrongBody(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{}))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{wrong: true}))
	assert.Contains(t, r.failures, "body: got wrong, want Closes #5")

	r = &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{down: true}))
	assert.Contains(t, r.failures, "Reviews: unexpected error: down")
}

func TestCheckForgeReads_FailsAForgeThatAnswersAPullRequestWithNoStateHeadOrBase(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckPullHoles(r, memForge{holeAccepted: true})
	assert.ElementsMatch(t, []string{
		"PullRead of a pull request with no head: want an IncompletePull that names it, got <nil>",
		"PullRead of a pull request with no state: want an IncompletePull that names it, got <nil>",
		"PullRead of a pull request with no base: want an IncompletePull that names it, got <nil>",
		"PullRead of a pull request with no draft: want an IncompletePull that names it, got <nil>",
		"PullRead of a pull request with no labels: want an IncompletePull that names it, got <nil>",
		"PullRead of a pull request with no assignees: want an IncompletePull that names it, got <nil>",
	}, r.failures)
}

func TestCheckForgeReads_FailsAForgeThatNamesTheWrongMissingField(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckPullHoles(r, memForge{wrongHole: true})
	assert.Len(t, r.failures, 6)
}

func TestPRList_ReturnsTheOpenPullRequestsOfABase(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckOpenPulls(r, memForge{})
	assert.Empty(t, r.failures)

	pulls, err := memForge{}.OpenPulls(t.Context(), forgetest.OtherBase)
	require.NoError(t, err)
	assert.Equal(t, []model.OpenPull{forgetest.OtherOpen()}, pulls)

	r = &recorder{}
	forgetest.CheckOpenPulls(r, memForge{ignoresBase: true})
	assert.Equal(t, []string{
		`OpenPulls of the base "empty": got [7 11], want []`,
		`OpenPulls of the base "main": got [7 11], want [7]`,
		`OpenPulls of the base "dev": got [7 11], want [11]`,
	}, r.failures)

	for text, wrong := range map[string]memForge{"in another repository: true": {allElsewhere: true}, "in another repository: no answer": {headsUnsaid: true}} {
		r = &recorder{}
		forgetest.CheckOpenPulls(r, wrong)
		require.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], text)
	}

	r = &recorder{}
	forgetest.CheckOpenHole(r, memForge{holeListed: true})
	assert.Equal(t, []string{"OpenPulls of a pull request with no branch: want an IncompletePull that names it, got <nil>"}, r.failures)

	r = &recorder{}
	forgetest.CheckOpenHole(r, memForge{holeDropped: true})
	assert.Equal(t, []string{"OpenPulls of a pull request with no branch: want the list to hold the pull request with the error, got []"}, r.failures)

	r = &recorder{}
	forgetest.CheckOpenPulls(r, memForge{down: true})
	assert.Contains(t, r.failures, "OpenPulls: unexpected error: down")
}

func TestPRClosing_ReturnsTheIssuesAPullRequestCloses(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckClosingRefs(r, memForge{})
	assert.Empty(t, r.failures)

	refs, err := memForge{}.ClosingRefs(t.Context(), forgetest.Seven)
	require.NoError(t, err)
	assert.Equal(t, []int{forgetest.SevenClosing}, refs.Issues)
	assert.Equal(t, []model.IssueRef{forgetest.SevenClosingElsewhere}, refs.Elsewhere)

	r = &recorder{}
	forgetest.CheckClosingRefs(r, memForge{closingDropsElsewhere: true})
	assert.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "ClosingRefs of a pull request that closes two issues")

	r = &recorder{}
	forgetest.CheckClosingRefs(r, memForge{closingNil: true})
	assert.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "ClosingRefs of a pull request that closes none")

	r = &recorder{}
	forgetest.CheckClosingRefs(r, memForge{down: true})
	assert.Contains(t, r.failures, "ClosingRefs: unexpected error: down")
}

func TestIssueState_ReturnsOpenOrClosed(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckIssueState(r, memForge{})
	assert.Empty(t, r.failures)

	state, err := memForge{}.IssueState(t.Context(), forgetest.ClosedIssue)
	require.NoError(t, err)
	assert.Equal(t, forgetest.IssueClosed, state)

	r = &recorder{}
	forgetest.CheckIssueState(r, memForge{issueAlwaysOpen: true})
	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "IssueState of a closed issue")

	r = &recorder{}
	forgetest.CheckIssueState(r, memForge{down: true})
	assert.Contains(t, r.failures, "IssueState: unexpected error: down")
}

func TestCheckForgeReads_RunsTheIssueStateCheckOnEveryAdapter(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{}))
	assert.Empty(t, r.failures, "a forge that answers the state of an issue right passes the whole read suite")

	r = &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{issueAlwaysOpen: true}))
	require.Len(t, r.failures, 1, "the read suite fails a forge that reads a closed issue as open")
	assert.Contains(t, r.failures[0], "IssueState of a closed issue")
}

func TestCheckForgeReads_RunsTheClosingIssueCheckOnEveryAdapter(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{}))
	assert.Empty(t, r.failures, "a forge that answers the closing issues right passes the whole read suite")

	r = &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{closingDropsElsewhere: true}))
	require.Len(t, r.failures, 1, "the read suite fails a forge that drops the closing issue of another repository")
	assert.Contains(t, r.failures[0], "ClosingRefs of a pull request that closes two issues")
}

func TestCheckForgeFails_AcceptsAForgeThatErrorsEverywhereAndFailsOneThatDoesNot(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeFails(r, memForge{down: true})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckForgeFails(r, memForge{})
	assert.Contains(t, r.failures, "Overlap: want an error from a failed command, got none")
}

// TestCheckForgeFails_RunsEveryMethodOfTheForgeThatTakesArguments reads the method list of forge.Forge and fails when a method has no failed-command case.
// A new read added to the interface must be added to the suite, or to the two methods that take no call to the forge.
func TestCheckForgeFails_RunsEveryMethodOfTheForgeThatTakesArguments(t *testing.T) {
	t.Parallel()

	noCall := map[string]bool{"ItemFields": true, "CloneURL": true}
	ran := map[string]bool{}

	for _, name := range forgetest.FailedCommandMethods() {
		ran[name] = true
	}

	declared, err := ifacetest.Methods([]string{"../forge.go"}, "Forge", "Syncer", "Statuses", "AssigneeReads", "ReadyReads", "AlertReads", "MergedPullsRead")
	require.NoError(t, err)

	for _, name := range declared {
		if !noCall[name] {
			assert.True(t, ran[name], "the forge method %s has no failed-command case", name)
		}
	}

	for name := range ran {
		assert.Contains(t, declared, name, "a failed-command case runs %s, which no forge interface has", name)
	}

	writers, err := ifacetest.Methods([]string{"../forge.go"}, "Opener", "Stacker", "Reviewer")
	require.NoError(t, err)

	for _, name := range writers {
		assert.False(t, ran[name], "Opener, Stacker and Reviewer only write and are left out, but %s has a case", name)
	}
}

// TestCheckForgeFails_AMethodThatReadsAnErrorAsAnEmptyAnswerFailsTheCase fails the one read the issue names and checks that the case names it.
func TestCheckForgeFails_AMethodThatReadsAnErrorAsAnEmptyAnswerFailsTheCase(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"ClosingRefs", "IssueState"} {
		r := &recorder{}
		forgetest.CheckForgeFails(r, memForge{down: true, emptyOn: name})
		assert.Contains(t, r.failures, name+": want an error from a failed command, got none")
	}
}

// memOptional serves the assignee read and the ready-mark read. down fails the call.
type memOptional struct{ down bool }

func (m memOptional) IssueAssignees(context.Context, string, int) ([]string, error) {
	if m.down {
		return nil, errDown
	}

	return nil, nil
}

func (m memOptional) ReadyMarks(context.Context, int) ([]string, error) {
	if m.down {
		return nil, errDown
	}

	return nil, nil
}

func TestCheckAssigneeReadsFailAndCheckReadyReadsFail_AcceptAnErrorAndRefuseAnEmptyList(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckAssigneeReadsFail(r, memOptional{down: true})
	forgetest.CheckReadyReadsFail(r, memOptional{down: true})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckAssigneeReadsFail(r, memOptional{})
	assert.Equal(t, []string{"IssueAssignees: want an error from a failed command, got none"}, r.failures)

	r = &recorder{}
	forgetest.CheckReadyReadsFail(r, memOptional{})
	assert.Equal(t, []string{"ReadyMarks: want an error from a failed command, got none"}, r.failures)
}

// memSyncer serves the Syncer rules. wrong changes the answers; down fails every call.
type memSyncer struct {
	wrong bool
	down  bool
}

func (m memSyncer) CommitsAhead(context.Context, string, string) (int, error) {
	if m.down {
		return 0, errDown
	}

	if m.wrong {
		return 0, nil
	}

	return forgetest.SyncAhead, nil
}

func (m memSyncer) MergeBranch(context.Context, string, string) (string, error) {
	if m.down {
		return "", errDown
	}

	if m.wrong {
		return "", nil
	}

	return forgetest.SyncMerge, nil
}

func TestCheckSyncer_AcceptsRightAnswersAndFailsWrongOnes(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckSyncer(r, memSyncer{})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckSyncer(r, memSyncer{wrong: true})
	assert.Contains(t, r.failures, "commits ahead: got 0, want 3")
	assert.Contains(t, r.failures, `merge commit: got , want 89abcdef0123456789abcdef0123456789abcdef`)

	r = &recorder{}
	forgetest.CheckSyncer(r, memSyncer{down: true})
	assert.Contains(t, r.failures, "CommitsAhead: unexpected error: down")
	assert.Contains(t, r.failures, "MergeBranch: unexpected error: down")
}

func TestCheckSyncerFails_AcceptsASyncerThatErrorsEverywhereAndFailsOneThatDoesNot(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckSyncerFails(r, memSyncer{down: true})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckSyncerFails(r, memSyncer{})
	assert.Contains(t, r.failures, "CommitsAhead: want an error from a failed command, got none")
	assert.Contains(t, r.failures, "MergeBranch: want an error from a failed command, got none")
}

// memStatuses serves the Statuses rules. wrong changes the answers; down fails every call.
type memStatuses struct {
	wrong bool
	down  bool
}

func (m memStatuses) PostStatus(context.Context, model.CommitStatus) error {
	if m.down {
		return errDown
	}

	return nil
}

func (m memStatuses) ReadStatuses(context.Context, string, string) ([]model.PostedStatus, error) {
	if m.down {
		return nil, errDown
	}

	if m.wrong {
		return nil, nil
	}

	return []model.PostedStatus{{CommitStatus: model.CommitStatus{State: model.StatusSuccess, Description: "the gate passed"}}}, nil
}

func (m memStatuses) Protection(context.Context, string) (model.Protection, error) {
	if m.down {
		return model.Protection{}, errDown
	}

	if m.wrong {
		return model.Protection{}, nil
	}

	return model.Protection{
		PullRequest: true, RequiredStatuses: []string{forgetest.StatusGate, forgetest.StatusReview}, Approvals: forgetest.StatusApprovals, ThreadResolution: true, DismissStale: true,
	}, nil
}

func TestCheckStatuses_AcceptsRightAnswersAndFailsWrongOnes(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckStatuses(r, memStatuses{})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckStatuses(r, memStatuses{wrong: true})
	assert.Contains(t, r.failures, "statuses of the gate: got [], want [success the gate passed]")
	assert.Contains(t, r.failures, "protection: got {false [] 0 false false}, want {true [beehest/gate beehest/review] 2 true true}")

	r = &recorder{}
	forgetest.CheckStatuses(r, memStatuses{down: true})
	assert.Contains(t, r.failures, "PostStatus: unexpected error: down")
	assert.Contains(t, r.failures, "ReadStatuses: unexpected error: down")
	assert.Contains(t, r.failures, "Protection: unexpected error: down")
}

func TestCheckStatusesFails_AcceptsAStatusesThatErrorsEverywhereAndFailsOneThatDoesNot(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckStatusesFails(r, memStatuses{down: true})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckStatusesFails(r, memStatuses{})
	assert.Contains(t, r.failures, "PostStatus: want an error from a failed command, got none")
	assert.Contains(t, r.failures, "ReadStatuses: want an error from a failed command, got none")
	assert.Contains(t, r.failures, "Protection: want an error from a failed command, got none")
}

func TestTestForge_RunsBothSuitesOnAFactory(t *testing.T) {
	t.Parallel()

	forgetest.TestForge(t, func(t *testing.T, broken bool) forge.Forge {
		t.Helper()

		return fresh(memForge{down: broken})
	})
}

func TestTestForgeHoles_RunsTheHoleChecksOnAFactory(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeHoles(t, func(t *testing.T, broken bool) forge.Forge {
		t.Helper()

		return memForge{down: broken}
	})
}

func TestTestForgeWith_RunsTheSuiteWithTheFixtureOfTheFactory(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeWith(t, func(t *testing.T, broken bool) (forge.Forge, forgetest.Fixture) {
		t.Helper()

		return fresh(memForge{down: broken}), forgetest.Fake()
	})
}

func TestTestForgeWith_RunsNoMoveCheckForAFixtureWithNoParent(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeWith(t, func(t *testing.T, broken bool) (forge.Forge, forgetest.Fixture) {
		t.Helper()

		fx := forgetest.Fake()
		fx.Parent = 0

		return memForge{down: broken, movesNothing: true}, fx
	})
}

func TestCheckForgeReads_FailsAForgeWhoseMergeThatDeletesTheBranchMovesNoChild(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{movesNothing: true}))
	assert.Equal(t, []string{
		"base of the child after the merge that deletes its branch: got parent, want main",
	}, r.failures, "a call that succeeds and moves no child is a failure")
}

func TestCheckForgeReads_FailsAForgeWhoseMergeThatDeletesTheBranchMovesTheWrongPullRequest(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, fresh(memForge{movesWrong: true}))
	assert.Equal(t, []string{
		"base of the child after the merge that deletes its branch: got parent, want main",
		"base of the other pull request after the merge: got main, want dev",
	}, r.failures, "a call that moves another pull request is a failure")
}

func TestCheckForgeReads_FailsAForgeWhoseChildIsNotOnTheBranchBeforeTheMerge(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, memForge{shifts: &shifts{moved: forgetest.ChildPull}})
	assert.Equal(t, []string{"base of the child before the merge: got main, want parent"}, r.failures, "the fixture must serve the child on the branch")
}

// strayList is a forge whose search finds another pull request only.
type strayList struct{ memForge }

func (strayList) Search(context.Context, model.SearchRequest) ([]int, error) { return []int{99}, nil }

func TestCheckForgeReads_FailsAListThatLacksThePullRequest(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckForgeReads(r, strayList{fresh(memForge{})})
	assert.Equal(t, []string{"searched numbers: got [99], want a list that holds 7"}, r.failures)
}

func TestFixture_FactsFollowTheFixtureAndNotTheConstants(t *testing.T) {
	t.Parallel()

	fx := forgetest.Fake()
	fx.Pull, fx.Tip, fx.Issue = 31, "ffffffffffffffffffffffffffffffffffffffff", 44

	facts := fx.Facts()
	assert.Equal(t, 31, facts.Number)
	assert.Equal(t, fx.Tip, facts.Head)
	assert.Equal(t, []model.IssueLink{{Number: 44}}, facts.Links)
	assert.Equal(t, forgetest.SevenFacts(), forgetest.Fake().Facts())
}

// memThreads serves the thread rules. bug names the one fault that it has, and an empty bug is a right forge: down fails every call, noThreads serves none,
// dropsReply leaves the reply out of the open thread, projectsAll lists the resolved thread as open, alwaysChanged reports each resolve as a change,
// acceptsUnknown resolves an id that is no thread, and acceptsMany reads a pull request with more than 100 threads.
type memThreads struct {
	bug      string
	resolved *bool
}

func newThreads(bug string) memThreads { return memThreads{bug: bug, resolved: new(bool)} }

func (m memThreads) ReviewThreads(_ context.Context, pr int) ([]model.Thread, error) {
	switch {
	case m.bug == "down":
		return nil, errDown
	case m.bug == "noThreads":
		return []model.Thread{}, nil
	case pr == forgetest.ManyThreadsPull && m.bug != "acceptsMany":
		return nil, errors.New("more than 100 threads")
	}

	open := model.Thread{
		ID: forgetest.ThreadOpen, Resolved: *m.resolved, Path: forgetest.ThreadPath, Line: forgetest.ThreadLine,
		Comments: []model.ThreadNote{{Text: forgetest.ThreadOpenText}, {Text: forgetest.ThreadReplyText}},
	}
	if m.bug == "dropsReply" {
		open.Comments = open.Comments[:1]
	}

	done := model.Thread{ID: forgetest.ThreadDone, Resolved: true, Comments: []model.ThreadNote{{Text: forgetest.ThreadDoneText}}}

	return []model.Thread{open, done}, nil
}

func (m memThreads) UnresolvedThreads(ctx context.Context, pr int) ([]model.ReviewThread, error) {
	threads, err := m.ReviewThreads(ctx, pr)
	if err != nil {
		return nil, err
	}

	if m.bug == "projectsAll" {
		for i := range threads {
			threads[i].Resolved = false
		}
	}

	return forge.OpenThreads(threads), nil
}

func (m memThreads) ResolveThread(ctx context.Context, pr int, thread string) (bool, error) {
	threads, err := m.ReviewThreads(ctx, pr)
	if err != nil {
		return false, err
	}

	if _, known := threadWithID(threads, thread); !known && m.bug != "acceptsUnknown" {
		return false, errors.New("no such thread")
	}

	if thread != forgetest.ThreadOpen {
		return false, nil
	}

	was := *m.resolved
	*m.resolved = true

	return !was || m.bug == "alwaysChanged", nil
}

func threadWithID(threads []model.Thread, id string) (model.Thread, bool) {
	for _, thread := range threads {
		if thread.ID == id {
			return thread, true
		}
	}

	return model.Thread{}, false
}

// Further methods of forge.PullReads that the thread rules never call.
func (memThreads) Reviews(context.Context, int) ([]model.Review, error) { return nil, errDown }

func (memThreads) PRBody(context.Context, int) (string, error) { return "", errDown }

func (memThreads) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	return model.PullRequest{}, errDown
}

func (memThreads) PRList(context.Context, int, ...string) ([]model.PullRequest, error) {
	return nil, errDown
}

func (memThreads) PRChecks(context.Context, int) ([]model.Check, error) { return nil, errDown }

func (memThreads) OpenChangeRequests(context.Context, int) ([]model.ChangeRequest, error) {
	return nil, errDown
}

func (memThreads) StackID(context.Context, int) (string, error) { return "", errDown }

func (memThreads) ExistingReview(context.Context, int) ([]string, error) { return nil, errDown }

func (memThreads) Overlap(context.Context, model.OverlapRequest) (model.Overlap, error) {
	return model.Overlap{}, errDown
}

func TestForge_ReviewThreadsReadsEveryThreadWithItsComments(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckThreadReads(r, newThreads(""))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckThreadReads(r, newThreads("dropsReply"))
	assert.Contains(t, r.failures, `comments of the open thread: got [please rename this], want [please rename this renamed]`)

	r = &recorder{}
	forgetest.CheckThreadReads(r, newThreads("noThreads"))
	assert.Contains(t, r.failures, "thread ids: got [], want [101 102]")

	r = &recorder{}
	forgetest.CheckThreadReads(r, newThreads("down"))
	assert.Contains(t, r.failures, "ReviewThreads: unexpected error: down")
}

func TestForge_UnresolvedThreadsIsTheOpenPartOfReviewThreads(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckThreadProjection(r, newThreads(""))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckThreadProjection(r, newThreads("projectsAll"))
	assert.Contains(t, r.failures, "the number of unresolved threads: got 2, want 1")

	r = &recorder{}
	forgetest.CheckThreadProjection(r, newThreads("down"))
	assert.Contains(t, r.failures, "UnresolvedThreads: unexpected error: down")
}

func TestForge_ResolveThreadResolvesAnOpenThreadOnceAndReportsNoChangeTheSecondTime(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckThreadResolve(r, newThreads(""))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckThreadResolve(r, newThreads("alwaysChanged"))
	assert.Contains(t, r.failures, "the second resolve changed the thread: got true, want false")

	r = &recorder{}
	forgetest.CheckThreadResolve(r, newThreads("down"))
	assert.Contains(t, r.failures, "ResolveThread of the open thread: unexpected error: down")
}

func TestForge_ResolveThreadRefusesAnIdThatIsNoThreadOfThePullRequest(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckThreadUnknown(r, newThreads(""))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckThreadUnknown(r, newThreads("acceptsUnknown"))
	assert.Contains(t, r.failures, "ResolveThread of an id that is no thread: want an error from a failed command, got none")
}

func TestForge_ReviewThreadsAndResolveThreadFailWhenTheCommandFails(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckThreadsFail(r, newThreads("down"))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckThreadsFail(r, newThreads(""))
	assert.Contains(t, r.failures, "ReviewThreads: want an error from a failed command, got none")
	assert.Contains(t, r.failures, "ResolveThread: want an error from a failed command, got none")
}

func TestForge_ResolveThreadOnAPullRequestWithMoreThanOneHundredThreadsIsRefused(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckThreadsMany(r, newThreads(""))
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckThreadsMany(r, newThreads("acceptsMany"))
	assert.Contains(t, r.failures, "ReviewThreads of a pull request with more than 100 threads: want an error from a failed command, got none")
	assert.Contains(t, r.failures, "ResolveThread on a pull request with more than 100 threads: want an error from a failed command, got none")
}

// memTags is a repository with the labels bug and Docs and the milestone v1, and issue seven that has all three. mode makes it wrong:
// dropsMilestone reads no milestone, acceptsUnknown takes a name that the repository lacks, and down fails every call.
type memTags struct{ mode string }

func (m memTags) Tags(context.Context, int) (model.Tags, error) {
	switch m.mode {
	case "down":
		return model.Tags{}, errDown
	case "dropsMilestone":
		return model.Tags{Labels: []string{"bug", "Docs"}}, nil
	}

	return model.Tags{Labels: []string{"bug", "Docs"}, Milestone: "v1"}, nil
}

func (m memTags) Require(_ context.Context, labels []string, milestone string) error {
	if m.mode == "down" {
		return errDown
	}

	if m.mode == "acceptsUnknown" {
		return nil
	}

	for _, name := range labels {
		if !strings.EqualFold(name, "bug") && !strings.EqualFold(name, "Docs") {
			return errors.New("no such label")
		}
	}

	if milestone != "" && milestone != "v1" {
		return errors.New("no such milestone")
	}

	return nil
}

func (m memTags) AddLabels(ctx context.Context, _ int, names []string) error {
	return m.Require(ctx, names, "")
}

func (m memTags) RemoveLabels(context.Context, int, []string) error {
	if m.mode == "down" {
		return errDown
	}

	return nil
}

func (m memTags) SetMilestone(ctx context.Context, _ int, title string) error {
	return m.Require(ctx, nil, title)
}

func TestTagger_BothAdaptersAnswerTheSameWayToTheSameCalls(t *testing.T) {
	t.Parallel()

	// The adapters cannot be imported here, so this test proves the suite on a right fake and on wrong ones.
	// Each adapter runs the same checks against its own server in its own tests.
	for name, check := range map[string]func(forgetest.Reporter, forge.Tagger){
		"read": forgetest.CheckTagsRead, "refuse": forgetest.CheckTagsRefuse, "write": forgetest.CheckTagsWrite,
	} {
		r := &recorder{}
		check(r, memTags{})
		assert.Empty(t, r.failures, name)
	}

	r := &recorder{}
	forgetest.CheckTagsRead(r, memTags{mode: "dropsMilestone"})
	assert.Contains(t, r.failures[0], "the tags of issue seven: got")

	r = &recorder{}
	forgetest.CheckTagsRead(r, memTags{mode: "down"})
	assert.Contains(t, r.failures, "Tags: unexpected error: down")

	r = &recorder{}
	forgetest.CheckTagsRefuse(r, memTags{mode: "acceptsUnknown"})
	assert.Len(t, r.failures, 4, "a repository that takes a name that it lacks fails each refusal check")

	r = &recorder{}
	forgetest.CheckTagsWrite(r, memTags{mode: "down"})
	assert.Len(t, r.failures, 3)

	r = &recorder{}
	forgetest.CheckTagsFail(r, memTags{})
	assert.Len(t, r.failures, 5, "a forge that answers each call is no failing forge")

	r = &recorder{}
	forgetest.CheckTagsFail(r, memTags{mode: "down"})
	assert.Empty(t, r.failures, "a forge whose every call fails is the forge that the check wants")
}

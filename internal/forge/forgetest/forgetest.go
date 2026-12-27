// Package forgetest holds the conformance suite for forge.Forge. An adapter test runs the suite against the adapter with a fake command line.
// Every new forge backend must call the suite from its tests.
package forgetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const pageSize = 10

// Reporter is the part of testing.T the suite uses. A test of the suite passes a recorder to see a failure.
type Reporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// Factory returns a new forge over a fake that serves the pull request that Seven describes. When broken is true, every command fails.
type Factory func(t *testing.T, broken bool) forge.Forge

// SevenReviewer, SevenBody and SevenTitle describe pull request 7, which the fake behind a Factory serves.
const (
	Seven = 7
	// SevenIssue is the number of the issue that the body of pull request 7 links.
	SevenIssue    = 5
	SevenReviewer = "alice"
	SevenBody     = "Closes #5"
	SevenTitle    = "Add the adapters"
	SevenCheck    = "build"
	// SevenCommits and SevenFiles are the counts the fake serves for pull request 7.
	SevenCommits = 2
	SevenFiles   = 3
	// SevenState, SevenBase and SevenAssignee are the state, base branch and assignee that the fake serves for pull request 7. Its author is SevenReviewer and its head is SevenTip.
	SevenState    = "OPEN"
	SevenBase     = "main"
	SevenAssignee = "bob"
	// SevenHold is the one label that the typed read of pull request 7 gives, and SevenAsked the login that was asked to review it. Pull request 7 is a draft, and its body links issue 5.
	SevenHold  = "hold"
	SevenAsked = "carol"
	// NoHeadPull, NoStatePull, NoBasePull, NoDraftPull, NoLabelsPull and NoAssigneesPull are the pull requests that the fake serves with no head commit, no state, no base branch,
	// no draft flag, no label list and no assignee list. The typed read of each must be a *model.IncompletePull that names the field, never a partial answer.
	NoHeadPull      = 8
	NoStatePull     = 9
	NoBasePull      = 10
	NoDraftPull     = 11
	NoLabelsPull    = 12
	NoAssigneesPull = 13
)

// The pull requests of the child move. ParentPull is open on SevenBase with ParentBranch as its head branch. ChildPull is open on ParentBranch, and StaysPull is open on OtherBase.
// A merge of ParentPull that deletes its head branch must leave ChildPull on SevenBase and StaysPull on OtherBase.
const (
	ParentPull   = 15
	ChildPull    = 16
	StaysPull    = 17
	ParentBranch = "parent"
)

// The open pull requests that the fake serves, with the base that each is on: OtherPull is on OtherBase. A list of HoleBase holds a pull request with no head branch,
// which the typed list read reports as a *model.IncompletePull that names the branch, and still lists. SevenLabel is the one label of pull request 7.
const (
	OtherPull  = 11
	OtherBase  = "dev"
	HoleBase   = "hole"
	EmptyBase  = "empty"
	SevenLabel = "round"
)

// What the closing read serves. Pull request 7 closes issue SevenClosing of its own repository and SevenClosingElsewhere of another one. NoClosingPull closes none.
const (
	SevenClosing                         = 12
	SevenClosingElsewhere model.IssueRef = "other-org/other-repo#3"
	NoClosingPull                        = 14
)

// What the issue read serves. Issue SevenIssue is open and ClosedIssue is closed.
const (
	ClosedIssue = 6
	IssueOpen   = "OPEN"
	IssueClosed = "CLOSED"
)

// SevenClosingRefs is the closing read of pull request 7 as every forge gives it.
func SevenClosingRefs() model.ClosingRefs {
	return model.ClosingRefs{BaseBranch: SevenBase, DefaultBranch: DefaultBranch, Issues: []int{SevenClosing}, Elsewhere: []model.IssueRef{SevenClosingElsewhere}}
}

// NoClosingRefs is the closing read of a pull request that closes no issue. Both lists are empty and never nil.
func NoClosingRefs() model.ClosingRefs {
	return model.ClosingRefs{BaseBranch: SevenBase, DefaultBranch: DefaultBranch, Issues: []int{}, Elsewhere: []model.IssueRef{}}
}

// SevenOpen is pull request 7 as the typed list read gives it.
func SevenOpen() model.OpenPull {
	return model.OpenPull{Number: Seven, Branch: SevenBranch, Base: SevenBase, Author: SevenReviewer, Title: SevenTitle, Labels: []string{SevenLabel}, ReviewDecision: "APPROVED", Association: model.AssociationOwner, CrossRepository: new(bool)}
}

// OtherOpen is the draft pull request on OtherBase as the typed list read gives it.
func OtherOpen() model.OpenPull {
	return model.OpenPull{Number: OtherPull, Branch: "other", Base: OtherBase, Author: SevenAssignee, Draft: true, Title: "Other work", Association: model.AssociationOwner, CrossRepository: new(bool)}
}

// What the fake behind a Factory also serves: the comment and the inline comment of pull request 7, the default branch,
// the branch of pull request 7 with its tip, and a branch that does not exist.
const (
	SevenComment  = "looks good"
	SevenInline   = "rename this"
	DefaultBranch = "main"
	SevenBranch   = "feature"
	SevenTip      = "0123456789abcdef0123456789abcdef01234567"
	GoneBranch    = "gone"
	NewBranch     = "next"
	ScopeRepo     = "repo"
	ScopeWorkflow = "workflow"
	SearchSince   = "2026-01-01"
	SearchUser    = "alice"
	// SevenRun is the link of a check run that the fake serves with no annotation.
	SevenRun = "https://github.com/owner/name/runs/9"
)

// Fixture is what a forge behind a FixtureFactory serves: the numbers, the names and the commit ids that the checks expect. A fake serves Fake. A real instance serves
// the values that its seed made, so no check shares a constant with a fake.
type Fixture struct {
	// Pull is the pull request that the reads check, with its title, body, author, assignee, requested reviewer, label, state, base, branch and tip.
	Pull                                        int
	Title, Body, Author, Assignee, Asked, Label string
	State, Base, Branch, Tip                    string
	// Draft is whether Pull is a draft. Hold is its one label on the typed read. Issue is the open issue that its body links, and ClosedIssue is a closed issue.
	Draft       bool
	Hold        string
	Issue       int
	ClosedIssue int
	// Commits and Files are the counts of Pull. Comment and Inline are its one conversation comment and its one inline comment. Check is its one check, and Run the link of a run with no annotation.
	Commits, Files  int
	Comment, Inline string
	Check, Run      string
	// DefaultBranch is the default branch of the repository, GoneBranch a branch that does not exist and NewBranch a branch to create.
	DefaultBranch, GoneBranch, NewBranch string
	// SearchUser and SearchSince are the user and date of the search read.
	SearchUser, SearchSince string
	// Closing is the closing read of Pull, and NoClosing the pull request that closes nothing, with its closing read.
	Closing   model.ClosingRefs
	NoClosing int
	// Open is every open pull request, and EmptyBase a base with none.
	Open      []model.OpenPull
	EmptyBase string
	// Merged is every merged pull request, each with its base and the issues that it closes.
	Merged []model.MergedPull
	// CIWrite is the answer of CanWriteCI.
	CIWrite model.CIWrite
	// Reviewed are the logins of the reviews of Pull, in order. The typed read lists them before Asked. A fake has none, because its view shows no review.
	Reviewed []string
	// Approver is the login of the one approving review of Pull. Empty means Author, as the fakes have it. A real instance refuses an approval by the author.
	Approver string
	// Parent is an open pull request on Base that no other check merges, with ParentBranch as its head branch and Tip as its head. Child is an open pull request on ParentBranch,
	// and Stays is an open pull request on StaysBase. The suite merges Parent with the call that deletes its branch: Child must end on Base and Stays must stay on StaysBase.
	// A fixture with no Parent runs no move check.
	Parent, Child, Stays    int
	ParentBranch, StaysBase string
}

// approver is the login of the one approving review of the pull request of the Fixture.
func (fx Fixture) approver() string {
	if fx.Approver == "" {
		return fx.Author
	}

	return fx.Approver
}

// Fake is the Fixture of the fakes: pull request 7 and the constants of this package.
func Fake() Fixture {
	return Fixture{
		Pull: Seven, Title: SevenTitle, Body: SevenBody, Author: SevenReviewer, Assignee: SevenAssignee, Asked: SevenAsked, Label: SevenLabel,
		State: SevenState, Base: SevenBase, Branch: SevenBranch, Tip: SevenTip, Draft: true, Hold: SevenHold, Issue: SevenIssue, ClosedIssue: ClosedIssue,
		Commits: SevenCommits, Files: SevenFiles, Comment: SevenComment, Inline: SevenInline, Check: SevenCheck, Run: SevenRun,
		DefaultBranch: DefaultBranch, GoneBranch: GoneBranch, NewBranch: NewBranch, SearchUser: SearchUser, SearchSince: SearchSince,
		Closing: SevenClosingRefs(), NoClosing: NoClosingPull, Open: []model.OpenPull{SevenOpen(), OtherOpen()}, EmptyBase: EmptyBase, CIWrite: model.CIWriteYes,
		Parent: ParentPull, Child: ChildPull, Stays: StaysPull, ParentBranch: ParentBranch, StaysBase: OtherBase,
		Merged: []model.MergedPull{SevenMerged(), OtherMerged()},
	}
}

// FixtureFactory returns a new forge and the Fixture that it serves. When broken is true, every call fails.
type FixtureFactory func(t *testing.T, broken bool) (forge.Forge, Fixture)

// TestForge runs the conformance suite against the forge that make returns, as golang.org/x/net/nettest.TestConn does for a connection.
// The forge serves Fake.
func TestForge(t *testing.T, make Factory) {
	t.Helper()

	TestForgeWith(t, func(t *testing.T, broken bool) (forge.Forge, Fixture) {
		t.Helper()

		return make(t, broken), Fake()
	})
}

// TestForgeWith runs the conformance suite against the forge and the Fixture that make returns. A real instance runs it with the Fixture of its seed.
func TestForgeWith(t *testing.T, make FixtureFactory) {
	t.Helper()
	t.Run("declares_the_item_fields", func(t *testing.T) {
		target, _ := make(t, false)
		CheckItemFields(t, target)
	})
	t.Run("names_the_clone_url", func(t *testing.T) {
		target, _ := make(t, false)
		CheckCloneURL(t, target)
	})
	testForgeReads(t, make)
}

// testForgeReads runs the item read, the read rules and the failed-command check of TestForgeWith.
func testForgeReads(t *testing.T, make FixtureFactory) {
	t.Helper()
	t.Run("item_returns_the_declared_fields", func(t *testing.T) {
		target, fx := make(t, false)
		checkItem(t, target, fx)
	})
	t.Run("reads_the_pull_request", func(t *testing.T) {
		target, fx := make(t, false)
		checkForgeReads(t, target, fx)
	})
	t.Run("a_failed_command_is_an_error_everywhere", func(t *testing.T) {
		target, _ := make(t, true)
		CheckForgeFails(t, target)
	})
}

// TestForgeHoles runs the checks that only a fake can serve: a pull request with no head, no state, no base, no draft flag, no label list or no assignee list,
// and a list that holds a pull request with no head branch. A real instance cannot serve them.
func TestForgeHoles(t *testing.T, make Factory) {
	t.Helper()
	t.Run("a_pull_request_with_a_hole_is_an_incomplete_pull", func(t *testing.T) {
		CheckPullHoles(t, make(t, false))
	})
	t.Run("a_list_with_a_hole_still_lists", func(t *testing.T) {
		CheckOpenHole(t, make(t, false))
	})
}

// check records a failed expectation.
type check struct {
	r Reporter
}

func (c check) noError(err error, what string) {
	c.r.Helper()

	if err != nil {
		c.r.Errorf("%s: unexpected error: %v", what, err)
	}
}

func (c check) isError(err error, what string) {
	c.r.Helper()

	if err == nil {
		c.r.Errorf("%s: want an error from a failed command, got none", what)
	}
}

func (c check) equal(got, want any, what string) {
	c.r.Helper()

	if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", want) {
		c.r.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func (c check) contains(got []int, want int, what string) {
	c.r.Helper()

	if !slices.Contains(got, want) {
		c.r.Errorf("%s: got %v, want a list that holds %d", what, got, want)
	}
}

// call is one method of the contract with its arguments filled in.
type call struct {
	name string
	run  func(ctx context.Context) error
}

func (c check) allFail(calls []call) {
	c.r.Helper()

	for _, one := range calls {
		c.isError(one.run(context.Background()), one.name)
	}
}

// CheckForgeReads runs the read rules on a forge that serves Fake.
func CheckForgeReads(r Reporter, target forge.Forge) {
	r.Helper()

	checkForgeReads(r, target, Fake())
}

// checkPullReads checks the reviews, the body and the title of the pull request of fx.
func checkPullReads(c check, target forge.Forge, fx Fixture) {
	ctx := context.Background()

	reviews, err := target.Reviews(ctx, fx.Pull)
	c.noError(err, "Reviews")
	c.equal(pick(reviews, func(v model.Review) string { return v.User.Login + " " + string(v.State) }), []string{fx.approver() + " APPROVED"}, "reviews")

	body, err := target.PRBody(ctx, fx.Pull)
	c.noError(err, "PRBody")
	c.equal(body, fx.Body, "body")

	view, err := target.PRView(ctx, fx.Pull, "title")
	c.noError(err, "PRView")
	c.equal(view.Title, fx.Title, "title")
}

// checkForgeReads runs the read rules on a forge that serves fx.
func checkForgeReads(r Reporter, target forge.Forge, fx Fixture) {
	r.Helper()

	c := check{r: r}

	checkPullReads(c, target, fx)
	checkLists(c, target, fx)
	checkConversation(c, target, fx)
	checkBranches(c, target, fx)
	checkStanding(c, target, fx)
	// The writes come last: on a real instance they change the pull request that the reads above check.
	checkWrites(c, target, fx)
}

// SevenFacts is the typed read that every fake serves for pull request 7.
func SevenFacts() model.PullFacts {
	return Fake().Facts()
}

// Facts is the typed read of the pull request of the Fixture.
func (fx Fixture) Facts() model.PullFacts {
	return model.PullFacts{
		Number: fx.Pull, State: fx.State, Head: fx.Tip, Base: fx.Base, Author: fx.Author, Assignees: []string{fx.Assignee},
		Draft: fx.Draft, Labels: []string{fx.Hold}, Links: []model.IssueLink{{Number: fx.Issue}}, Reviewers: append(slices.Clone(fx.Reviewed), fx.Asked),
	}
}

// checkPullRead runs the typed read of the pull request of the Fixture.
func checkPullRead(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	facts, err := target.PullRead(context.Background(), fx.Pull)
	c.noError(err, "PullRead")
	c.equal(facts, fx.Facts(), "pull facts")
}

// CheckPullHoles checks the typed read of pull requests that a fake serves with one field missing: each must be a *model.IncompletePull that names the field.
func CheckPullHoles(r Reporter, target forge.Forge) {
	r.Helper()

	c := check{r: r}

	for pr, field := range map[int]string{NoHeadPull: "head", NoStatePull: "state", NoBasePull: "base", NoDraftPull: "draft", NoLabelsPull: "labels", NoAssigneesPull: "assignees"} {
		_, err := target.PullRead(context.Background(), pr)

		var hole *model.IncompletePull

		if !errors.As(err, &hole) || !slices.Equal(hole.Missing, []string{field}) {
			c.r.Errorf("PullRead of a pull request with no %s: want an IncompletePull that names it, got %v", field, err)
		}
	}
}

// CheckOpenPulls runs the typed list read of the open pull requests of Fake: no base lists every one, a base lists only the pull requests on it, and a base with none lists none.
func CheckOpenPulls(r Reporter, target forge.OpenPullsRead) {
	r.Helper()

	checkOpenPulls(r, target, Fake())
}

// checkOpenPulls runs the typed list read against the open pull requests of fx.
func checkOpenPulls(r Reporter, target forge.OpenPullsRead, fx Fixture) {
	r.Helper()

	all, err := target.OpenPulls(context.Background(), "")
	if err != nil {
		r.Errorf("OpenPulls: unexpected error: %v", err)

		return
	}

	check{r: r}.equal(pick(all, openText), pick(fx.Open, openText), "OpenPulls of no base")

	checkOpenBases(r, target, fx)
}

// openText is every field of an open pull request as text. It shows the value of CrossRepository, not its address.
func openText(pull model.OpenPull) string {
	cross := "no answer"
	if pull.CrossRepository != nil {
		cross = strconv.FormatBool(*pull.CrossRepository)
	}

	pull.CrossRepository = nil

	return fmt.Sprintf("%#v in another repository: %s", pull, cross)
}

// checkOpenBases checks that a base lists only the pull requests on it, and a base with none lists none.
func checkOpenBases(r Reporter, target forge.OpenPullsRead, fx Fixture) {
	r.Helper()

	c := check{r: r}

	for _, base := range basesOf(fx) {
		pulls, err := target.OpenPulls(context.Background(), base)
		c.noError(err, "OpenPulls")

		if got, want := pick(pulls, func(v model.OpenPull) int { return v.Number }), numbersOn(fx.Open, base); !slices.Equal(got, want) {
			r.Errorf("OpenPulls of the base %q: got %v, want %v", base, got, want)
		}
	}
}

// basesOf is the base with no pull request, then each base of an open pull request of fx.
func basesOf(fx Fixture) []string {
	bases := []string{fx.EmptyBase}

	for _, one := range fx.Open {
		if !slices.Contains(bases, one.Base) {
			bases = append(bases, one.Base)
		}
	}

	return bases
}

// numbersOn is the numbers of the pull requests on a base. It is never nil.
func numbersOn(open []model.OpenPull, base string) []int {
	numbers := []int{}

	for _, one := range open {
		if one.Base == base {
			numbers = append(numbers, one.Number)
		}
	}

	return numbers
}

// CheckOpenHole checks that a pull request with no head branch is an IncompletePull that names the branch. The list still holds the pull request with the error.
func CheckOpenHole(r Reporter, target forge.OpenPullsRead) {
	r.Helper()

	pulls, err := target.OpenPulls(context.Background(), HoleBase)

	var hole *model.IncompletePull

	if !errors.As(err, &hole) || !slices.Equal(hole.Missing, []string{"branch"}) {
		r.Errorf("OpenPulls of a pull request with no branch: want an IncompletePull that names it, got %v", err)
	}

	if got := pick(pulls, func(v model.OpenPull) int { return v.Number }); !slices.Equal(got, []int{OtherPull}) {
		r.Errorf("OpenPulls of a pull request with no branch: want the list to hold the pull request with the error, got %v", got)
	}
}

// checkCounts runs the read of the forge's own counts.
func checkCounts(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	commits, files, err := target.PullCounts(context.Background(), fx.Pull)
	c.noError(err, "PullCounts")
	c.equal([]int{commits, files}, []int{fx.Commits, fx.Files}, "counts")

	committers, err := target.Committers(context.Background(), fx.Pull)
	c.noError(err, "Committers")
	c.equal(len(committers), fx.Commits, "committers")
}

// checkReadSuites runs the reads that have a check of their own: the open pull requests, the closing references and the state of an issue.
func checkReadSuites(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	checkOpenPulls(c.r, target, fx)
	checkClosingRefs(c.r, target, fx)
	checkIssueState(c.r, target, fx)
}

// checkStanding runs the batched read of our pull requests, the title of an item and the annotations of a check run.
func checkStanding(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	checkCounts(c, target, fx)
	checkPullRead(c, target, fx)
	checkReadSuites(c, target, fx)

	ctx := context.Background()

	title, err := target.Title(ctx, fx.Pull)
	c.noError(err, "Title")
	c.equal(title, fx.Title, "item title")

	own, err := target.OwnPulls(ctx, fx.SearchUser)
	c.noError(err, "OwnPulls")
	c.contains(pick(own, func(v model.OwnPull) int { return v.Number }), fx.Pull, "own numbers")

	notStarted, err := target.CheckNotStarted(ctx, fx.Run)
	c.noError(err, "CheckNotStarted")
	c.equal(notStarted, false, "check not started")
}

func checkConversation(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	ctx := context.Background()
	body := func(v model.Comment) string { return v.Body }

	comments, err := target.Comments(ctx, fx.Pull)
	c.noError(err, "Comments")
	c.equal(pick(comments, body), []string{fx.Comment}, "comments")

	inline, err := target.ReviewComments(ctx, fx.Pull)
	c.noError(err, "ReviewComments")
	c.equal(pick(inline, body), []string{fx.Inline}, "review comments")

	found, err := target.Search(ctx, model.SearchRequest{Kind: model.SearchPulls, Involves: fx.SearchUser, Since: fx.SearchSince, Limit: pageSize})
	c.noError(err, "Search")
	c.contains(found, fx.Pull, "searched numbers")
}

func checkWrites(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	ctx := context.Background()

	c.noError(target.PostComment(ctx, fx.Pull, "hello"), "PostComment")
	c.noError(target.SetDraft(ctx, fx.Pull, true), "SetDraft to draft")
	c.noError(target.SetDraft(ctx, fx.Pull, false), "SetDraft to ready")
	c.noError(target.CreateBranch(ctx, fx.NewBranch, fx.Tip), "CreateBranch")
	c.noError(target.SetBase(ctx, fx.Pull, fx.NewBranch), "SetBase")
	// The new branch is at the tip, so a pull request on it has no change that a real instance could merge. The base goes back before the merge.
	c.noError(target.SetBase(ctx, fx.Pull, fx.Base), "SetBase back")
	c.noError(target.SetBody(ctx, fx.Pull, "new body"), "SetBody")
	c.noError(target.SetTitle(ctx, fx.Pull, "new title"), "SetTitle")
	c.noError(target.MergePR(ctx, fx.Pull, fx.Tip), "MergePR")

	checkMove(c, target, fx)
}

// checkMove merges the parent with the call that deletes its head branch. The forge must move the child onto the base and leave the other pull request where it was.
// A call that succeeds and moves nothing, or moves another pull request, fails here.
func checkMove(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	if fx.Parent == 0 {
		return
	}

	c.equal(baseOf(c, target, fx.Child), fx.ParentBranch, "base of the child before the merge")
	c.equal(baseOf(c, target, fx.Stays), fx.StaysBase, "base of the other pull request before the merge")
	c.noError(target.MergeAndDeleteBranch(context.Background(), fx.Parent, fx.Tip), "MergeAndDeleteBranch")
	c.equal(baseOf(c, target, fx.Child), fx.Base, "base of the child after the merge that deletes its branch")
	c.equal(baseOf(c, target, fx.Stays), fx.StaysBase, "base of the other pull request after the merge")
}

// baseOf is the base branch that the typed read gives for a pull request.
func baseOf(c check, target forge.Forge, number int) string {
	c.r.Helper()

	facts, err := target.PullRead(context.Background(), number)
	c.noError(err, "PullRead of a pull request of the move")

	return facts.Base
}

func checkBranches(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	ctx := context.Background()

	name, err := target.DefaultBranch(ctx)
	c.noError(err, "DefaultBranch")
	c.equal(name, fx.DefaultBranch, "default branch")

	tip, found, err := target.BranchRef(ctx, fx.Branch)
	c.noError(err, "BranchRef")
	c.equal([]any{tip, found}, []any{fx.Tip, true}, "branch tip")

	tip, found, err = target.BranchRef(ctx, fx.GoneBranch)
	c.noError(err, "BranchRef of a missing branch")
	c.equal([]any{tip, found}, []any{"", false}, "missing branch")

	answer, err := target.CanWriteCI(ctx)
	c.noError(err, "CanWriteCI")
	c.equal(answer, fx.CIWrite, "the answer of CanWriteCI")
}

func checkLists(c check, target forge.Forge, fx Fixture) {
	c.r.Helper()

	ctx := context.Background()

	list, err := target.PRList(ctx, pageSize, "--json", "number,title")
	c.noError(err, "PRList")
	c.contains(pick(list, func(v model.PullRequest) int { return v.Number }), fx.Pull, "listed numbers")

	checks, err := target.PRChecks(ctx, fx.Pull)
	c.noError(err, "PRChecks")
	for i := range checks {
		c.equal(checks[i].State != "", true, "the raw state of check "+checks[i].Name)
		checks[i].State = ""
	}

	c.equal(checks, []model.Check{{Name: fx.Check, Bucket: model.CheckPass}}, "checks")
}

// CheckCloneURL checks that a forge names the URL to clone its repository from.
func CheckCloneURL(r Reporter, target forge.Forge) {
	r.Helper()

	if target.CloneURL() == "" {
		r.Errorf("CloneURL: want the URL to clone the repository from, got none")
	}
}

// CheckClosingRefs checks the closing read of Fake on a forge that serves pull requests 7 and NoClosingPull.
func CheckClosingRefs(r Reporter, target forge.Lookup) {
	r.Helper()

	checkClosingRefs(r, target, Fake())
}

// checkClosingRefs checks the closing read on a forge that serves the pull request of fx and its pull request that closes none: the issues of the pull request, in its repository
// and in another one, and an empty list, never nil, for a pull request that closes none. The failed command is checked by CheckForgeFails.
func checkClosingRefs(r Reporter, target forge.Lookup, fx Fixture) {
	r.Helper()

	c := check{r: r}
	none := model.ClosingRefs{BaseBranch: fx.Base, DefaultBranch: fx.DefaultBranch, Issues: []int{}, Elsewhere: []model.IssueRef{}}

	for _, one := range []struct {
		what string
		pr   int
		want model.ClosingRefs
	}{
		{"a pull request that closes two issues", fx.Pull, fx.Closing},
		{"a pull request that closes none", fx.NoClosing, none},
	} {
		got, err := target.ClosingRefs(context.Background(), one.pr)
		c.noError(err, "ClosingRefs")
		c.equal(got, one.want, "ClosingRefs of "+one.what)
	}
}

// CheckIssueState checks the state read of Fake on a forge that serves issue SevenIssue as open and issue ClosedIssue as closed.
func CheckIssueState(r Reporter, target forge.Lookup) {
	r.Helper()

	checkIssueState(r, target, Fake())
}

// checkIssueState checks the state read on a forge that serves the issue of fx as open and its closed issue as closed. The state is the name that the forge gives,
// OPEN or CLOSED. The failed command is checked by CheckForgeFails.
func checkIssueState(r Reporter, target forge.Lookup, fx Fixture) {
	r.Helper()

	c := check{r: r}

	for _, one := range []struct {
		what   string
		number int
		want   string
	}{
		{"an open issue", fx.Issue, IssueOpen},
		{"a closed issue", fx.ClosedIssue, IssueClosed},
	} {
		got, err := target.IssueState(context.Background(), one.number)
		c.noError(err, "IssueState")
		c.equal(got, one.want, "IssueState of "+one.what)
	}
}

// CheckItemFields checks that a forge declares at least one item field.
func CheckItemFields(r Reporter, target forge.Forge) {
	r.Helper()

	if len(target.ItemFields()) == 0 {
		r.Errorf("ItemFields: want at least one declared field, got none")
	}
}

// CheckItem checks the success path of Item on a forge that serves Fake.
func CheckItem(r Reporter, target forge.Forge) {
	r.Helper()

	checkItem(r, target, Fake())
}

// checkItem checks the success path of Item on a forge that serves the pull request of fx: the result holds one value for each declared field, and the pr field is the number.
func checkItem(r Reporter, target forge.Forge, fx Fixture) {
	r.Helper()

	got, err := target.Item(context.Background(), fx.Pull)
	if err != nil {
		r.Errorf("Item: unexpected error: %v", err)

		return
	}

	declared := target.ItemFields()
	checkDeclared(r, got, declared)

	if want := strconv.Itoa(fx.Pull); slices.Contains(declared, "pr") && got["pr"] != want {
		r.Errorf("Item: want pr %q, got %q", want, got["pr"])
	}
}

// checkDeclared checks that got holds one value for each declared field and no other field.
func checkDeclared(r Reporter, got map[string]string, declared []string) {
	r.Helper()

	for _, name := range declared {
		if _, found := got[name]; !found {
			r.Errorf("Item: want a value for the declared field %q, got %v", name, got)
		}
	}

	for name := range got {
		if !slices.Contains(declared, name) {
			r.Errorf("Item: got the field %q, which ItemFields does not declare (%v)", name, declared)
		}
	}
}

// CheckForgeFails runs every method of a forge whose commands all fail. Each must return an error and never a guess.
func CheckForgeFails(r Reporter, target forge.Forge) {
	r.Helper()

	check{r: r}.allFail(forgeCalls(target))
}

// FailedCommandMethods names every method that a failed-command check runs: forge.Forge, Syncer, Statuses, AssigneeReads, ReadyReads, AlertReads and MergedPullsRead.
// A method of those interfaces that is not in the list has no failed-command case.
// Opener and Stacker are left out: their methods only write, so no read can turn an error into an empty answer, and the adapter tests prove each write.
func FailedCommandMethods() []string {
	var names []string

	for _, calls := range [][]call{forgeCalls(nil), syncerCalls(nil), statusCalls(nil), assigneeCalls(nil), readyCalls(nil), alertCalls(nil), mergedCalls(nil)} {
		for _, one := range calls {
			names = append(names, one.name)
		}
	}

	return names
}

// forgeCalls is every method of forge.Forge that takes arguments, with the arguments filled in. The closures need a target only when they run.
func forgeCalls(target forge.Forge) []call {
	var all []call

	all = append(all, readCalls(target)...)
	all = append(all, newCalls(target)...)
	all = append(all, mergeCalls(target)...)

	return append(all, standingCalls(target)...)
}

func readCalls(target forge.Forge) []call {
	return []call{
		{"Reviews", func(ctx context.Context) error { _, err := target.Reviews(ctx, Seven); return err }},
		{"PRBody", func(ctx context.Context) error { _, err := target.PRBody(ctx, Seven); return err }},
		{"PRView", func(ctx context.Context) error { _, err := target.PRView(ctx, Seven, "title"); return err }},
		{"PullRead", func(ctx context.Context) error { _, err := target.PullRead(ctx, Seven); return err }},
		{"OpenPulls", func(ctx context.Context) error { _, err := target.OpenPulls(ctx, SevenBase); return err }},
		{"BranchPulls", func(ctx context.Context) error { _, err := target.BranchPulls(ctx, SevenBranch); return err }},
		{"SearchPulls", func(ctx context.Context) error { _, err := target.SearchPulls(ctx, "#7"); return err }},
		{"PRList", func(ctx context.Context) error {
			_, err := target.PRList(ctx, pageSize, "--json", "number")
			return err
		}},
		{"PullCounts", func(ctx context.Context) error { _, _, err := target.PullCounts(ctx, Seven); return err }},
		{"PRChecks", func(ctx context.Context) error { _, err := target.PRChecks(ctx, Seven); return err }},
		{"OpenChangeRequests", func(ctx context.Context) error { _, err := target.OpenChangeRequests(ctx, Seven); return err }},
		{"UnresolvedThreads", func(ctx context.Context) error { _, err := target.UnresolvedThreads(ctx, Seven); return err }},
		{"ReviewThreads", func(ctx context.Context) error { _, err := target.ReviewThreads(ctx, Seven); return err }},
		{"StackID", func(ctx context.Context) error { _, err := target.StackID(ctx, Seven); return err }},
		{"ExistingReview", func(ctx context.Context) error { _, err := target.ExistingReview(ctx, Seven); return err }},
	}
}

// standingCalls are the batched read, the title read, the annotation read, the item read, the closing references and the state of an issue.
func standingCalls(target forge.Forge) []call {
	return []call{
		{"Item", func(ctx context.Context) error { _, err := target.Item(ctx, Seven); return err }},
		{"Title", func(ctx context.Context) error { _, err := target.Title(ctx, Seven); return err }},
		{"OwnPulls", func(ctx context.Context) error { _, err := target.OwnPulls(ctx, SearchUser); return err }},
		{"CheckNotStarted", func(ctx context.Context) error { _, err := target.CheckNotStarted(ctx, SevenRun); return err }},
		{"ClosingRefs", func(ctx context.Context) error { _, err := target.ClosingRefs(ctx, Seven); return err }},
		{"IssueState", func(ctx context.Context) error { _, err := target.IssueState(ctx, Seven); return err }},
	}
}

// newCalls are the overlap, the conversation and the branch methods.
func newCalls(target forge.Forge) []call {
	return []call{
		{"Overlap", func(ctx context.Context) error {
			_, err := target.Overlap(ctx, model.OverlapRequest{PR: "7"})
			return err
		}},
		{"Comments", func(ctx context.Context) error { _, err := target.Comments(ctx, Seven); return err }},
		{"ReviewComments", func(ctx context.Context) error { _, err := target.ReviewComments(ctx, Seven); return err }},
		{"Search", func(ctx context.Context) error {
			_, err := target.Search(ctx, model.SearchRequest{Kind: model.SearchIssues, Involves: SearchUser, Since: SearchSince, Limit: pageSize})
			return err
		}},
		{"DefaultBranch", func(ctx context.Context) error { _, err := target.DefaultBranch(ctx); return err }},
		{"BranchRef", func(ctx context.Context) error { _, _, err := target.BranchRef(ctx, SevenBranch); return err }},
		{"PostComment", func(ctx context.Context) error { return target.PostComment(ctx, Seven, "hello") }},
		{"SetDraft", func(ctx context.Context) error { return target.SetDraft(ctx, Seven, true) }},
	}
}

// mergeCalls are the merge, the branch and pull request edits and the CI write read.
func mergeCalls(target forge.Forge) []call {
	return []call{
		{"MergePR", func(ctx context.Context) error { return target.MergePR(ctx, Seven, SevenTip) }},
		{"MergeAndDeleteBranch", func(ctx context.Context) error { return target.MergeAndDeleteBranch(ctx, Seven, SevenTip) }},
		{"CreateBranch", func(ctx context.Context) error { return target.CreateBranch(ctx, NewBranch, SevenTip) }},
		{"SetBase", func(ctx context.Context) error { return target.SetBase(ctx, Seven, NewBranch) }},
		{"SetBody", func(ctx context.Context) error { return target.SetBody(ctx, Seven, "new body") }},
		{"SetTitle", func(ctx context.Context) error { return target.SetTitle(ctx, Seven, "new title") }},
		{"CanWriteCI", func(ctx context.Context) error { _, err := target.CanWriteCI(ctx); return err }},
		{"Committers", func(ctx context.Context) error { _, err := target.Committers(ctx, Seven); return err }},
	}
}

// CheckAssigneeReadsFail runs the assignee read of a forge whose commands all fail. It must return an error and never an empty list.
func CheckAssigneeReadsFail(r Reporter, target forge.AssigneeReads) {
	r.Helper()

	check{r: r}.allFail(assigneeCalls(target))
}

func assigneeCalls(target forge.AssigneeReads) []call {
	return []call{
		{"IssueAssignees", func(ctx context.Context) error { _, err := target.IssueAssignees(ctx, "", Seven); return err }},
	}
}

// CheckReadyReadsFail runs the ready-mark read of a forge whose commands all fail. It must return an error and never an empty list.
func CheckReadyReadsFail(r Reporter, target forge.ReadyReads) {
	r.Helper()

	check{r: r}.allFail(readyCalls(target))
}

func readyCalls(target forge.ReadyReads) []call {
	return []call{
		{"ReadyMarks", func(ctx context.Context) error { _, err := target.ReadyMarks(ctx, Seven); return err }},
	}
}

// CheckAlertsFail runs the alert read of a forge whose commands all fail. It must return an error and never an empty list.
func CheckAlertsFail(r Reporter, target forge.AlertReads) {
	r.Helper()

	check{r: r}.allFail(alertCalls(target))
}

func alertCalls(target forge.AlertReads) []call {
	return []call{
		{"OpenAlerts", func(ctx context.Context) error { _, err := target.OpenAlerts(ctx, Seven, SevenTip); return err }},
	}
}

// CheckAbilities fails when the abilities that target has are not the abilities in want. A forge has an ability when it implements the interface of the ability.
// A forge that lacks every optional interface has the empty set.
func CheckAbilities(r Reporter, target any, want []forge.Ability) {
	r.Helper()

	for _, ability := range forge.Abilities() {
		if got := forge.Has(target, ability); got != slices.Contains(want, ability) {
			r.Errorf("ability %q: the forge has it: %v, the declared set lists it: %v", ability, got, !got)
		}
	}
}

// TestForgeAbilities checks the abilities of an adapter against the set that it declares. Every adapter test calls it with its set.
func TestForgeAbilities(t *testing.T, target any, want []forge.Ability) {
	t.Helper()

	CheckAbilities(t, target, want)
}

// What the fake behind a Syncer serves: the count of commits that SyncHead has and SyncBase lacks, and the merge commit of the merge.
const (
	SyncBase  = "sync/round"
	SyncHead  = "main"
	SyncAhead = 3
	SyncMerge = "89abcdef0123456789abcdef0123456789abcdef"
)

// CheckSyncer runs the rules of a Syncer whose fake serves SyncAhead commits and answers a merge with SyncMerge.
func CheckSyncer(r Reporter, target forge.Syncer) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	ahead, err := target.CommitsAhead(ctx, SyncBase, SyncHead)
	c.noError(err, "CommitsAhead")
	c.equal(ahead, SyncAhead, "commits ahead")

	merge, err := target.MergeBranch(ctx, SyncBase, SyncHead)
	c.noError(err, "MergeBranch")
	c.equal(merge, SyncMerge, "merge commit")
}

// CheckSyncerFails runs both methods of a Syncer whose commands all fail. Each must return an error and never a guess.
func CheckSyncerFails(r Reporter, target forge.Syncer) {
	r.Helper()

	check{r: r}.allFail(syncerCalls(target))
}

func syncerCalls(target forge.Syncer) []call {
	return []call{
		{"CommitsAhead", func(ctx context.Context) error { _, err := target.CommitsAhead(ctx, SyncBase, SyncHead); return err }},
		{"MergeBranch", func(ctx context.Context) error { _, err := target.MergeBranch(ctx, SyncBase, SyncHead); return err }},
	}
}

// What the fake behind a Statuses serves: the branch that requires a pull request and the statuses StatusGate and StatusReview, and the commit that a status is posted on.
const (
	StatusBranch = "integration/round"
	StatusGate   = "beehest/gate"
	StatusReview = "beehest/review"
	StatusCommit = "fedcba9876543210fedcba9876543210fedcba98"
	// StatusApprovals is the approval count that the fake protection of StatusBranch requires.
	StatusApprovals = 2
)

// CheckStatuses runs the rules of a Statuses whose fake accepts a status on StatusCommit, lists it back for StatusGate and serves a protection of StatusBranch that requires a pull request
// and the statuses StatusGate and StatusReview, StatusApprovals approvals, resolved threads and the dismissal of stale approvals.
func CheckStatuses(r Reporter, target forge.Statuses) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	c.noError(target.PostStatus(ctx, model.CommitStatus{SHA: StatusCommit, Context: StatusGate, State: model.StatusSuccess, Description: "the gate passed"}), "PostStatus")

	posted, err := target.ReadStatuses(ctx, StatusCommit, StatusGate)
	c.noError(err, "ReadStatuses")
	c.equal(pick(posted, func(s model.PostedStatus) string { return string(s.State) + " " + s.Description }), []string{"success the gate passed"}, "statuses of the gate")

	got, err := target.Protection(ctx, StatusBranch)
	c.noError(err, "Protection")
	c.equal(got, model.Protection{
		PullRequest: true, RequiredStatuses: []string{StatusGate, StatusReview}, Approvals: StatusApprovals, ThreadResolution: true, DismissStale: true,
	}, "protection")
}

// CheckStatusesFails runs each method of a Statuses whose commands all fail. Each must return an error and never a guess.
func CheckStatusesFails(r Reporter, target forge.Statuses) {
	r.Helper()

	check{r: r}.allFail(statusCalls(target))
}

func statusCalls(target forge.Statuses) []call {
	return []call{
		{"PostStatus", func(ctx context.Context) error {
			return target.PostStatus(ctx, model.CommitStatus{SHA: StatusCommit, Context: StatusGate, State: model.StatusSuccess})
		}},
		{"ReadStatuses", func(ctx context.Context) error {
			_, err := target.ReadStatuses(ctx, StatusCommit, StatusGate)

			return err
		}},
		{"Protection", func(ctx context.Context) error { _, err := target.Protection(ctx, StatusBranch); return err }},
	}
}

func pick[T, V any](rows []T, field func(T) V) []V {
	out := make([]V, len(rows))
	for i, row := range rows {
		out[i] = field(row)
	}

	return out
}

// The merged pull requests that the fake serves: MergedSevenPull is on SevenBase and closes issue SevenIssue, and MergedOtherPull is on OtherBase and closes nothing.
const (
	MergedSevenPull = 31
	MergedOtherPull = 32
)

// SevenMerged is the pull request on SevenBase that the typed merged read gives, with the issue of its own repository that it closes.
func SevenMerged() model.MergedPull {
	return model.MergedPull{Number: MergedSevenPull, Base: SevenBase, Closing: []model.IssueRef{model.OwnIssue(SevenIssue)}}
}

// OtherMerged is the pull request on OtherBase that the typed merged read gives. It closes no issue, and its list is empty and never nil.
func OtherMerged() model.MergedPull {
	return model.MergedPull{Number: MergedOtherPull, Base: OtherBase, Closing: []model.IssueRef{}}
}

// CheckMergedPulls runs the typed merged read of Fake for the base of each merged pull request and for a base with none.
// The read lists the merged pull requests of the base, each with its own base and its closing issues. A forge may list more than one base, because the queue judges the base field itself.
// So the check needs, for each base, the pull requests on that base with the fields of Fake, and a base on every pull request that the read lists.
func CheckMergedPulls(r Reporter, target forge.MergedPullsRead) {
	r.Helper()

	checkMergedPulls(r, target, Fake())
}

// checkMergedPulls runs the typed merged read against the merged pull requests of fx.
func checkMergedPulls(r Reporter, target forge.MergedPullsRead, fx Fixture) {
	r.Helper()

	for _, base := range mergedBases(fx) {
		checkMergedBase(r, target, fx, base)
	}
}

// mergedBases is the empty base plus every base a merged pull request of fx is on.
func mergedBases(fx Fixture) []string {
	bases := []string{fx.EmptyBase}

	for _, one := range fx.Merged {
		if !slices.Contains(bases, one.Base) {
			bases = append(bases, one.Base)
		}
	}

	return bases
}

// checkMergedBase asks the merged read for one base and checks the answer.
func checkMergedBase(r Reporter, target forge.MergedPullsRead, fx Fixture, base string) {
	r.Helper()

	pulls, err := target.MergedPulls(context.Background(), base)
	if err != nil {
		r.Errorf("MergedPulls of the base %q: unexpected error: %v", base, err)

		return
	}

	checkMergedHaveBase(r, base, pulls)
	check{r: r}.equal(mergedOn(pulls, base), mergedOn(fx.Merged, base), fmt.Sprintf("MergedPulls of the base %q, the pull requests on it", base))
}

// checkMergedHaveBase reports each listed pull request that has no base.
func checkMergedHaveBase(r Reporter, base string, pulls []model.MergedPull) {
	r.Helper()

	for _, got := range pulls {
		if got.Base == "" {
			r.Errorf("MergedPulls of the base %q: pull request %d has no base, so the queue cannot judge it", base, got.Number)
		}
	}
}

// mergedOn is the pull requests that are on the base. It is never nil.
func mergedOn(pulls []model.MergedPull, base string) []model.MergedPull {
	out := []model.MergedPull{}

	for _, one := range pulls {
		if one.Base == base {
			out = append(out, one)
		}
	}

	return out
}

// CheckMergedFails runs the merged read of a forge whose commands all fail. It must return an error and never an empty list.
func CheckMergedFails(r Reporter, target forge.MergedPullsRead) {
	r.Helper()

	check{r: r}.allFail(mergedCalls(target))
}

func mergedCalls(target forge.MergedPullsRead) []call {
	return []call{
		{"MergedPulls", func(ctx context.Context) error { _, err := target.MergedPulls(ctx, SevenBase); return err }},
	}
}

// What the fake behind a ThreadTarget serves on pull request Seven: the open thread ThreadOpen, with a comment and one reply, and the resolved thread ThreadDone with one comment.
// Both are on ThreadPath. ThreadGone is the id of no thread. ManyThreadsPull is a pull request with more threads than one read gives.
const (
	ThreadOpen      = "101"
	ThreadDone      = "102"
	ThreadGone      = "999"
	ThreadPath      = "a.go"
	ThreadLine      = 12
	ThreadOpenText  = "please rename this"
	ThreadReplyText = "renamed"
	ThreadDoneText  = "old remark"
	ManyThreadsPull = 18
)

// ThreadTarget is a forge that reads the review threads of a pull request and resolves them.
type ThreadTarget interface {
	forge.PullReads
	forge.ThreadResolver
}

func threadIDs(threads []model.Thread) []string {
	return pick(threads, func(thread model.Thread) string { return thread.ID })
}

func noteTexts(notes []model.ThreadNote) []string {
	return pick(notes, func(note model.ThreadNote) string { return note.Text })
}

// threadNamed returns the thread with the id, and false when the list holds none.
func threadNamed(threads []model.Thread, id string) (model.Thread, bool) {
	index := slices.IndexFunc(threads, func(thread model.Thread) bool { return thread.ID == id })
	if index < 0 {
		return model.Thread{}, false
	}

	return threads[index], true
}

// CheckThreadReads runs the read rules of ReviewThreads on a fake that serves the two threads of the constants above: the ids in order, the state, the place,
// and every comment of a thread in order with its text.
func CheckThreadReads(r Reporter, target ThreadTarget) {
	r.Helper()

	c := check{r: r}

	threads, err := target.ReviewThreads(context.Background(), Seven)
	c.noError(err, "ReviewThreads")
	c.equal(threadIDs(threads), []string{ThreadOpen, ThreadDone}, "thread ids")

	open, _ := threadNamed(threads, ThreadOpen)
	c.equal(open.Resolved, false, "the open thread is resolved")
	c.equal(open.Path, ThreadPath, "path of the open thread")
	c.equal(open.Line, ThreadLine, "line of the open thread")
	c.equal(open.More, false, "the open thread has more comments")
	c.equal(noteTexts(open.Comments), []string{ThreadOpenText, ThreadReplyText}, "comments of the open thread")

	done, _ := threadNamed(threads, ThreadDone)
	c.equal(done.Resolved, true, "the resolved thread is resolved")
	c.equal(noteTexts(done.Comments), []string{ThreadDoneText}, "comments of the resolved thread")
}

// CheckThreadProjection checks that UnresolvedThreads is the open part of ReviewThreads: the rows of the threads that are not resolved, in order, and no other.
func CheckThreadProjection(r Reporter, target ThreadTarget) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	threads, err := target.ReviewThreads(ctx, Seven)
	c.noError(err, "ReviewThreads")

	open, err := target.UnresolvedThreads(ctx, Seven)
	c.noError(err, "UnresolvedThreads")
	c.equal(len(open), 1, "the number of unresolved threads")
	where := func(row model.ReviewThread) string { return row.Where() }
	c.equal(pick(open, where), pick(forge.OpenThreads(threads), where), "unresolved threads")
}

// CheckThreadResolve resolves the open thread twice. The first call gives changed true and the second changed false, and the read shows the thread as resolved.
// A thread that is resolved already gives changed false.
func CheckThreadResolve(r Reporter, target ThreadTarget) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	changed, err := target.ResolveThread(ctx, Seven, ThreadOpen)
	c.noError(err, "ResolveThread of the open thread")
	c.equal(changed, true, "the first resolve changed the thread")

	changed, err = target.ResolveThread(ctx, Seven, ThreadOpen)
	c.noError(err, "second ResolveThread of the open thread")
	c.equal(changed, false, "the second resolve changed the thread")

	c.equal(threadResolved(c, target), true, "the thread is resolved after the call")

	changed, err = target.ResolveThread(ctx, Seven, ThreadDone)
	c.noError(err, "ResolveThread of the resolved thread")
	c.equal(changed, false, "the resolve of a resolved thread changed it")
}

// threadResolved reads the threads of pull request seven and reports whether the open thread of the fixture is resolved.
func threadResolved(c check, target ThreadTarget) bool {
	threads, err := target.ReviewThreads(context.Background(), Seven)
	c.noError(err, "ReviewThreads after the call")

	open, _ := threadNamed(threads, ThreadOpen)

	return open.Resolved
}

// CheckThreadUnknown checks that an id that is no thread of the pull request is refused, and that the refusal writes nothing.
func CheckThreadUnknown(r Reporter, target ThreadTarget) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	_, err := target.ResolveThread(ctx, Seven, ThreadGone)
	c.isError(err, "ResolveThread of an id that is no thread")

	threads, err := target.ReviewThreads(ctx, Seven)
	c.noError(err, "ReviewThreads after the refusal")

	open, _ := threadNamed(threads, ThreadOpen)
	c.equal(open.Resolved, false, "the refusal resolved a thread")
}

// CheckThreadsMany checks that a pull request with more threads than one read gives is refused by the read and by the resolve, never cut.
func CheckThreadsMany(r Reporter, target ThreadTarget) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	_, err := target.ReviewThreads(ctx, ManyThreadsPull)
	c.isError(err, "ReviewThreads of a pull request with more than 100 threads")

	changed, err := target.ResolveThread(ctx, ManyThreadsPull, ThreadOpen)
	c.isError(err, "ResolveThread on a pull request with more than 100 threads")
	c.equal(changed, false, "a refused resolve changed a thread")
}

// CheckThreadsFail runs both thread methods on a forge whose commands all fail. Each must return an error and never a guess.
func CheckThreadsFail(r Reporter, target ThreadTarget) {
	r.Helper()

	check{r: r}.allFail(threadCalls(target))
}

func threadCalls(target ThreadTarget) []call {
	return []call{
		{"ReviewThreads", func(ctx context.Context) error { _, err := target.ReviewThreads(ctx, Seven); return err }},
		{"ResolveThread", func(ctx context.Context) error { _, err := target.ResolveThread(ctx, Seven, ThreadOpen); return err }},
	}
}

// The names of the labels and the milestones that the tag checks use. The target has the labels bug and Docs, the milestone v1, and neither the label nope nor the milestone v9.
// Issue seven has the labels bug and Docs and the milestone v1.
const (
	TagBug              = "bug"
	TagDocs             = "Docs"
	TagMilestone        = "v1"
	TagUnknownLabel     = "nope"
	TagUnknownMilestone = "v9"
)

// CheckTagsRead checks that Tags gives the labels and the milestone of issue seven, in the order of the forge and in the spelling of the forge.
func CheckTagsRead(r Reporter, target forge.Tagger) {
	r.Helper()

	c := check{r: r}

	tags, err := target.Tags(context.Background(), Seven)
	c.noError(err, "Tags")
	c.equal(tags, model.Tags{Labels: []string{TagBug, TagDocs}, Milestone: TagMilestone}, "the tags of issue seven")
}

// CheckTagsRefuse checks that a label or a milestone that the repository lacks is an error from Require, AddLabels and SetMilestone, and that a name with other case is no refusal.
// The check of the calls that a refusal made no write is the test of the adapter, which sees its own calls.
func CheckTagsRefuse(r Reporter, target forge.Tagger) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	c.noError(target.Require(ctx, []string{"BUG", TagDocs}, TagMilestone), "Require of the names that the repository has")
	c.isError(target.Require(ctx, []string{TagBug, TagUnknownLabel}, ""), "Require of a label that the repository lacks")
	c.isError(target.Require(ctx, nil, TagUnknownMilestone), "Require of a milestone that the repository lacks")
	c.isError(target.AddLabels(ctx, Seven, []string{TagBug, TagUnknownLabel}), "AddLabels of a label that the repository lacks")
	c.isError(target.SetMilestone(ctx, Seven, TagUnknownMilestone), "SetMilestone of a milestone that the repository lacks")
}

// CheckTagsWrite checks that the three writes accept names that the repository has. The write of a name with other case than the label is the same label.
func CheckTagsWrite(r Reporter, target forge.Tagger) {
	r.Helper()

	c, ctx := check{r: r}, context.Background()

	c.noError(target.AddLabels(ctx, Seven, []string{"BUG"}), "AddLabels")
	c.noError(target.RemoveLabels(ctx, Seven, []string{TagDocs}), "RemoveLabels")
	c.noError(target.SetMilestone(ctx, Seven, TagMilestone), "SetMilestone")
}

// CheckTagsFail runs every tag method on a forge whose commands all fail. Each must return an error and never a guess.
func CheckTagsFail(r Reporter, target forge.Tagger) {
	r.Helper()

	check{r: r}.allFail(tagCalls(target))
}

func tagCalls(target forge.Tagger) []call {
	return []call{
		{"Tags", func(ctx context.Context) error { _, err := target.Tags(ctx, Seven); return err }},
		{"Require", func(ctx context.Context) error { return target.Require(ctx, []string{TagBug}, TagMilestone) }},
		{"AddLabels", func(ctx context.Context) error { return target.AddLabels(ctx, Seven, []string{TagBug}) }},
		{"RemoveLabels", func(ctx context.Context) error { return target.RemoveLabels(ctx, Seven, []string{TagBug}) }},
		{"SetMilestone", func(ctx context.Context) error { return target.SetMilestone(ctx, Seven, TagMilestone) }},
	}
}

package main

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/beads"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/trello"
	"github.com/tobocop2/beehest/internal/store/trello/trellotest"
)

// authorForge is a forge that reads who wrote each issue and pull request, and fails the read of the number failing.
type authorForge struct {
	readForge

	authors map[int]model.Association
	failing int
	asked   []int
}

func (f *authorForge) Association(_ context.Context, number int) (model.Authored, error) {
	f.asked = append(f.asked, number)
	if number == f.failing {
		return model.Authored{}, errFake
	}

	return model.Authored{Association: f.authors[number]}, nil
}

// on is the pulls of project p with the tracker, whose forge and the GitHub access of whose tracker are both f.
func (f *authorForge) on(tracker model.TrackerName) pulls {
	project := config.Project{Project: model.Project{Name: "p", Tracker: tracker}}
	reads := func(model.Project) (forge.Forge, error) { return f, nil }

	return pulls{projects: map[string]config.Project{"p": project}, claims: claimsOf(tracker), forge: reads, issues: reads}
}

// claimsOf is the claim table of one project of the tracker. GitHub claims the bare numbers and any other tracker claims the rest, as the build registers them.
func claimsOf(tracker model.TrackerName) config.ClaimTable {
	claim := config.RestClaim()
	if tracker == storegithub.Tracker {
		claim = config.NumbersClaim()
	}

	table, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{tracker: {Claim: claim}}}.ClaimTable(map[string]config.Project{"p": {Project: model.Project{Tracker: tracker}}})
	if err != nil {
		panic(err)
	}

	return table
}

func TestIssueAuthor_ReadsWhoWroteTheIssueOfAGitHubItem(t *testing.T) {
	t.Parallel()

	f := &authorForge{authors: map[int]model.Association{7: model.AssociationContributor}}

	issue, err := f.on(storegithub.Tracker).IssueAuthor(t.Context(), "p", "7")

	require.NoError(t, err)
	assert.Equal(t, model.Authored{Number: 7, Association: model.AssociationContributor}, issue)
	assert.Equal(t, []int{7}, f.asked, "the issue is read once, and no pull request is looked up")
}

func TestIssueAuthor_AGitHubTrackerWithNoForgeKeyReadsTheIssueThroughItsOwnAccess(t *testing.T) {
	t.Parallel()

	f := &authorForge{authors: map[int]model.Association{7: model.AssociationNone}}
	over := pulls{
		projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Tracker: storegithub.Tracker}}},
		claims:   claimsOf(storegithub.Tracker),
		forge:    func(model.Project) (forge.Forge, error) { return nil, forge.ErrNoForge },
		issues:   func(model.Project) (forge.Forge, error) { return f, nil },
	}

	issue, err := over.IssueAuthor(t.Context(), "p", "7")

	require.NoError(t, err)
	assert.Equal(t, model.Authored{Number: 7, Association: model.AssociationNone}, issue, "a project with no forge key still reads who wrote its issue")
}

func TestIssueAuthor_AGitHubItemThatIsNotANumberReadsNoIssue(t *testing.T) {
	t.Parallel()

	f := &authorForge{authors: map[int]model.Association{7: model.AssociationNone}}

	issue, err := f.on(storegithub.Tracker).IssueAuthor(t.Context(), "p", "bb-7")

	require.NoError(t, err)
	assert.Zero(t, issue)
	assert.Empty(t, f.asked)
}

// namedTracker is a tracker that names who created each item, and counts how often it closes.
type namedTracker struct {
	store.Tracker

	authors map[string]model.Association
	err     error
	closed  int
}

func (n *namedTracker) Author(_ context.Context, id string) (model.Association, error) {
	return n.authors[id], n.err
}

func (n *namedTracker) Close() error {
	n.closed++

	return nil
}

// silentTracker is a tracker that cannot name an author, and counts how often it closes.
type silentTracker struct {
	store.Tracker

	closed int
}

func (s *silentTracker) Close() error {
	s.closed++

	return nil
}

// withTracker is the pulls of project p with the tracker, built by the function.
func withTracker(tracker model.TrackerName, build trackerBuilder) pulls {
	return pulls{projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Tracker: tracker}}}, tracker: build}
}

// give is a tracker builder that returns the tracker and the error.
func give(built store.Tracker, err error) trackerBuilder {
	return func(context.Context, model.Project) (store.Tracker, error) { return built, err }
}

func TestIssueAuthor_AnItemOfAnotherTrackerAsksThatTracker(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		tracker model.TrackerName
		item    string
	}{
		"a card of Trello":                   {trello.Tracker, "tr-abc12345"},
		"a numbered item of the local store": {local.Tracker, "7"},
		"an item of beads":                   {beads.Tracker, "bb-7"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tracker := &namedTracker{authors: map[string]model.Association{test.item: model.AssociationMember}}

			issue, err := withTracker(test.tracker, give(tracker, nil)).IssueAuthor(t.Context(), "p", test.item)

			require.NoError(t, err)
			assert.Equal(t, model.Authored{Association: model.AssociationMember, Named: true}, issue)
			assert.True(t, issue.Foreign(), "an item with no issue number is judged by the author that its tracker named")
			assert.Equal(t, 1, tracker.closed)
		})
	}
}

func TestIssueAuthor_ACardThatAStrangerCreatedOnTrelloIsForeignAndOneOfTheOwnerIsNot(t *testing.T) {
	t.Parallel()

	fake := trellotest.New(t)
	fake.AddCard(trellotest.Card{ShortLink: "abc12345", Name: "mine", Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "def67890", Name: "a stranger's", Creator: trellotest.Other})

	built, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: fake.Doer(), BaseURL: fake.BaseURL()})
	require.NoError(t, err)

	reads := withTracker(trello.Tracker, give(built, nil))

	mine, err := reads.IssueAuthor(t.Context(), "p", "tr-abc12345")
	require.NoError(t, err)
	assert.False(t, mine.Foreign())

	theirs, err := reads.IssueAuthor(t.Context(), "p", "tr-def67890")
	require.NoError(t, err)
	assert.True(t, theirs.Foreign(), "a card of a stranger is foreign, as the issue of a stranger on GitHub is")
}

func TestIssueAuthor_AnItemOfARoundHasNoTrackerIssueAndAsksNoTracker(t *testing.T) {
	t.Parallel()

	built := 0
	build := func(context.Context, model.Project) (store.Tracker, error) {
		built++

		return &namedTracker{}, nil
	}

	issue, err := withTracker(trello.Tracker, build).IssueAuthor(t.Context(), "p", "round/main")

	require.NoError(t, err)
	assert.Zero(t, issue)
	assert.Zero(t, built)
}

func TestIssueAuthor_ATrackerThatCannotNameTheAuthorIsAnError(t *testing.T) {
	t.Parallel()

	silent := &silentTracker{}
	named := &namedTracker{err: errFake}

	for name, test := range map[string]struct {
		over   pulls
		want   string
		closed func() int
	}{
		"a build that cannot open the tracker": {
			over: withTracker(trello.Tracker, nil), want: errNoAuthorReads.Error(), closed: func() int { return 0 },
		},
		"a tracker that fails to open": {
			over: withTracker(trello.Tracker, give(nil, errFake)), want: errFake.Error(), closed: func() int { return 0 },
		},
		"a tracker with no read of its authors": {
			over: withTracker(trello.Tracker, give(silent, nil)), want: "cannot read who created an item", closed: func() int { return silent.closed },
		},
		"a read of the author that fails": {
			over: withTracker(trello.Tracker, give(named, nil)), want: errFake.Error(), closed: func() int { return named.closed },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			issue, err := test.over.IssueAuthor(t.Context(), "p", "tr-abc12345")

			require.ErrorContains(t, err, test.want)
			assert.Zero(t, issue)
			assert.LessOrEqual(t, test.closed(), 1, "the tracker closes at most once")
		})
	}
}

func TestSameItem_TwoIdsNameOneItemOnlyAsTheTrackerKeysThem(t *testing.T) {
	t.Parallel()

	tooBig := "99999999999999999999"

	for name, test := range map[string]struct {
		tracker model.TrackerName
		a, b    string
		same    bool
	}{
		"the same text in the local store":               {local.Tracker, "fix-login", "fix-login", true},
		"two numbers of one value in the local store":    {local.Tracker, "0412", "412", false},
		"two numbers of one value in beads":              {beads.Tracker, "0412", "412", false},
		"two numbers of one issue on GitHub":             {storegithub.Tracker, "0412", "412", true},
		"two numbers of two issues on GitHub":            {storegithub.Tracker, "412", "413", false},
		"a number and an id that is no number on GitHub": {storegithub.Tracker, "412", "bb-412", false},
		"two ids that are no numbers on GitHub":          {storegithub.Tracker, "bb-7", "BB-7", false},
		"a number past the range of an issue on GitHub":  {storegithub.Tracker, "0" + tooBig, tooBig, false},
		"the same number past the range of an issue":     {storegithub.Tracker, tooBig, tooBig, true},
		"a number with a mark on GitHub":                 {storegithub.Tracker, "#412", "412", false},
		"a signed number on GitHub":                      {storegithub.Tracker, "+412", "412", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			over := (&authorForge{}).on(test.tracker)

			for _, pair := range [][2]string{{test.a, test.b}, {test.b, test.a}} {
				same, err := over.SameItem("p", pair[0], pair[1])

				require.NoError(t, err)
				assert.Equal(t, test.same, same, "%s and %s", pair[0], pair[1])
			}
		})
	}
}

func TestSameItem_AnUnknownProjectIsAnError(t *testing.T) {
	t.Parallel()

	_, err := (&authorForge{}).on(storegithub.Tracker).SameItem("zzz", "0412", "412")

	require.ErrorIs(t, err, errUnknownProject)
}

func TestIssueAuthor_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	github := map[string]config.Project{"p": {Project: model.Project{Name: "p", Tracker: storegithub.Tracker}}}

	for name, test := range map[string]struct {
		over    pulls
		project string
		want    error
	}{
		"an unknown project":                  {over: (&authorForge{}).on(storegithub.Tracker), project: "zzz", want: errUnknownProject},
		"the read of the issue":               {over: (&authorForge{failing: 7}).on(storegithub.Tracker), project: "p", want: errFake},
		"a forge that cannot read it":         {over: pulls{projects: github, claims: claimsOf(storegithub.Tracker), issues: func(model.Project) (forge.Forge, error) { return &pullForge{}, nil }}, project: "p", want: forge.ErrNoCapability},
		"a build with no access to the issue": {over: pulls{projects: github, claims: claimsOf(storegithub.Tracker)}, project: "p", want: errNoIssueReads},
		"an access that cannot be built":      {over: pulls{projects: github, claims: claimsOf(storegithub.Tracker), issues: func(model.Project) (forge.Forge, error) { return nil, errFake }}, project: "p", want: errFake},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := test.over.IssueAuthor(t.Context(), test.project, "7")

			require.ErrorIs(t, err, test.want)
		})
	}
}

func TestIssueAuthor_AGitHubItemTooLongForAnIssueNumberIsAnError(t *testing.T) {
	t.Parallel()

	f := &authorForge{}

	_, err := f.on(storegithub.Tracker).IssueAuthor(t.Context(), "p", "99999999999999999999999")

	require.ErrorContains(t, err, "item 99999999999999999999999 is not the number of an issue")
	assert.Empty(t, f.asked)
}

// turningForge is a forge whose open list finds another pull request on each call: the number at the index of the call, and the last one repeats.
// It reads who wrote each one and its facts, so a test can see that the author and the facts name the same pull request.
type turningForge struct {
	preflightForge

	opens   []int
	authors map[int]model.Association
	calls   int
	asked   []int
}

func (f *turningForge) PRList(_ context.Context, _ int, args ...string) ([]model.PullRequest, error) {
	if slices.Contains(args, "--search") || !slices.Contains(args, "open") {
		return nil, nil
	}

	f.calls++

	return []model.PullRequest{{Number: f.opens[min(f.calls, len(f.opens))-1]}}, nil
}

func (f *turningForge) Association(_ context.Context, number int) (model.Authored, error) {
	f.asked = append(f.asked, number)

	return model.Authored{Association: f.authors[number]}, nil
}

func (f *turningForge) PullRead(_ context.Context, pr int) (model.PullFacts, error) {
	f.reads = append(f.reads, pr)

	return model.PullFacts{Number: pr, State: "OPEN"}, nil
}

func (f *turningForge) over() pulls {
	return pulls{projects: map[string]config.Project{"p": {}}, forge: func(model.Project) (forge.Forge, error) { return f, nil }}
}

func TestReadPull_TheAuthorIsOfThePullRequestThatTheSameLookupFound(t *testing.T) {
	t.Parallel()

	f := &turningForge{opens: []int{31, 40}, authors: map[int]model.Association{31: model.AssociationOwner, 40: model.AssociationContributor}}

	first, err := f.over().ReadPull(t.Context(), "p", "7", true)
	require.NoError(t, err)

	second, err := f.over().ReadPull(t.Context(), "p", "7", true)
	require.NoError(t, err)

	assert.Equal(t, model.Authored{Number: 31, Association: model.AssociationOwner}, first.Authored())
	assert.Equal(t, model.Authored{Number: 40, Association: model.AssociationContributor}, second.Authored(), "a lookup that finds another pull request carries the author of that one")
	assert.Equal(t, []int{31, 40}, f.asked)
	assert.Equal(t, f.reads, f.asked, "the author and the facts are read on the same number")
	assert.Equal(t, 2, f.calls, "each read looks the pull request up once")
}

func TestPreflight_TheResultNamesThePullRequestThatItJudgedWithItsAuthor(t *testing.T) {
	t.Parallel()

	f := &turningForge{opens: []int{31, 40}, authors: map[int]model.Association{31: model.AssociationOwner, 40: model.AssociationContributor}}
	f.state = "OPEN"

	first, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)
	require.NoError(t, err)

	second, err := f.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)
	require.NoError(t, err)

	assert.Equal(t, model.Authored{Number: 31, Association: model.AssociationOwner}, first.Pull)
	assert.Equal(t, model.Authored{Number: 40, Association: model.AssociationContributor}, second.Pull)
	assert.Equal(t, f.reads, f.asked, "the author and the judged pull request are read on the same number")
	assert.Equal(t, 2, f.calls, "each preflight looks the pull request up once")
}

func TestReadPullAndPreflight_AFailedReadOfTheAuthorIsAnError(t *testing.T) {
	t.Parallel()

	f := &authorForge{readForge: readForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"open": {{Number: 31}}}, state: "OPEN"}}, failing: 31}

	_, err := f.on(beads.Tracker).ReadPull(t.Context(), "p", "7", true)
	require.ErrorIs(t, err, errFake)
	assert.Empty(t, f.reads, "no facts are read for a pull request whose author is unknown")

	g := &preflightForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"open": {{Number: 31}}}, state: "OPEN"}, failing: 31}

	_, err = g.over().Preflight(t.Context(), "p", "bb-1", preflight.Request{}, true)
	require.ErrorIs(t, err, errFake)
	assert.Empty(t, g.reads, "no pull request is judged whose author is unknown")
}

func TestReadPullAndPreflight_ACallerThatAsksForNoAuthorMakesNoAuthorReadAndCannotFailOnOne(t *testing.T) {
	t.Parallel()

	f := &authorForge{readForge: readForge{pullForge: pullForge{listed: map[string][]model.PullRequest{"open": {{Number: 88}}}, state: "OPEN"}}, failing: 88}

	facts, err := f.on(beads.Tracker).ReadPull(t.Context(), "p", "other", false)
	require.NoError(t, err, "the read of the author of #88 would fail, and it is not made")
	assert.Equal(t, model.Authored{Number: 88}, facts.Authored(), "the facts name the pull request and no author")
	assert.Equal(t, []int{88}, f.reads, "the facts are read on the number of the one lookup")
	assert.Empty(t, f.asked, "no author is read")

	g := &turningForge{opens: []int{88}, authors: map[int]model.Association{88: model.AssociationContributor}}
	g.state = "OPEN"

	result, err := g.over().Preflight(t.Context(), "p", "other", preflight.Request{}, false)
	require.NoError(t, err)
	assert.Equal(t, model.Authored{Number: 88}, result.Pull, "the result names the pull request that it judged and no author")
	assert.Equal(t, []int{88}, g.reads)
	assert.Empty(t, g.asked, "no author is read")
	assert.Equal(t, 1, g.calls, "the preflight looks the pull request up once")
}

func TestNoneHostsOf_PassesOnlyAProjectThatDeclaresItsHostWithNoCredentials(t *testing.T) {
	t.Parallel()

	declared := func(credentials model.HostCredentials) map[string]config.Project {
		return map[string]config.Project{"p": {Project: projectOnTwoClusters(credentials)}}
	}

	for name, test := range map[string]struct {
		projects map[string]config.Project
		want     error
	}{
		"an unknown project":           {projects: map[string]config.Project{}, want: errUnknownProject},
		"a project with no host block": {projects: map[string]config.Project{"p": {Project: model.Project{Name: "p"}}}, want: program.ErrNoNoneHost},
		"a host with no key":           {projects: declared(""), want: program.ErrNoNoneHost},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var checked []string

			check := program.NoneHostsOf(config.Config{Projects: test.projects}, tableOfCheckedHosts("", &checked).checkHosts)

			require.ErrorIs(t, check(t.Context(), "p"), test.want)
			assert.Empty(t, checked, "the refusal runs no credential check")
		})
	}

	var checked []string

	require.NoError(t, program.NoneHostsOf(config.Config{Projects: declared(model.HostCredentialsNone)}, tableOfCheckedHosts("", &checked).checkHosts)(t.Context(), "p"))
	assert.Equal(t, []string{"gpu", "gpu-b"}, checked, "a declared host passes the check of every cluster")

	checked = nil
	err := program.NoneHostsOf(config.Config{Projects: declared(model.HostCredentialsNone)}, tableOfCheckedHosts("gpu-b", &checked).checkHosts)(t.Context(), "p")
	require.ErrorContains(t, err, "the build host gpu-b gets the SSH agent")
}

func TestHostStop_CheckCredentialsAsksTheCheckOfTheBuild(t *testing.T) {
	t.Parallel()

	var asked string

	stop := hostStop{credentials: func(_ context.Context, project string) error {
		asked = project

		return errFake
	}}

	require.ErrorIs(t, stop.CheckCredentials(t.Context(), "p"), errFake)
	assert.Equal(t, "p", asked)
}

// askedResolver is a claim resolver that records each id it is asked about.
type askedResolver struct {
	numbers model.TrackerName
	owner   model.TrackerName
	failing error
	asked   []string
}

func (a *askedResolver) NumbersTracker() (model.TrackerName, bool) { return a.numbers, a.numbers != "" }

func (a *askedResolver) TrackerOf(id string) (model.TrackerName, error) {
	a.asked = append(a.asked, id)

	return a.owner, a.failing
}

func TestClaims_AnOwnerReadThatFailsGivesNoIssueNumber(t *testing.T) {
	t.Parallel()

	resolver := &askedResolver{numbers: storegithub.Tracker, owner: storegithub.Tracker, failing: errFake}

	number, err := issueNumber(resolver, storegithub.Tracker, "412")

	require.NoError(t, err)
	assert.Zero(t, number, "an item that the table cannot place is no issue")
	assert.Equal(t, []string{"412"}, resolver.asked)
}

func TestClaims_TheIssueNumberOfAnItemAsksTheNumbersClaimOfTheTracker(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		item string
		want int
	}{"a number": {"412", 412}, "a number with a leading zero": {"0412", 412}} {
		resolver := &askedResolver{numbers: storegithub.Tracker, owner: storegithub.Tracker}

		number, err := issueNumber(resolver, storegithub.Tracker, test.item)

		require.NoError(t, err, name)
		assert.Equal(t, test.want, number, name)
		assert.Equal(t, []string{test.item}, resolver.asked, name)
	}

	number, err := issueNumber(claimsOf(storegithub.Tracker), storegithub.Tracker, "412")
	require.NoError(t, err)
	assert.Equal(t, 412, number, "the table of the build claims the numbers for GitHub")
}

func TestClaims_AnItemOfAnotherClaimIsNoIssueNumber(t *testing.T) {
	t.Parallel()

	for name, resolver := range map[string]*askedResolver{
		"a table with no numbers claim":          {owner: local.Tracker},
		"a table whose rest claim is this one":   {owner: storegithub.Tracker},
		"a numbers claim of another tracker":     {numbers: trello.Tracker, owner: trello.Tracker},
		"an item that another tracker owns":      {numbers: storegithub.Tracker, owner: local.Tracker},
		"an item that no tracker owns":           {numbers: storegithub.Tracker},
		"a number of a tracker with its own ids": {numbers: local.Tracker, owner: local.Tracker},
	} {
		number, err := issueNumber(resolver, storegithub.Tracker, "412")

		require.NoError(t, err, name)
		assert.Zero(t, number, name)
	}

	number, err := issueNumber(claimsOf(local.Tracker), local.Tracker, "412")
	require.NoError(t, err)
	assert.Zero(t, number, "a number in a local project is no issue")
}

func TestClaims_AnInvalidItemIdIsRefusedBeforeItReachesTheResolver(t *testing.T) {
	t.Parallel()

	for _, item := range []string{"a b", "../x", "#412", "+412", "", "x/y"} {
		resolver := &askedResolver{numbers: storegithub.Tracker, owner: storegithub.Tracker}

		number, err := issueNumber(resolver, storegithub.Tracker, item)

		require.NoError(t, err, item)
		assert.Zero(t, number, item)
		assert.Empty(t, resolver.asked, "the resolver is not asked about %q", item)
	}
}

func TestClaims_TheLifeOfTheEngineReadsTheClaimTableOfTheConfig(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{Name: "p", Tracker: storegithub.Tracker}}
	cfg := config.Config{Projects: map[string]config.Project{"p": project}, Claims: claimsOf(storegithub.Tracker)}

	same, err := newLife(cfg, newAdapters(nil, nil, nil), worktrees{}).SameItem("p", "0412", "412")

	require.NoError(t, err)
	assert.True(t, same, "two numbers of one issue name one item when the config claims the numbers for GitHub")

	same, err = newLife(config.Config{Projects: cfg.Projects}, newAdapters(nil, nil, nil), worktrees{}).SameItem("p", "0412", "412")

	require.NoError(t, err)
	assert.False(t, same, "a config that holds no claim table names no issue number")
}

func TestPullAuthor_ReadsWhoWroteThePullRequestWithTheNumber(t *testing.T) {
	t.Parallel()

	f := &authorForge{authors: map[int]model.Association{41: model.AssociationContributor}, failing: 42}
	p := f.on(storegithub.Tracker)

	pull, err := p.PullAuthor(t.Context(), "p", "7", 41)

	require.NoError(t, err)
	assert.Equal(t, model.Authored{Number: 41, Association: model.AssociationContributor}, pull)
	assert.Equal(t, []int{41}, f.asked, "the number is read once, and the pull request of the item is not looked up")

	_, err = p.PullAuthor(t.Context(), "p", "7", 42)
	require.ErrorIs(t, err, errFake)

	_, err = p.PullAuthor(t.Context(), "nowhere", "7", 41)
	require.ErrorIs(t, err, errUnknownProject)
}

func TestPullAuthor_WithNoNumberReadsWhoWroteThePullRequestOfTheItem(t *testing.T) {
	t.Parallel()

	f := &turningForge{opens: []int{31}, authors: map[int]model.Association{31: model.AssociationContributor}}

	pull, err := f.over().PullAuthor(t.Context(), "p", "7", 0)
	require.NoError(t, err)
	assert.Equal(t, model.Authored{Number: 31, Association: model.AssociationContributor}, pull)
}

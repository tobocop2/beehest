package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
	"github.com/tobocop2/beehest/internal/roundcut"
	"github.com/tobocop2/beehest/internal/roundintegration"
	"github.com/tobocop2/beehest/internal/roundsync"
	"github.com/tobocop2/beehest/internal/takeover"
)

var errRoundForge = errors.New("the forge answered 502")

// roundForge is a forge that holds each optional write side of a round. Every read that the tests reach answers err when it is set. The methods it does not define panic.
type roundForge struct {
	forge.Forge

	err   error
	ahead int

	// created holds each pull request that a call opened.
	created []model.NewPull
}

func (f *roundForge) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	return model.PullRequest{}, f.err
}

func (f *roundForge) PRList(context.Context, int, ...string) ([]model.PullRequest, error) {
	return nil, f.err
}

func (f *roundForge) OpenPulls(context.Context, string) ([]model.OpenPull, error) {
	return nil, f.err
}

func (f *roundForge) CommitsAhead(context.Context, string, string) (int, error) {
	return f.ahead, f.err
}

func (f *roundForge) MergeBranch(context.Context, string, string) (string, error) { return "", f.err }

func (f *roundForge) ClosePR(context.Context, int, string) error { return f.err }

func (f *roundForge) CreatePR(_ context.Context, req model.NewPull) (int, error) {
	f.created = append(f.created, req)

	return 11, f.err
}

func (f *roundForge) BranchRef(context.Context, string) (string, bool, error) {
	return "tip", true, f.err
}

func (f *roundForge) SetBody(context.Context, int, string) error { return f.err }

func (f *roundForge) SetTitle(context.Context, int, string) error { return f.err }

// roundPulls returns the pulls of the project p, which has the forge built.
func roundPulls(built forge.Forge, label string) pulls {
	return pulls{
		projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", PRLabel: label, Repo: "acme/app"}}},
		forge:    func(model.Project) (forge.Forge, error) { return built, nil },
	}
}

// revertForge holds one open integration pull request, and two merged ones: a fix, and a revert of the fix that names the repository repo.
type revertForge struct {
	roundForge

	repo string
	body *string
}

func (f revertForge) PRList(_ context.Context, _ int, args ...string) ([]model.PullRequest, error) {
	branch, state := "12", "MERGED"
	if !slices.Contains(args, "merged") {
		state = "OPEN"

		return []model.PullRequest{{Number: 5, State: &state, CrossRepository: new(bool)}}, nil
	}

	revert := "revert-7"

	return []model.PullRequest{
		{Number: 7, State: &state, HeadRefName: &branch, Body: "Closes #12"},
		{Number: 9, State: &state, HeadRefName: &revert, Body: "Reverts " + f.repo + "#7"},
	}, nil
}

func (f revertForge) SetBody(_ context.Context, _ int, body string) error {
	*f.body = body

	return nil
}

func TestRoundWrites_ARevertCountsOnlyWhenItNamesTheRepositoryOfTheProject(t *testing.T) {
	t.Parallel()

	for repo, closes := range map[string]bool{"acme/app": false, "other/app": true} {
		var body string

		writes := roundWrites{pulls: roundPulls(&revertForge{repo: repo, body: &body}, "")}
		_, err := writes.Integrate(t.Context(), "p", roundintegration.Request{Base: "round-i", Into: "main"})

		require.NoError(t, err, repo)
		assert.Equal(t, closes, strings.Contains(body, "- Closes #12"), repo+": "+body)
	}
}

func TestRoundWrites_ASyncThatFindsNothingAheadIsCurrent(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(&roundForge{}, "")}

	result, err := writes.Sync(t.Context(), "p", roundsync.Request{Base: "round-i", Trunk: "main"})

	require.NoError(t, err)
	assert.Equal(t, roundsync.Current, result.State)
}

func TestRoundWrites_AFailedReadOfTheForgeEndsEachWriteWithItsError(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(&roundForge{err: errRoundForge}, "")}
	ctx := t.Context()

	_, err := writes.Sync(ctx, "p", roundsync.Request{Base: "round-i", Trunk: "main"})
	require.ErrorIs(t, err, errRoundForge)

	_, err = writes.Land(ctx, "p", roundsync.LandRequest{PR: 7, Head: "h", BaseTip: "t"})
	require.ErrorIs(t, err, errRoundForge)

	_, err = writes.Integrate(ctx, "p", roundintegration.Request{Base: "round-i", Into: "main"})
	require.ErrorIs(t, err, errRoundForge)
}

func TestRoundWrites_ACutThatCannotReadThePullRequestIsRefusedWithLines(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(&roundForge{err: errRoundForge}, "")}

	result, err := writes.Cut(t.Context(), "p", roundcut.Request{Cut: roundcut.Cut{Roman: "ii", OldPR: 9, OldBase: "round-i", NewBase: "round-ii", Trunk: "main"}})

	require.NoError(t, err)
	assert.Equal(t, roundcut.Refused, result.Stop)
	assert.NotEmpty(t, result.Lines)
}

func TestRoundWrites_AForgeWithoutAWriteSideRefusesTheWriteThatNeedsIt(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(plainForge{}, "")}
	ctx := t.Context()

	_, err := writes.Sync(ctx, "p", roundsync.Request{})
	require.ErrorIs(t, err, forge.ErrNoCapability)

	_, err = writes.Land(ctx, "p", roundsync.LandRequest{})
	require.ErrorIs(t, err, forge.ErrNoCapability)

	_, err = writes.Integrate(ctx, "p", roundintegration.Request{})
	require.ErrorIs(t, err, forge.ErrNoCapability)
}

func TestRoundWrites_AProjectThatTheConfigLacksIsRefusedByEachWrite(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(&roundForge{}, "")}
	ctx := t.Context()

	_, err := writes.Sync(ctx, "missing", roundsync.Request{})
	require.ErrorIs(t, err, errUnknownProject)

	_, err = writes.Land(ctx, "missing", roundsync.LandRequest{})
	require.ErrorIs(t, err, errUnknownProject)

	_, err = writes.Cut(ctx, "missing", roundcut.Request{})
	require.ErrorIs(t, err, errUnknownProject)

	_, err = writes.Integrate(ctx, "missing", roundintegration.Request{})
	require.ErrorIs(t, err, errUnknownProject)

	_, err = writes.Take(ctx, "missing", flow.TakeRequest{})
	require.ErrorIs(t, err, errUnknownProject)
}

func TestRoundWrites_ARoundBranchWithNoCommitThatTheTrunkLacksGetsNoIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	built := &roundForge{ahead: 0}

	result, err := roundWrites{pulls: roundPulls(built, "")}.Integrate(t.Context(), "p", roundintegration.Request{Base: "round-i", Into: "main"})

	require.NoError(t, err)
	assert.Equal(t, roundintegration.Result{PR: 0, State: roundintegration.StateEmpty}, result)
	assert.Empty(t, built.created)
}

func TestRoundWrites_ALabelThatTheCallNamesWinsOverTheLabelOfTheProject(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(&roundForge{}, "beehest")}

	assert.Equal(t, "beehest", writes.label("p", ""))
	assert.Equal(t, "round", writes.label("p", "round"))
}

func TestRoundWrites_TheSyncAndTheIntegrationPullRequestsCarryThePRLabelOfTheProject(t *testing.T) {
	t.Parallel()

	built := &roundForge{ahead: 1}
	writes := roundWrites{pulls: roundPulls(built, "made-by-beehest")}
	ctx := t.Context()

	synced, err := writes.Sync(ctx, "p", roundsync.Request{Base: "round-i", Trunk: "main"})
	require.NoError(t, err)
	assert.Equal(t, roundsync.Synced, synced.State)

	_, err = writes.Integrate(ctx, "p", roundintegration.Request{Base: "round-i", Into: "main"})
	require.NoError(t, err)

	require.Len(t, built.created, 2)
	assert.Equal(t, "made-by-beehest", built.created[0].Label, "the sync pull request")
	assert.Equal(t, "made-by-beehest", built.created[1].Label, "the integration pull request")
}

// ghAs puts a gh on the PATH that prints the GH_TOKEN of its environment, and returns the folder of the program.
func ghAs(t *testing.T) string {
	t.Helper()

	folder := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(folder, "gh"), "#!/bin/sh\nprintf '%s' \"${GH_TOKEN:-unset}\"\n"))
	t.Setenv("PATH", folder)
	t.Setenv("GH_TOKEN", "owner-token")

	return folder
}

func TestRoundWrites_TheGhOfATakeRunsWithTheTokenOfTheLoadedWriterAndNeverTheTokenOfTheOwner(t *testing.T) { //nolint:paralleltest // ghAs sets the environment of the process
	folder := ghAs(t)

	pull := roundPulls(&roundForge{}, "")
	project := pull.projects["p"]
	project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {}}
	pull.projects["p"] = project
	pull.writers = &writers{byProject: map[string]writerRole{"p": {token: writerToken}}, env: map[string]string{"PATH": folder}}

	settings, err := roundWrites{pulls: pull}.takeSettings("p", flow.TakeRequest{})

	require.NoError(t, err)
	assert.Equal(t, writerToken, settings.Gh.Run(t.Context(), []string{"pr", "view"}).Stdout)
}

func TestRoundWrites_TheGhOfATakeInAProjectWithNoCredentialsRunsAsTheLoginOfTheOwner(t *testing.T) { //nolint:paralleltest // ghAs sets the environment of the process
	ghAs(t)

	settings, err := roundWrites{pulls: roundPulls(&roundForge{}, "")}.takeSettings("p", flow.TakeRequest{})

	require.NoError(t, err)
	assert.Equal(t, "owner-token", settings.Gh.Run(t.Context(), []string{"pr", "view"}).Stdout)
}

func TestRoundWrites_TheSettingsOfATakeCarryTheNameTheHoursAndTheClockOfTheRequest(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 23, 12, 0, 0, 0, time.UTC)
	req := flow.TakeRequest{Request: takeover.Request{PR: 7, Mode: takeover.ModeTake}, Me: "owner", Idle: 3 * time.Hour, Grace: 90 * time.Minute, Now: now}

	settings, err := roundWrites{pulls: roundPulls(&roundForge{}, "")}.takeSettings("p", req)

	require.NoError(t, err)
	assert.Equal(t, "owner", settings.Me)
	assert.Equal(t, 3*time.Hour, settings.Idle)
	assert.Equal(t, 90*time.Minute, settings.Grace)
	assert.Equal(t, now, settings.Now)
}

func TestRoundWrites_ATakeReadsThePullRequestThroughTheForgeOfTheProject(t *testing.T) {
	t.Parallel()

	writes := roundWrites{pulls: roundPulls(&roundForge{err: errRoundForge}, "")}

	_, err := writes.Take(t.Context(), "p", flow.TakeRequest{Request: takeover.Request{PR: 7, Mode: takeover.ModeApply}, Me: "owner", Idle: time.Hour, Grace: time.Hour})

	require.ErrorIs(t, err, errRoundForge)
}

func TestRoundWrites_ATakeInAProjectWhoseWriterIsNotLoadedFailsBeforeAnyRead(t *testing.T) {
	t.Parallel()

	pull := roundPulls(&roundForge{}, "")
	project := pull.projects["p"]
	project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {}}
	pull.projects["p"] = project

	_, err := roundWrites{pulls: pull}.Take(t.Context(), "p", flow.TakeRequest{})

	require.ErrorIs(t, err, reach.ErrNotLoaded)
}

func TestClaimHeld_PassesBecauseTheEngineWritesOnlyUnderTheClaimOfTheRun(t *testing.T) {
	t.Parallel()

	require.NoError(t, claimHeld(t.Context()))
}

func TestInRepo_AddsTheRepositoryToEachCallOfGhWithoutChangingTheArguments(t *testing.T) {
	t.Parallel()

	spy := &argSpy{}
	args := []string{"pr", "view", "7"}

	inRepo{run: spy, repo: "acme/app"}.Run(t.Context(), args)

	assert.Equal(t, []string{"pr", "view", "7", "-R", "acme/app"}, spy.args)
	assert.Equal(t, []string{"pr", "view", "7"}, args, "the arguments of the caller stay as they were")
}

// argSpy keeps the arguments of the last call.
type argSpy struct{ args []string }

func (s *argSpy) Run(_ context.Context, args []string) model.CommandResult {
	s.args = args

	return model.CommandResult{}
}

// syncOnly holds the Syncer ability and no other.
type syncOnly struct{ plainForge }

func (syncOnly) CommitsAhead(context.Context, string, string) (int, error) { return 0, nil }

func (syncOnly) MergeBranch(context.Context, string, string) (string, error) { return "", nil }

func TestRoundWrites_SyncAndLandNeedTheSyncerAndTheOpenerAndNameTheOneThatIsMissing(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	for name, built := range map[string]forge.Forge{
		string(forge.AbilityOpener): syncOnly{},
		string(forge.AbilitySyncer): openOnly{inner: &roundForge{}},
	} {
		_, err := roundWrites{pulls: roundPulls(built, "")}.Sync(ctx, "p", roundsync.Request{})

		require.ErrorIs(t, err, forge.ErrNoCapability, "sync, missing "+name)
		require.ErrorContains(t, err, name, "sync, missing "+name)

		_, err = roundWrites{pulls: roundPulls(built, "")}.Land(ctx, "p", roundsync.LandRequest{})

		require.ErrorIs(t, err, forge.ErrNoCapability, "land, missing "+name)
		require.ErrorContains(t, err, name, "land, missing "+name)
	}
}

// landForge is a round forge whose sync pull request is an open draft at the head tip, and that records the status posts, the ready mark and the merge in order.
type landForge struct {
	*roundForge

	writes []string
	// reviews are the reviews of the sync pull request.
	reviews []model.Review
	// approvalReads counts the reads that look for an approval.
	approvalReads int
	// login is the login that the forge posts as, and loginErr fails the read of it.
	login    string
	loginErr error
}

func (f *landForge) Login(context.Context) (string, error) { return f.login, f.loginErr }

func (f *landForge) Committers(context.Context, int) ([]model.Committer, error) {
	f.approvalReads++

	return nil, nil
}

func (f *landForge) Reviews(context.Context, int) ([]model.Review, error) {
	f.approvalReads++

	return f.reviews, nil
}

func (f *landForge) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	open, branch, draft := "OPEN", "sync/round-i/abc", true

	return model.PullRequest{State: &open, BaseRefName: &branch, HeadRefName: &branch, IsDraft: &draft}, nil
}

func (f *landForge) PostStatus(_ context.Context, status model.CommitStatus) error {
	f.writes = append(f.writes, "status "+status.Context+" "+string(status.State)+" "+status.SHA)

	return nil
}

func (*landForge) ReadStatuses(context.Context, string, string) ([]model.PostedStatus, error) {
	return nil, nil
}

func (f *landForge) Protection(context.Context, string) (model.Protection, error) {
	return model.Protection{}, nil
}

func (f *landForge) SetDraft(_ context.Context, _ int, draft bool) error {
	f.writes = append(f.writes, "draft "+strconv.FormatBool(draft))

	return nil
}

func (f *landForge) MergePR(_ context.Context, pr int, sha string) error {
	f.writes = append(f.writes, "merge "+strconv.Itoa(pr)+" "+sha)

	return nil
}

// landingOf lands the sync pull request at the head tip with the gate status, as a project with a writer role, over the forge.
func landingOf(t *testing.T, built *landForge) (roundsync.Result, error) {
	t.Helper()

	pull := roundPulls(built, "")
	project := pull.projects["p"]
	project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {}}
	pull.projects["p"] = project
	statuses := []model.CommitStatus{{SHA: "tip", Context: model.ContextGate, State: model.StatusSuccess}}

	return roundWrites{pulls: pull}.Land(t.Context(), "p", roundsync.LandRequest{PR: 7, Head: "tip", BaseTip: "tip", Statuses: statuses})
}

// writerLanding lands the sync pull request over the forge with the reviews, as the account of the login, and returns the writes in order.
func writerLanding(t *testing.T, login string, reviews []model.Review) []string {
	t.Helper()

	built := &landForge{roundForge: &roundForge{}, reviews: reviews, login: login}
	result, err := landingOf(t, built)

	require.NoError(t, err)
	assert.Equal(t, roundsync.Landed, result.State)

	return built.writes
}

func TestRoundWrites_TheLandingOfASyncNeverCountsTheApprovalOfTheAccountThatPostsTheStatuses(t *testing.T) {
	t.Parallel()

	own := model.Review{User: model.Account{Login: "Bot"}, State: model.ReviewApproved, CommitID: "tip", AuthorAssociation: model.AssociationCollaborator}
	other := model.Review{User: model.Account{Login: "ann"}, State: model.ReviewApproved, CommitID: "tip", AuthorAssociation: model.AssociationCollaborator}

	assert.Equal(t, []string{"status beehest/gate success tip", "draft false", "merge 7 tip"}, writerLanding(t, "bot", []model.Review{own}),
		"the account that posts is an own login in any case, so its approval counts for nothing")
	assert.Equal(t, []string{"status beehest/gate success tip", "status beehest/review success tip", "draft false", "merge 7 tip"}, writerLanding(t, "bot", []model.Review{own, other}),
		"a collaborator of another login still approves")
}

func TestRoundWrites_TheLandingOfASyncGoesOnWithTheGateStatusAloneWhenTheLoginOfTheWriterCannotBeRead(t *testing.T) {
	t.Parallel()

	approval := model.Review{User: model.Account{Login: "ann"}, State: model.ReviewApproved, CommitID: "tip", AuthorAssociation: model.AssociationMember}
	built := &landForge{roundForge: &roundForge{}, loginErr: errRoundForge, reviews: []model.Review{approval}}

	result, err := landingOf(t, built)

	require.NoError(t, err)
	assert.Equal(t, roundsync.Landed, result.State)
	assert.Equal(t, []string{"status beehest/gate success tip", "draft false", "merge 7 tip"}, built.writes,
		"an app token cannot read the account that it posts as: the approvers cannot be told from it, so no review status is posted, and the landing goes on")
	assert.Zero(t, built.approvalReads, "no approval is looked for when the writer cannot be told from the approvers")
}

func TestRoundWrites_TheLandingOfASyncPostsItsStatusesAsTheWriterBeforeTheMerge(t *testing.T) {
	t.Parallel()

	approval := model.Review{User: model.Account{Login: "ann"}, State: model.ReviewApproved, CommitID: "tip", AuthorAssociation: model.AssociationMember}

	assert.Equal(t, []string{"status beehest/gate success tip", "status beehest/review success tip", "draft false", "merge 7 tip"}, writerLanding(t, "", []model.Review{approval}),
		"a member approved the head, so the review status follows the gate status")
}

func TestRoundWrites_TheLandingOfASyncWithNoApprovalPostsTheGateStatusOnly(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"status beehest/gate success tip", "draft false", "merge 7 tip"}, writerLanding(t, "", nil))
}

func TestRoundWrites_TheLandingOfASyncInAProjectWithNoWriterPostsNoStatusAndSaysWhy(t *testing.T) {
	t.Parallel()

	built := &landForge{roundForge: &roundForge{}}
	statuses := []model.CommitStatus{{SHA: "tip", Context: model.ContextGate, State: model.StatusSuccess}}

	result, err := roundWrites{pulls: roundPulls(built, "")}.Land(t.Context(), "p", roundsync.LandRequest{PR: 7, Head: "tip", BaseTip: "tip", Statuses: statuses})

	require.NoError(t, err)
	assert.Equal(t, noWriterNote, result.Reason)
	assert.Equal(t, []string{"draft false", "merge 7 tip"}, built.writes)
	assert.Zero(t, built.approvalReads, "a project that posts no status looks for no approval")
}

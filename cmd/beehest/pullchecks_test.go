package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// checksForge is a forge that gives the pull request of the item, a head for each read of the pull request in order, and the checks. It logs each call in order.
type checksForge struct {
	forge.Forge

	number    int
	heads     []string
	rows      []model.Check
	readErrAt int
	checkErr  error
	calls     []string
}

func (f *checksForge) BranchPulls(context.Context, string) ([]model.PullRequest, error) {
	if f.number == 0 {
		return nil, nil
	}

	return []model.PullRequest{pullIn(f.number, "OPEN", false)}, nil
}

func (f *checksForge) PullRead(_ context.Context, pr int) (model.PullFacts, error) {
	f.calls = append(f.calls, "PullRead")
	at := len(f.calls)

	if f.readErrAt != 0 && at == f.readErrAt {
		return model.PullFacts{}, errFake
	}

	return model.PullFacts{Number: pr, Head: f.heads[min(at-1, len(f.heads)-1)]}, nil
}

func (f *checksForge) PRChecks(context.Context, int) ([]model.Check, error) {
	f.calls = append(f.calls, "PRChecks")

	return f.rows, f.checkErr
}

// authoredChecksForge is a checksForge that reads who wrote the pull request.
type authoredChecksForge struct {
	checksForge

	author model.Association
}

func (f *authoredChecksForge) Association(context.Context, int) (model.Authored, error) {
	return model.Authored{Association: f.author}, nil
}

func checksOver(f forge.Forge) pulls {
	return pulls{projects: map[string]config.Project{"p": {}}, forge: func(model.Project) (forge.Forge, error) { return f, nil }}
}

func TestPullsChecks_ReadsTheHeadBeforeAndAfterTheChecks(t *testing.T) {
	t.Parallel()

	rows := []model.Check{{Name: "ci", Bucket: model.CheckPass, State: "SUCCESS"}}
	f := &authoredChecksForge{checksForge: checksForge{number: 12, heads: []string{"abc"}, rows: rows}, author: model.AssociationOwner}

	got, err := checksOver(f).Checks(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.Equal(t, flow.PullChecks{Number: 12, Head: "abc", Rows: rows}, got)
	assert.Equal(t, []string{"PullRead", "PRChecks", "PullRead"}, f.calls, "the head is read before the checks and again after them")

	got, err = checksOver(f).Checks(t.Context(), "p", "bb-1", 30)

	require.NoError(t, err)
	assert.Equal(t, 30, got.Number, "a given number is read with no lookup of the item")

	f.author = model.AssociationContributor
	got, err = checksOver(f).Checks(t.Context(), "p", "bb-1", 30)

	require.NoError(t, err)
	assert.True(t, got.Foreign, "a pull request that another account wrote is foreign")
}

func TestPullsChecks_AnItemWithNoPullRequestGivesNumberZeroAndReadsNothing(t *testing.T) {
	t.Parallel()

	f := &authoredChecksForge{}

	got, err := checksOver(f).Checks(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.Equal(t, flow.PullChecks{}, got)
	assert.Empty(t, f.calls)
}

func TestPullsChecks_AHeadThatMovedGivesMovedTrue(t *testing.T) {
	t.Parallel()

	f := &authoredChecksForge{checksForge: checksForge{number: 12, heads: []string{"old", "old", "new"}}, author: model.AssociationOwner}

	got, err := checksOver(f).Checks(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.True(t, got.Moved)
	assert.Equal(t, "old", got.Head, "the head is the commit that the read of the checks judged")
}

func TestPullsChecks_AFailedReadIsAnErrorThatNamesThePullRequest(t *testing.T) {
	t.Parallel()

	first := &authoredChecksForge{checksForge: checksForge{number: 12, heads: []string{"a"}, readErrAt: 1}}
	_, err := checksOver(first).Checks(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read pull request 12")

	checks := &authoredChecksForge{checksForge: checksForge{number: 12, heads: []string{"a"}, checkErr: errFake}}
	_, err = checksOver(checks).Checks(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read the checks of pull request 12")

	last := &authoredChecksForge{checksForge: checksForge{number: 12, heads: []string{"a"}, readErrAt: 3}}
	_, err = checksOver(last).Checks(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read pull request 12")

	_, err = checksOver(&authoredChecksForge{}).Checks(t.Context(), "unknown", "bb-1", 5)
	require.ErrorIs(t, err, errUnknownProject)
}

func TestPullsChecks_AProjectWithNoForgeIsAnErrorThatMatchesErrNoForge(t *testing.T) {
	t.Parallel()

	noForge := pulls{projects: map[string]config.Project{"p": {}}, forge: func(model.Project) (forge.Forge, error) { return nil, forge.ErrNoForge }}

	_, err := noForge.Checks(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, forge.ErrNoForge)

	_, err = noForge.Checks(t.Context(), "p", "bb-1", 5)
	require.ErrorIs(t, err, forge.ErrNoForge)
}

func TestPullsChecks_AForgeThatCannotTellTheAuthorIsAnError(t *testing.T) {
	t.Parallel()

	f := &checksForge{number: 12, heads: []string{"a"}}

	_, err := checksOver(f).Checks(t.Context(), "p", "bb-1", 0)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "read who wrote pull request 12")
}

// engineChecksForge is an authoredChecksForge that reads statuses and tells its login. posted holds the statuses of each context, newest first.
type engineChecksForge struct {
	authoredChecksForge

	posted   map[string][]model.PostedStatus
	login    string
	loginErr error
	readErr  error
	asked    []string
}

func (*engineChecksForge) PostStatus(context.Context, model.CommitStatus) error { return nil }

func (*engineChecksForge) Protection(context.Context, string) (model.Protection, error) {
	return model.Protection{}, nil
}

func (f *engineChecksForge) ReadStatuses(_ context.Context, sha, statusContext string) ([]model.PostedStatus, error) {
	f.asked = append(f.asked, sha+"|"+statusContext)

	return f.posted[statusContext], f.readErr
}

func (f *engineChecksForge) Login(context.Context) (string, error) { return f.login, f.loginErr }

func engineRowsForge(posted map[string][]model.PostedStatus) *engineChecksForge {
	rows := []model.Check{{Name: model.ContextGate, Bucket: model.CheckPending}, {Name: model.ContextReview, Bucket: model.CheckFail}, {Name: "ci", Bucket: model.CheckPass}}

	return &engineChecksForge{
		authoredChecksForge: authoredChecksForge{checksForge: checksForge{number: 12, heads: []string{"abc"}, rows: rows}, author: model.AssociationOwner},
		posted:              posted,
		login:               "Writer",
	}
}

func postedBy(creator string) []model.PostedStatus {
	return []model.PostedStatus{{CommitStatus: model.CommitStatus{SHA: "abc"}, Creator: creator}}
}

func TestPullsChecks_AnEngineNameIsPostedByTheEngineOnlyWhenTheNewestStatusIsOfTheWriterAccount(t *testing.T) {
	t.Parallel()

	f := engineRowsForge(map[string][]model.PostedStatus{
		model.ContextGate:   postedBy("writer"),
		model.ContextReview: append(postedBy("mallory"), postedBy("Writer")...),
	})

	got, err := withWriter(checksOver(f)).Checks(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.True(t, got.PosterKnown)
	assert.Equal(t, []string{model.ContextGate}, got.Posted, "the gate status is the writer's, and the newest review status is another account's")
	assert.Equal(t, []string{"abc|" + model.ContextGate, "abc|" + model.ContextReview}, f.asked, "one read of the statuses for each engine name, none for the other checks")

	check := engineRowsForge(map[string][]model.PostedStatus{})
	got, err = withWriter(checksOver(check)).Checks(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.True(t, got.PosterKnown)
	assert.Empty(t, got.Posted, "a row with an engine name and no commit status is a check run, so it is not the engine's own")
}

func TestPullsChecks_AProjectWithNoWriterRoleKeepsTheNameRuleAndReadsNoStatus(t *testing.T) {
	t.Parallel()

	f := engineRowsForge(map[string][]model.PostedStatus{model.ContextGate: postedBy("writer")})

	got, err := checksOver(f).Checks(t.Context(), "p", "bb-1", 0)

	require.NoError(t, err)
	assert.False(t, got.PosterKnown, "the forge reports no poster, so a row is the engine's own by its name")
	assert.Empty(t, f.asked)
}

func TestPullsChecks_AFailedReadOfAPosterIsAnErrorAndNeverAGuess(t *testing.T) {
	t.Parallel()

	statuses := engineRowsForge(nil)
	statuses.readErr = errFake

	_, err := withWriter(checksOver(statuses)).Checks(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read the status "+model.ContextGate)

	login := engineRowsForge(nil)
	login.loginErr = errFake

	_, err = withWriter(checksOver(login)).Checks(t.Context(), "p", "bb-1", 0)
	require.ErrorIs(t, err, errFake)
}

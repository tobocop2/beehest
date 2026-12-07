package main

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// signedShip is the status forge of the merge scripts that tells the login it posts as, or fails to tell it.
type signedShip struct {
	statusShip

	login    string
	loginErr error
}

func (f signedShip) Login(context.Context) (string, error) { return f.login, f.loginErr }

// signedMerge is the merge of the shipping fixture over a forge that posts as login. A loginErr fails the read of the login.
func signedMerge(t *testing.T, over map[string]any, login string, loginErr error) (pulls, *shipForge, flow.MergeSettings) {
	t.Helper()

	p, f, settings := statusMerge(t, true, over, nil)
	inner := p.forge
	p.forge = func(project model.Project) (forge.Forge, error) {
		built, err := inner(project)
		require.NoError(t, err)

		status, ok := built.(statusShip)
		require.True(t, ok)

		return signedShip{statusShip: status, login: login, loginErr: loginErr}, nil
	}

	return p, f, settings
}

// ownWork is a pull request that a commit of the owner wrote.
func ownWork() map[string]any {
	return map[string]any{"commits": []any{commit("me@x", "linked", "fix", "")}}
}

func TestMerge_TheLoginOfTheAccountThatPostsMayNotApproveWorkOfTheOwner(t *testing.T) {
	t.Parallel()

	p, f, settings := signedMerge(t, ownWork(), "Bot", nil)
	f.reviews = []model.Review{approvedBy("bot", model.AssociationCollaborator)}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.OwnWork, result.Stop, result.Lines)
	assert.Empty(t, f.writes, "the approval of the writer account counts for nothing, so nothing is written")

	p, f, settings = signedMerge(t, ownWork(), "Bot", nil)
	f.reviews = []model.Review{approvedBy("bot", model.AssociationCollaborator), approvedBy("ann", model.AssociationCollaborator)}

	result, err = p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, result.Lines)
}

func TestMerge_APullRequestThatTheAccountThatPostsWroteIsWorkOfTheOwner(t *testing.T) {
	t.Parallel()

	p, f, settings := signedMerge(t, map[string]any{"author": map[string]any{"login": "Bot"}}, "bot", nil)

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.OwnWork, result.Stop, result.Lines)
	assert.Empty(t, f.writes)
}

func TestMerge_AFailedReadOfTheLoginOfTheWriterRefusesWorkOfTheOwnerAndNeverStopsOtherWork(t *testing.T) {
	t.Parallel()

	p, f, settings := signedMerge(t, ownWork(), "", errRoundForge)
	f.reviews = []model.Review{approvedBy("ann", model.AssociationCollaborator)}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop, result.Lines)
	assert.Contains(t, strings.Join(result.Lines, "\n"), "the login of the account that posts for beehest could not be read")
	assert.Empty(t, f.writes, "work of the owner with an approval that cannot be told from the writer merges nothing")

	p, other, settings := signedMerge(t, nil, "", errRoundForge)

	result, err = p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Contains(t, other.writes, "MergePR 5 "+gated, "the merge call was made")
	assert.Equal(t, merge.Done, result.Stop, "an app token cannot read the account that it posts as, and work of another author does not need it: %v", result.Lines)
}

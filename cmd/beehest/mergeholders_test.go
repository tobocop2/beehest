package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
	"github.com/tobocop2/beehest/internal/review"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
)

// strandedRun is the gh of a pull request of the owner with one change request and one open thread of an account with no relation to the repository.
func strandedRun() *proctest.Scripted {
	const (
		owner    = `"author":{"login":"boss","databaseId":1},"authorAssociation":"OWNER"`
		stranger = `"author":{"type":"User","login":"eve","databaseId":5},"authorAssociation":"NONE"`
		noPush   = `"authorCanPushToRepository":false`
	)

	run := &proctest.Scripted{}
	run.Plan(`{"state":"OPEN","mergeable":"MERGEABLE","headRefOid":"abc","isDraft":false}`, "pr", "view")
	run.PlanContaining(`{"data":{"repository":{"pullRequest":{`+owner+`,"latestOpinionatedReviews":{"totalCount":1,"nodes":[{`+stranger+`,`+noPush+`,"state":"CHANGES_REQUESTED","commit":{"oid":"abc"}}]}}}}}`, "latestOpinionatedReviews")
	run.PlanContaining(`{"data":{"repository":{"pullRequest":{`+owner+`,"reviewThreads":{"totalCount":1,"nodes":[{"id":"T1","isResolved":false,"comments":{"totalCount":1,"nodes":[{`+stranger+`,"pullRequestReview":{`+noPush+`,"author":{"login":"eve","databaseId":5}}}]}}]}}}}}`, "reviewThreads")

	return run
}

func TestMergeHolders_AStrangerHoldsTheHandOffOfThePullRequestOfTheOwnerOnlyWithNoSetting(t *testing.T) {
	t.Parallel()

	built, err := forgegithub.New("acme/app", strandedRun())
	require.NoError(t, err)

	assert.Equal(t, []string{"a review asks for changes", "1 review threads are unresolved"}, review.Pull(t.Context(), built, 7).Reasons("abc"))
	assert.Empty(t, review.Pull(t.Context(), built.HeldBy(model.HoldersRelated), 7).Reasons("abc"))
}

func TestMergeHolders_TheBuildGivesTheSettingToTheGitHubForge(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, nil)

	for _, holders := range []model.MergeHolders{"", model.HoldersRelated} {
		project := githubProject(nil)
		project.MergeHolders = holders

		built, err := table.forge(project)
		require.NoError(t, err)

		reads, ok := built.(forge.HolderReads)
		require.True(t, ok)
		assert.Equal(t, holders, reads.MergeHolders())
	}
}

func TestStart_RefusesMergeHoldersOnAForgeThatCannotTellStrangersApart(t *testing.T) {
	t.Parallel()

	needs := func(holders model.MergeHolders) []forge.Ability {
		return forgeNeeds(config.Project{Project: model.Project{MergeHolders: holders}})
	}

	assert.Empty(t, needs(""))
	assert.Empty(t, needs(model.HoldersAnyone))
	assert.Equal(t, []forge.Ability{forge.AbilityHolders}, needs(model.HoldersRelated))

	cfg, opts := writerHome(t)
	project := cfg.Projects["p"]
	project.Forge, project.Credentials, project.MergeHolders = forgegithub.Name, nil, model.HoldersRelated
	cfg.Projects["p"] = project
	roles := &writers{forges: func(model.Project) (forge.Forge, error) { return bareForge{}, nil }}

	err := roles.start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "setting the reviews of strangers aside")
}

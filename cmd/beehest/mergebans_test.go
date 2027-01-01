package main

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const (
	commitsAllowed = `{"data":{"repository":{"mergeCommitAllowed":true}}}`
	commitsRefused = `{"data":{"repository":{"mergeCommitAllowed":false}}}`
	freeHistory    = `{"data":{"repository":{"ref":{"refUpdateRule":{"requiresLinearHistory":false}}}}}`
	noProtection   = `{"data":{"repository":{"ref":{"refUpdateRule":null}}}}`
	linearHistory  = `{"data":{"repository":{"ref":{"refUpdateRule":{"requiresLinearHistory":true}}}}}`
)

// baseAnswers is the gh of a repository whose reads about a merge commit give the answers: the methods of the repository, the protection of the branch, and the rulesets of the branch.
func baseAnswers(repository, protection, rulesets string) *proctest.Scripted {
	run := &proctest.Scripted{}
	run.PlanContaining(repository, "mergeCommitAllowed")
	run.PlanContaining(protection, "refUpdateRule")
	run.PlanContaining(rulesets, "rules/branches/integration/r1")

	return run
}

// githubRounds are the round writes of a project on a GitHub forge over the runner, and the text of the log.
func githubRounds(t *testing.T, run *proctest.Scripted) (roundWrites, *bytes.Buffer) {
	t.Helper()

	built, err := forgegithub.New("acme/app", run)
	require.NoError(t, err)

	pull := roundPulls(built, "")
	project := pull.projects["p"]
	project.Forge = "github"
	pull.projects["p"] = project

	logged := &bytes.Buffer{}

	return roundWrites{pulls: pull, log: func() *slog.Logger { return slog.New(slog.NewTextHandler(logged, nil)) }}, logged
}

func TestRoundWrites_ABaseThatAcceptsNoMergeCommitIsRefusedWithTheRuleAndTheFix(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		run  *proctest.Scripted
		says string
	}{
		"the repository allows no merge commit":    {baseAnswers(commitsRefused, freeHistory, "[[]]"), "The repository does not allow merge commits. Allow them"},
		"the branch protection is linear":          {baseAnswers(commitsAllowed, linearHistory, "[[]]"), "requires a linear history. Remove it"},
		"a ruleset is linear":                      {baseAnswers(commitsAllowed, freeHistory, `[[{"type":"required_linear_history"}]]`), "requires a linear history. Remove it"},
		"a ruleset allows only the squash methods": {baseAnswers(commitsAllowed, freeHistory, `[[{"type":"pull_request","parameters":{"allowed_merge_methods":["squash","rebase"]}}]]`), "does not list `merge` in its allowed merge methods. Add `merge`"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			writes, logged := githubRounds(t, one.run)
			err := writes.BaseRules(t.Context(), "p", "integration/r1", "start the round again")

			require.ErrorContains(t, err, "REFUSE: the base integration/r1 does not accept a merge commit")
			require.ErrorContains(t, err, one.says)
			require.ErrorContains(t, err, "Then start the round again.")
			assert.Empty(t, logged.String())
		})
	}
}

func TestRoundWrites_ABaseThatAcceptsAMergeCommitStartsTheRound(t *testing.T) {
	t.Parallel()

	writes, logged := githubRounds(t, baseAnswers(commitsAllowed, freeHistory, `[[{"type":"pull_request","parameters":{"allowed_merge_methods":["merge","squash"]}},{"type":"deletion"}]]`))

	require.NoError(t, writes.BaseRules(t.Context(), "p", "integration/r1", "start the round again"))
	assert.Empty(t, logged.String())
}

func TestRoundWrites_ABaseThatShowsNoProtectionStartsTheRoundAndTheLogNamesIt(t *testing.T) {
	t.Parallel()

	writes, logged := githubRounds(t, baseAnswers(commitsAllowed, noProtection, "[[]]"))

	require.NoError(t, writes.BaseRules(t.Context(), "p", "integration/r1", "start the round again"))
	assert.Contains(t, logged.String(), "The round goes on")
	assert.Contains(t, logged.String(), "GitHub shows no protection of the branch integration/r1: the branch has none, or the token may not read it")
}

func TestRoundWrites_AFailedReadOfTheMergeRulesIsInTheLogAndRefusesNothing(t *testing.T) {
	t.Parallel()

	run := baseAnswers(commitsAllowed, freeHistory, "[[]]")
	run.PlanContainingFail("mergeCommitAllowed")
	run.PlanContainingFail("refUpdateRule")
	run.PlanContainingFail("rules/branches")

	writes, logged := githubRounds(t, run)

	require.NoError(t, writes.BaseRules(t.Context(), "p", "integration/r1", "start the round again"))
	assert.Contains(t, logged.String(), "The round goes on")
	assert.Contains(t, logged.String(), "base=integration/r1")
	assert.Contains(t, logged.String(), "cannot read the merge methods of the repository")
	assert.Contains(t, logged.String(), "cannot read the protection of the branch integration/r1")
	assert.Contains(t, logged.String(), "cannot read the rules of the branch integration/r1")
}

func TestRoundWrites_AFailedReadHidesNoRuleThatAnotherReadFound(t *testing.T) {
	t.Parallel()

	run := baseAnswers(commitsRefused, freeHistory, "[[]]")
	run.PlanContainingFail("refUpdateRule")

	writes, logged := githubRounds(t, run)

	require.ErrorContains(t, writes.BaseRules(t.Context(), "p", "integration/r1", "go on"), "The repository does not allow merge commits.")
	assert.Contains(t, logged.String(), "cannot read the protection of the branch integration/r1")
}

func TestRoundWrites_AForgeThatCannotBeBuiltOrHasNoSuchReadStopsNoRoundOfAProjectWithNoCredentials(t *testing.T) {
	t.Parallel()

	writes, logged := githubRounds(t, baseAnswers(commitsRefused, linearHistory, "[[]]"))
	writes.pulls.forge = func(model.Project) (forge.Forge, error) { return plainForge{}, nil }

	require.NoError(t, writes.BaseRules(t.Context(), "p", "integration/r1", "go on"))
	assert.Empty(t, logged.String(), "a forge with no such read is not checked")

	writes.pulls.forge = func(model.Project) (forge.Forge, error) { return nil, errRoundForge }

	require.NoError(t, writes.BaseRules(t.Context(), "p", "integration/r1", "go on"))
	assert.Contains(t, logged.String(), errRoundForge.Error())
}

func TestRoundWrites_AProjectWithCredentialsIsCheckedForAMergeCommitAfterItsRequiredRules(t *testing.T) {
	t.Parallel()

	const required = `{"type":"pull_request","parameters":{}},{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"beehest/gate"},{"context":"beehest/review"}]}}`

	writes, _ := githubRounds(t, baseAnswers(commitsAllowed, linearHistory, "[["+required+"]]"))
	project := writes.pulls.projects["p"]
	project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {}}
	writes.pulls.projects["p"] = project

	require.ErrorContains(t, writes.BaseRules(t.Context(), "p", "integration/r1", "go on"), "requires a linear history")
}

package github_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const (
	issueRoute      = "repos/" + repo + "/issues/7"
	labelsRoute     = "repos/" + repo + "/labels"
	milestonesRoute = "repos/" + repo + "/milestones?state=all"
)

// assertRefusal checks that the error is a refusal of the forge, which stops the caller.
func assertRefusal(t *testing.T, err error) {
	t.Helper()

	var refusal *forge.Error

	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, forge.CodeRefused, refusal.Code)
}

// labelPages are the pages of the labels of the labels of the repository as gh --slurp joins the pages.
func labelPages(t *testing.T, pages ...[]string) string {
	t.Helper()

	slurped := make([][]fields, len(pages))
	for i, page := range pages {
		for _, name := range page {
			slurped[i] = append(slurped[i], fields{"name": name})
		}
	}

	return toJSON(t, slurped)
}

func TestTags_ReadsTheLabelsAndTheMilestoneOfAnIssueAndOfAPullRequest(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, fields{"labels": []fields{{"name": "bug"}, {"name": "Docs"}}, "milestone": fields{"number": 3, "title": "v1"}}), "api", issueRoute)
	run.Plan(toJSON(t, fields{"labels": []fields{}, "milestone": nil, "pull_request": fields{"url": "x"}}), "api", "repos/"+repo+"/issues/8")

	f := newForge(t, repo, run)

	issue, err := f.Tags(context.Background(), 7)
	require.NoError(t, err)
	assert.Equal(t, model.Tags{Labels: []string{"bug", "Docs"}, Milestone: "v1"}, issue)

	pull, err := f.Tags(context.Background(), 8)
	require.NoError(t, err)
	assert.Equal(t, model.Tags{Labels: []string{}}, pull, "a pull request is read by the route of an issue, and no milestone is an empty title")

	run.PlanFail("gh: HTTP 404", "api", "repos/"+repo+"/issues/9")

	_, err = f.Tags(context.Background(), 9)
	require.ErrorContains(t, err, "#9", "a failed read is an error, never an empty set")

	run.Plan("not json", "api", "repos/"+repo+"/issues/10")

	_, err = f.Tags(context.Background(), 10)
	require.ErrorContains(t, err, "#10")
}

func TestAddLabels_AnUnknownLabelIsRefusedBeforeAnyPost(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(labelPages(t, []string{"bug", "wip"}), "api", "--paginate", "--slurp", labelsRoute)

	err := newForge(t, repo, run).AddLabels(context.Background(), 7, []string{"bug", "nope"})

	require.ErrorContains(t, err, `the label "nope" does not exist in `+repo)
	assertRefusal(t, err)
	assert.Len(t, run.Calls, 1, "the labels were listed and nothing was posted, so GitHub made no label")
	assert.False(t, run.Called("POST"))

	run.PlanFail("gh: HTTP 500", "api", "--paginate", "--slurp", labelsRoute)

	err = newForge(t, repo, run).AddLabels(context.Background(), 7, []string{"bug"})

	require.Error(t, err, "a failed list is no permission to write")
	assert.False(t, run.Called("POST"))
}

func TestAddLabels_TheLabelsAreListedBeforeThePostAndComparedWithoutCase(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(labelPages(t, []string{"bug", "Docs"}), "api", "--paginate", "--slurp", labelsRoute)
	run.Plan("[]", "api", "-X", "POST", issueRoute+"/labels")

	err := newForge(t, repo, run).AddLabels(context.Background(), 7, []string{"BUG", "docs"})

	require.NoError(t, err)
	assert.Equal(t, [][]string{
		{"api", "--paginate", "--slurp", labelsRoute},
		{"api", "-X", "POST", issueRoute + "/labels", "-f", "labels[]=BUG", "-f", "labels[]=docs"},
	}, run.Calls, "the list comes first, then one post with every name")

	run.PlanFail("gh: HTTP 403", "api", "-X", "POST", issueRoute+"/labels")

	err = newForge(t, repo, run).AddLabels(context.Background(), 7, []string{"bug"})

	require.ErrorContains(t, err, "cannot add labels to #7")
}

func TestAddLabels_TheLabelsAreListedPastTheFirstPage(t *testing.T) {
	t.Parallel()

	first := make([]string, 100)
	for i := range first {
		first[i] = fmt.Sprintf("label-%d", i)
	}

	run := &proctest.Scripted{}
	run.Plan(labelPages(t, first, []string{"late"}), "api", "--paginate", "--slurp", labelsRoute)
	run.Plan("[]", "api", "-X", "POST", issueRoute+"/labels")

	err := newForge(t, repo, run).AddLabels(context.Background(), 7, []string{"late"})

	require.NoError(t, err, "a label on the second page exists")
	assert.True(t, run.Called("POST"))
}

func TestRemoveLabels_ALabelNameWithASlashIsEscapedInTheRoute(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan("[]", "api", "-X", "DELETE", issueRoute+"/labels/area%2Fui")
	run.Plan("[]", "api", "-X", "DELETE", issueRoute+"/labels/bug")

	err := newForge(t, repo, run).RemoveLabels(context.Background(), 7, []string{"area/ui", "bug"})

	require.NoError(t, err)
	assert.Equal(t, [][]string{
		{"api", "-X", "DELETE", issueRoute + "/labels/area%2Fui"},
		{"api", "-X", "DELETE", issueRoute + "/labels/bug"},
	}, run.Calls, "each name is one call, and the slash is not a path separator")

	failing := &proctest.Scripted{}
	failing.Plan("[]", "api", "-X", "DELETE", issueRoute+"/labels/bug")
	failing.PlanFail("gh: HTTP 404", "api", "-X", "DELETE", issueRoute+"/labels/wip")

	err = newForge(t, repo, failing).RemoveLabels(context.Background(), 7, []string{"bug", "wip", "later"})

	require.ErrorContains(t, err, `cannot remove the label "wip" from #7`)
	assert.Len(t, failing.Calls, 2, "the call stops at the failure and the name after it is not tried")
}

func TestSetMilestone_SetsTheNumberOfTheMilestoneThatHasTheTitleInAnyState(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, [][]fields{{{"number": 1, "title": "v0"}}, {{"number": 4, "title": "v1"}}}), "api", "--paginate", "--slurp", milestonesRoute)
	run.Plan("{}", "api", "-X", "PATCH", issueRoute)

	err := newForge(t, repo, run).SetMilestone(context.Background(), 7, "v1")

	require.NoError(t, err)
	assert.Equal(t, [][]string{
		{"api", "--paginate", "--slurp", milestonesRoute},
		{"api", "-X", "PATCH", issueRoute, "-F", "milestone=4"},
	}, run.Calls, "the milestone is found on the second page and set by its number")

	run.PlanFail("gh: HTTP 422", "api", "-X", "PATCH", issueRoute)

	err = newForge(t, repo, run).SetMilestone(context.Background(), 7, "v1")

	require.ErrorContains(t, err, `cannot set the milestone of #7 to "v1"`)
}

func TestSetMilestone_ATitleThatNoMilestoneHasIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, [][]fields{{{"number": 1, "title": "v0"}}}), "api", "--paginate", "--slurp", milestonesRoute)

	err := newForge(t, repo, run).SetMilestone(context.Background(), 7, "v1")

	require.ErrorContains(t, err, `the milestone "v1" does not exist in `+repo)
	assertRefusal(t, err)
	assert.Len(t, run.Calls, 1)
	assert.False(t, run.Called("PATCH"))

	failing := &proctest.Scripted{}
	failing.PlanFail("gh: HTTP 500", "api", "--paginate", "--slurp", milestonesRoute)

	err = newForge(t, repo, failing).SetMilestone(context.Background(), 7, "v1")

	require.Error(t, err)
	assert.False(t, failing.Called("PATCH"))
}

func TestRequire_RefusesALabelOrAMilestoneThatTheRepositoryLacksAndWritesNothing(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(labelPages(t, []string{"bug"}), "api", "--paginate", "--slurp", labelsRoute)
	run.Plan(toJSON(t, [][]fields{{{"number": 1, "title": "v0"}}}), "api", "--paginate", "--slurp", milestonesRoute)

	f := newForge(t, repo, run)

	require.NoError(t, f.Require(context.Background(), []string{"BUG"}, "v0"))
	require.NoError(t, f.Require(context.Background(), nil, ""), "nothing asked is nothing read")
	require.ErrorContains(t, f.Require(context.Background(), []string{"nope"}, ""), `the label "nope" does not exist`)
	require.ErrorContains(t, f.Require(context.Background(), nil, "v9"), `the milestone "v9" does not exist`)
	require.ErrorContains(t, f.Require(context.Background(), []string{"bug"}, "v9"), "v9")

	for _, call := range run.Calls {
		assert.Contains(t, call, "--slurp", "every call is a list")
	}
}

// tagTarget is a forge over a scripted gh that serves issue 7 with the labels bug and Docs and the milestone v1, and a repository with those labels and that milestone.
func tagTarget(t *testing.T) *github.Forge {
	t.Helper()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, fields{"labels": []fields{{"name": "bug"}, {"name": "Docs"}}, "milestone": fields{"number": 3, "title": "v1"}}), "api", issueRoute)
	run.Plan(labelPages(t, []string{"bug", "Docs"}), "api", "--paginate", "--slurp", labelsRoute)
	run.Plan(toJSON(t, [][]fields{{{"number": 3, "title": "v1"}}}), "api", "--paginate", "--slurp", milestonesRoute)
	run.Plan("[]", "api", "-X", "POST", issueRoute+"/labels")
	run.Plan("[]", "api", "-X", "DELETE", issueRoute+"/labels/Docs")
	run.Plan("{}", "api", "-X", "PATCH", issueRoute)

	return newForge(t, repo, run)
}

func TestConformance_TagsAgainstTheScriptedGh(t *testing.T) {
	t.Parallel()

	checks := map[string]func(forgetest.Reporter, forge.Tagger){
		"read":   forgetest.CheckTagsRead,
		"refuse": forgetest.CheckTagsRefuse,
		"write":  forgetest.CheckTagsWrite,
	}

	for name, run := range checks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run(t, tagTarget(t))
		})
	}

	t.Run("fails", func(t *testing.T) {
		t.Parallel()

		f, _ := failing(t, "boom")

		forgetest.CheckTagsFail(t, f)
	})
}

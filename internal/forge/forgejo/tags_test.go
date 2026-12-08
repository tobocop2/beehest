package forgejo

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

const repoLabels = `[{"id": 3, "name": "bug"}, {"id": 4, "name": "Docs"}]`

// pagedLabels answers the first page of the labels with a full page of other labels and the second page with the label late.
func pagedLabels(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("page") != "1" {
		ok(`[{"id": 900, "name": "late"}]`)(w, r)

		return
	}

	rows := make([]string, pageSize)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"id": %d, "name": "label-%d"}`, i+1, i)
	}

	ok("[" + strings.Join(rows, ",") + "]")(w, r)
}

func TestTags_ReadsTheLabelsAndTheMilestoneOfAnIssueAndOfAPullRequest(t *testing.T) {
	t.Parallel()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "issues/7": ok(`{"labels": [{"id": 3, "name": "bug"}], "milestone": {"id": 5, "title": "v1"}}`),
		"GET " + apiRoot + "issues/8": ok(`{"labels": null, "milestone": null, "pull_request": {"merged": false}}`),
		"GET " + apiRoot + "issues/9": answer(http.StatusNotFound, `{"message": "no"}`),
		"GET " + apiRoot + "issues/6": ok(`not json`),
	})

	issue, err := f.Tags(context.Background(), 7)
	require.NoError(t, err)
	assert.Equal(t, model.Tags{Labels: []string{"bug"}, Milestone: "v1"}, issue)

	pull, err := f.Tags(context.Background(), 8)
	require.NoError(t, err)
	assert.Equal(t, model.Tags{Labels: []string{}}, pull, "a pull request is read by the route of an issue, and no milestone is an empty title")

	_, err = f.Tags(context.Background(), 9)
	require.ErrorContains(t, err, "#9", "a failed read is an error, never an empty set")

	_, err = f.Tags(context.Background(), 6)
	require.ErrorContains(t, err, "#6")
}

func TestAddLabels_AnUnknownLabelIsRefusedAndMakesNoLabel(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "labels": ok(repoLabels)})

	err := f.AddLabels(context.Background(), 7, []string{"bug", "nope"})

	require.ErrorContains(t, err, `the label "nope" does not exist in `+testRepo)
	assert.Len(t, inst.requests(), 1, "the labels were read, and no label was made and none was put on the issue")
	assert.Equal(t, http.MethodGet, inst.last(t).method)
}

func TestAddLabels_PutsTheLabelsOnByIdAndComparesNamesWithoutCase(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "labels":          ok(repoLabels),
		"POST " + apiRoot + "issues/7/labels": ok(`[]`),
	})

	require.NoError(t, f.AddLabels(context.Background(), 7, []string{"BUG", "docs"}))

	assert.Equal(t, http.MethodPost, inst.last(t).method)
	assert.JSONEq(t, `{"labels": [3, 4]}`, inst.last(t).body)

	_, failing := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "labels":          ok(repoLabels),
		"POST " + apiRoot + "issues/7/labels": answer(http.StatusForbidden, `{"message": "no"}`),
	})

	require.ErrorContains(t, failing.AddLabels(context.Background(), 7, []string{"bug"}), "cannot add labels to #7")
}

func TestAddLabels_TheLabelsAreReadPastTheFirstPage(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "labels":          pagedLabels,
		"POST " + apiRoot + "issues/7/labels": ok(`[]`),
	})

	require.NoError(t, f.AddLabels(context.Background(), 7, []string{"late"}), "a label on the second page exists")
	assert.JSONEq(t, `{"labels": [900]}`, inst.last(t).body)

	_, failing := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "labels": answer(http.StatusInternalServerError, `{}`)})

	require.Error(t, failing.AddLabels(context.Background(), 7, []string{"late"}), "a failed read is no permission to write")
}

func TestRemoveLabels_ALabelIsRemovedByItsId(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "labels":               ok(`[{"id": 3, "name": "area/ui"}, {"id": 4, "name": "Docs"}]`),
		"DELETE " + apiRoot + "issues/7/labels/3": ok(``),
		"DELETE " + apiRoot + "issues/7/labels/4": answer(http.StatusNotFound, `{"message": "no"}`),
	})

	err := f.RemoveLabels(context.Background(), 7, []string{"AREA/ui"})

	require.NoError(t, err)
	assert.Equal(t, http.MethodDelete, inst.last(t).method)
	assert.Equal(t, apiRoot+"issues/7/labels/3", inst.last(t).path, "the id is the route, so a name with a slash is no trouble")

	err = f.RemoveLabels(context.Background(), 7, []string{"docs"})

	require.ErrorContains(t, err, `cannot remove the label "docs" from #7`)

	err = f.RemoveLabels(context.Background(), 7, []string{"nope"})

	require.ErrorContains(t, err, `the label "nope" does not exist`)
}

func TestSetMilestone_SetsTheIdOfTheMilestoneThatHasTheTitleInAnyState(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "milestones": ok(`[{"id": 1, "title": "v0"}, {"id": 5, "title": "v1"}]`),
		"PATCH " + apiRoot + "issues/7": ok(`{}`),
	})

	require.NoError(t, f.SetMilestone(context.Background(), 7, "v1"))

	requests := inst.requests()
	require.Len(t, requests, 2)
	assert.Contains(t, requests[0].query, "state=all", "a closed milestone counts")
	assert.JSONEq(t, `{"milestone": 5}`, requests[1].body)

	_, failing := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "milestones": ok(`[{"id": 5, "title": "v1"}]`),
		"PATCH " + apiRoot + "issues/7": answer(http.StatusUnprocessableEntity, `{}`),
	})

	require.ErrorContains(t, failing.SetMilestone(context.Background(), 7, "v1"), `cannot set the milestone of #7 to "v1"`)
}

func TestSetMilestone_ATitleThatNoMilestoneHasIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "milestones": ok(`[{"id": 1, "title": "v0"}]`)})

	err := f.SetMilestone(context.Background(), 7, "v1")

	require.ErrorContains(t, err, `the milestone "v1" does not exist in `+testRepo)
	assert.Len(t, inst.requests(), 1)
	assert.Equal(t, http.MethodGet, inst.last(t).method)

	_, failing := serve(t, map[string]http.HandlerFunc{"GET " + apiRoot + "milestones": answer(http.StatusInternalServerError, `{}`)})

	require.Error(t, failing.SetMilestone(context.Background(), 7, "v1"))
}

func TestRequire_RefusesALabelOrAMilestoneThatTheRepositoryLacksAndWritesNothing(t *testing.T) {
	t.Parallel()

	inst, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "labels":     ok(repoLabels),
		"GET " + apiRoot + "milestones": ok(`[{"id": 1, "title": "v0"}]`),
	})

	require.NoError(t, f.Require(context.Background(), []string{"BUG"}, "v0"))
	require.NoError(t, f.Require(context.Background(), nil, ""), "nothing asked is nothing read")
	require.ErrorContains(t, f.Require(context.Background(), []string{"nope"}, ""), `the label "nope" does not exist`)
	require.ErrorContains(t, f.Require(context.Background(), nil, "v9"), `the milestone "v9" does not exist`)

	for _, request := range inst.requests() {
		assert.Equal(t, http.MethodGet, request.method, "no call writes")
	}
}

// tagTarget is a forge over a test instance that serves issue 7 with the labels bug and Docs and the milestone v1, and a repository with those labels and that milestone.
func tagTarget(t *testing.T) *Forge {
	t.Helper()

	_, f := serve(t, map[string]http.HandlerFunc{
		"GET " + apiRoot + "issues/7":             ok(`{"labels": [{"id": 3, "name": "bug"}, {"id": 4, "name": "Docs"}], "milestone": {"id": 5, "title": "v1"}}`),
		"GET " + apiRoot + "labels":               ok(repoLabels),
		"GET " + apiRoot + "milestones":           ok(`[{"id": 5, "title": "v1"}]`),
		"POST " + apiRoot + "issues/7/labels":     ok(`[]`),
		"DELETE " + apiRoot + "issues/7/labels/4": ok(``),
		"PATCH " + apiRoot + "issues/7":           ok(`{}`),
	})

	return f
}

func TestConformance_TagsAgainstTheTestInstance(t *testing.T) {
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

		_, f := serve(t, nil)

		forgetest.CheckTagsFail(t, f)
	})
}

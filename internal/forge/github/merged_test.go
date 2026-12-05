package github_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

// mergedNode is one pull request of the merged list as the query answers it.
func mergedNode(number int, body string, messages ...string) fields {
	return mergedNodeOn(number, "integ", body, messages...)
}

// mergedNodeOn is one pull request of the merged list on the base.
func mergedNodeOn(number int, base, body string, messages ...string) fields {
	commits := make([]fields, len(messages))
	for i, message := range messages {
		commits[i] = fields{"commit": fields{"message": message}}
	}

	return fields{"number": number, "baseRefName": base, "body": body, "commits": fields{"nodes": commits}}
}

func TestMergedPulls_ConformsToTheMergedRead(t *testing.T) {
	t.Parallel()

	reads, ok := conformanceForge(t, false).(forge.MergedPullsRead)
	require.True(t, ok, "the forge has the merged read")
	forgetest.CheckMergedPulls(t, reads)

	down, _ := failing(t, "boom")
	forgetest.CheckMergedFails(t, down)
}

// mergedPage is one answer of the merged list, with the cursor of the next page when next is not empty.
func mergedPage(t *testing.T, next string, nodes ...fields) string {
	t.Helper()

	return toJSON(t, fields{"data": fields{"repository": fields{"list": fields{
		"pageInfo": fields{"hasNextPage": next != "", "endCursor": next}, "nodes": nodes,
	}}}})
}

func TestMergedPulls_TheKeywordsOfTheBodyAndOfTheCommitMessagesCloseTheIssues(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, mergedPage(t, "",
		mergedNode(31, "Closes #21\n\nFixes Acme/Tools#25", "work\n\nResolves #22"),
		mergedNode(32, "Refs #23 and a bare #24", "a message that closes nothing"),
		mergedNode(33, "", "Closes #40")))

	pulls, err := f.MergedPulls(t.Context(), "integ")

	require.NoError(t, err)
	assert.Equal(t, []model.MergedPull{
		{Number: 31, Base: "integ", Closing: []model.IssueRef{"#21", "#22", "acme/tools#25"}},
		{Number: 32, Base: "integ", Closing: []model.IssueRef{}},
		{Number: 33, Base: "integ", Closing: []model.IssueRef{"#40"}},
	}, pulls, "a keyword closes an issue, a Refs line and a bare number close none, and the issues of the repository come before those of another repository")
	require.Len(t, run.Calls, 1)

	call := strings.Join(run.Calls[0], " ")
	assert.Contains(t, call, "-f b=integ", "the base is a variable of the query")
	assert.NotContains(t, call, "endCursor=", "the first page has no cursor")
	assert.NotContains(t, call, "--paginate", "the read pages by itself, so it can stop at the limit")

	query := queryOf(t, run.Calls[0])
	for _, part := range []string{"states:MERGED", "baseRefName:$b", "after:$endCursor", "pageInfo{hasNextPage endCursor}", "commits(first:100)"} {
		assert.Contains(t, query, part)
	}
}

func TestMergedPulls_AFullPageReadsTheNextPageWithTheCursor(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")
	run.Plan(mergedPage(t, "after-1", mergedNode(31, "Closes #21")), "-f", "b=integ")
	run.Plan(mergedPage(t, "", mergedNode(30, "Closes #20")), "-f", "endCursor=after-1")

	pulls, err := f.MergedPulls(t.Context(), "integ")

	require.NoError(t, err)
	assert.Equal(t, []int{31, 30}, []int{pulls[0].Number, pulls[1].Number}, "the rows of the pages join in the order of the forge")
	require.Len(t, run.Calls, 2)
	assert.NotContains(t, strings.Join(run.Calls[0], " "), "endCursor=")
	assert.Contains(t, strings.Join(run.Calls[1], " "), "-f endCursor=after-1")
}

func TestMergedPulls_TheReadStopsAtTheLimitOfThePullRequests(t *testing.T) {
	t.Parallel()

	// Every page says that another page follows, as a base with more merged pull requests than the limit does.
	f, run := fixed(t, mergedPage(t, "more", mergedNode(31, "Closes #21")))

	pulls, err := f.MergedPulls(t.Context(), "integ")

	require.NoError(t, err)
	assert.Len(t, run.Calls, forge.MergedPullsLimit/100, "one call for each page of 100 up to the limit")
	assert.Len(t, pulls, forge.MergedPullsLimit/100, "a page of this answer holds one pull request")
}

func TestMergedPulls_ACursorThatIsEmptyEndsTheRead(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, toJSON(t, fields{"data": fields{"repository": fields{"list": fields{
		"pageInfo": fields{"hasNextPage": true, "endCursor": ""}, "nodes": []fields{mergedNode(31, "Closes #21")},
	}}}}))

	pulls, err := f.MergedPulls(t.Context(), "integ")

	require.NoError(t, err)
	assert.Len(t, pulls, 1)
	assert.Len(t, run.Calls, 1, "a next page with no cursor cannot be asked for, and the read does not start again from the first page")
}

func TestMergedPulls_AnAnswerOfAnotherShapeIsAnErrorAndNoList(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{
		"not json":      "[",
		"null":          "null",
		"no data":       "{}",
		"no repository": `{"data":{"repository":null}}`,
		"no list":       `{"data":{"repository":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, _ := fixed(t, answer)

			pulls, err := f.MergedPulls(t.Context(), "integ")

			require.ErrorContains(t, err, "cannot list the merged pull requests of the base integ")
			assert.Nil(t, pulls)
		})
	}
}

func TestMergedPulls_AFailedCallIsAnErrorAndNoList(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "boom")

	pulls, err := f.MergedPulls(t.Context(), "integ")

	require.ErrorContains(t, err, "cannot list the merged pull requests of the base integ")
	assert.Nil(t, pulls)
}

func TestMergedPulls_AFailedSecondPageIsAnErrorAndNotTheFirstPageAlone(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")
	run.Plan(mergedPage(t, "after-1", mergedNode(31, "Closes #21")), "-f", "b=integ")
	run.PlanFail("boom", "-f", "endCursor=after-1")

	pulls, err := f.MergedPulls(t.Context(), "integ")

	require.ErrorContains(t, err, "cannot list the merged pull requests of the base integ")
	assert.Nil(t, pulls, "a cut list would give less delivery, but a failed read is an error as every read of the queue is")
}

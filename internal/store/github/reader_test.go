package github_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

var _ store.Reader = (*github.Store)(nil)

func readerOver(t *testing.T, run *proctest.Scripted) *github.Store {
	t.Helper()

	gh, err := github.New(ghRepo, strict(run))
	require.NoError(t, err)

	return gh
}

func TestComments_ReadsEveryPageAndDropsTheMarkerLine(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[[{"body":"first","author_association":"OWNER"}],[{"body":"second\n\nbeehest-key: run-1:note","author_association":"OWNER"}]]`, "api", "--paginate", "--slurp", "repos/"+ghRepo+"/issues/3/comments")

	got, err := readerOver(t, run).Comments(t.Context(), "3")
	require.NoError(t, err)
	assert.Equal(t, []model.ItemComment{{Text: "first", Association: model.AssociationOwner}, {Text: "second", Association: model.AssociationOwner, Engine: true}}, got)
}

func TestComments_CarriesTheAssociationOfEachAuthorAndANoneIsForeign(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[[{"body":"a","author_association":"CONTRIBUTOR"},{"body":"b","author_association":"MEMBER"},{"body":"c"},{"body":"d","author_association":"OWNER"}]]`,
		"api", "--paginate", "--slurp", "repos/"+ghRepo+"/issues/3/comments")

	got, err := readerOver(t, run).Comments(t.Context(), "3")
	require.NoError(t, err)

	foreign := make([]bool, len(got))
	for i, comment := range got {
		foreign[i] = comment.Foreign()
	}

	assert.Equal(t, model.AssociationContributor, got[0].Association)
	assert.Equal(t, model.Association(""), got[2].Association, "an answer with no author_association gives an empty association")
	assert.Equal(t, []bool{true, true, true, false}, foreign, "only the owner is not foreign")
}

func TestComments_OnlyAListedAccountWithItsNumberIsNotForeign(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[[{"body":"a\n\nbeehest-key: run-1:note","author_association":"MEMBER","user":{"login":"Ana","id":7}},{"body":"b","author_association":"MEMBER","user":{"login":"ana","id":8}},`+
		`{"body":"c","author_association":"NONE","user":{"login":"ana"}},{"body":"d","author_association":"NONE","user":null},{"body":"e","author_association":"MEMBER","user":{"login":"eve","id":9}}]]`,
		"api", "--paginate", "--slurp", "repos/"+ghRepo+"/issues/3/comments")

	got, err := readerOver(t, run).Trusting(model.TrustedAuthors{"ana": 7}).Comments(t.Context(), "3")
	require.NoError(t, err)

	foreign := make([]bool, len(got))
	for i, comment := range got {
		foreign[i] = comment.Foreign()
	}

	assert.Equal(t, []bool{false, true, true, true, true}, foreign, "another number, no number, no account and another login are foreign")
	assert.True(t, got[0].Engine, "the comment that beehest wrote under the listed account is its own")
}

func TestStore_ConformsToTheFailedReadRulesOfAReader(t *testing.T) {
	t.Parallel()

	storetest.CheckReaderFails(t, readerOver(t, proctest.Always(model.CommandResult{ExitCode: 1, Stderr: "boom"})))
}

func TestComments_RefusesAFailedReadAndAnIdThatIsNotANumber(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.PlanFail("boom", "api")

	_, err := readerOver(t, run).Comments(t.Context(), "3")
	require.Error(t, err)

	_, err = readerOver(t, run).Comments(t.Context(), "x")
	require.Error(t, err)
}

func TestParent_ReadsTheParentIssueEndpoint(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`{"number":9,"title":"epic"}`, "api", "repos/"+ghRepo+"/issues/3/parent")

	got, err := readerOver(t, run).Parent(t.Context(), "3")
	require.NoError(t, err)
	assert.Equal(t, "9", got)
}

func TestParent_A404ForAMissingIssueIsARefusalAndNotNoParent(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.PlanResult(model.CommandResult{ExitCode: 1, Stderr: "gh: Not Found (HTTP 404)"}, "api", "repos/"+ghRepo+"/issues/3/parent")
	run.PlanFail("GraphQL: Could not resolve to an issue or pull request with the number of 3. (HTTP 404)", "issue", "view", "3")

	got, err := readerOver(t, run).Parent(t.Context(), "3")
	require.Error(t, err, "an issue that cannot be read has no known parent")
	assert.Empty(t, got)
}

func TestParent_AnIssueWithNoParentIsNotAnErrorButAFailedReadIs(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.PlanResult(model.CommandResult{ExitCode: 1, Stderr: "gh: Not Found (HTTP 404)"}, "api", "repos/"+ghRepo+"/issues/3/parent")
	run.Plan(`{"number":3,"title":"a child"}`, "issue", "view", "3")

	got, err := readerOver(t, run).Parent(t.Context(), "3")
	require.NoError(t, err)
	assert.Empty(t, got)

	run = &proctest.Scripted{}
	run.PlanFail("gh: Server Error (HTTP 500)", "api")

	_, err = readerOver(t, run).Parent(t.Context(), "3")
	require.ErrorContains(t, err, "cannot read the parent of item 3")

	_, err = readerOver(t, run).Parent(t.Context(), "x")
	require.Error(t, err)

	run = &proctest.Scripted{}
	run.Plan("not json", "api")

	_, err = readerOver(t, run).Parent(t.Context(), "3")
	require.Error(t, err, "an answer that is not JSON is unreadable, not an issue with no parent")
}

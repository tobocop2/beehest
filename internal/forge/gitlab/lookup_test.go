package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	serverError = "glab: 500 Server Error"
	jobLink     = "https://gitlab.example.com/group/sub/project/-/jobs/42"
	jobRead     = projectRead + "/jobs/42 --hostname"
)

func TestDefaultBranch_IsTheNameThatTheProjectGives(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"default_branch":"trunk"}`, projectOnly)

	got, err := newForge(t, run).DefaultBranch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "trunk", got)
}

func TestDefaultBranch_RefusesAProjectThatNamesNoneAndAFailedRead(t *testing.T) {
	t.Parallel()

	none := &fakeGlab{}
	none.on(`{}`, projectOnly)

	_, err := newForge(t, none).DefaultBranch(t.Context())
	require.ErrorContains(t, err, "names none")

	failed := &fakeGlab{}
	failed.fail(serverError, projectOnly)

	_, err = newForge(t, failed).DefaultBranch(t.Context())
	require.ErrorContains(t, err, "cannot read the default branch")
}

func TestBranchRef_IsTheTipOfTheBranch(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"commit":{"id":"`+commitA+`"}}`, "/repository/branches/feat%2Fone")

	sha, found, err := newForge(t, run).BranchRef(t.Context(), "feat/one")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, commitA, sha)
}

func TestBranchRef_ABranchThatDoesNotExistIsNotFoundWhenTheProjectIsThere(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"default_branch":"main"}`, projectOnly)
	run.fail(notFound, "/repository/branches/gone")

	sha, found, err := newForge(t, run).BranchRef(t.Context(), "gone")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, sha)
}

func TestBranchRef_RefusesWhatItCannotProve(t *testing.T) {
	t.Parallel()

	missingProject := &fakeGlab{}
	missingProject.fail(notFound, projectRead)

	empty := &fakeGlab{}
	empty.on(`{"commit":{}}`, "/repository/branches/feat")

	failed := &fakeGlab{}
	failed.fail(serverError, "/repository/branches/feat")

	cases := map[string]*fakeGlab{"a missing project": missingProject, "an answer with no commit": empty, "a failed read": failed}

	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, found, err := newForge(t, run).BranchRef(t.Context(), "feat")
			require.Error(t, err)
			assert.False(t, found)
		})
	}
}

func TestTitle_IsTheTitleOfTheMergeRequest(t *testing.T) {
	t.Parallel()

	got, err := newForge(t, sevenRun()).Title(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, "Add it", got)

	failed := &fakeGlab{}
	failed.fail(notFound, mrPath)

	_, err = newForge(t, failed).Title(t.Context(), 7)
	require.ErrorContains(t, err, "cannot read the title of #7")
}

func TestSearch_ReturnsTheItemsThatInvolveTheUser(t *testing.T) {
	t.Parallel()

	items := `[{"iid":1,"author":{"username":"alice"}},{"iid":2,"author":{"username":"x"},"assignees":[{"username":"alice"}]},` +
		`{"iid":3,"author":{"username":"x"},"reviewers":[{"username":"alice"}]},{"iid":4,"author":{"username":"x"}}]`

	for kind, route := range map[model.SearchKind]string{model.SearchPulls: "/merge_requests?", model.SearchIssues: "/issues?"} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(items, route)

			got, err := newForge(t, run).Search(t.Context(), model.SearchRequest{Kind: kind, Involves: "alice", Since: "2026-02-01", Limit: 50})
			require.NoError(t, err)
			assert.Equal(t, []int{1, 2, 3}, got)
			assert.Contains(t, run.Calls[0][1], "updated_after=2026-02-01")
		})
	}
}

func TestSearch_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(serverError, "/merge_requests?")

	_, err := newForge(t, run).Search(t.Context(), model.SearchRequest{Kind: model.SearchPulls, Involves: "alice"})
	require.ErrorContains(t, err, "cannot search")
}

func TestPullCounts_AreTheCommitsAndTheFilesOfTheMergeRequest(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"iid":7,"changes_count":"3"}`, mrSeven)
	run.on(`[{"id":"c1"},{"id":"c2"}]`, mrPath+"/commits")

	commits, files, err := newForge(t, run).PullCounts(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, 2, commits)
	assert.Equal(t, 3, files)
}

func TestPullCounts_RefusesWhatItCannotCount(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, change, failing, message string }{
		{"a failed read of the merge request", `{"changes_count":"3"}`, mrSeven, "cannot read the counts of pull request 7"},
		{"a count of files that is no number", `{"changes_count":"1000+"}`, "", "not a number"},
		{"a failed read of the commits", `{"changes_count":"3"}`, "/commits", "cannot read the commits of pull request 7"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(tc.change, mrSeven)
			run.on(`[]`, mrPath+"/commits")

			if tc.failing != "" {
				run.fail(serverError, tc.failing)
			}

			_, _, err := newForge(t, run).PullCounts(t.Context(), 7)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestCommitters_AreTheEmailsOfTheCommitters(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[{"committer_email":"a@x.org"},{"committer_email":"b@x.org"}]`, mrPath+"/commits")

	got, err := newForge(t, run).Committers(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, []model.Committer{{Email: "a@x.org"}, {Email: "b@x.org"}}, got)

	failed := &fakeGlab{}
	failed.fail(serverError, "/commits")

	_, err = newForge(t, failed).Committers(t.Context(), 7)
	require.Error(t, err)
}

func TestCheckNotStarted_IsTrueForAJobThatIsCreatedOrPending(t *testing.T) {
	t.Parallel()

	for status, want := range map[string]bool{"created": true, "pending": true, "running": false, "success": false} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(`{"status":"`+status+`"}`, jobRead)

			got, err := newForge(t, run).CheckNotStarted(t.Context(), jobLink)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestCheckNotStarted_RefusesALinkWithNoJobAndAFailedRead(t *testing.T) {
	t.Parallel()

	_, err := newForge(t, &fakeGlab{}).CheckNotStarted(t.Context(), "https://gitlab.example.com/x/-/pipelines")
	require.ErrorContains(t, err, "names no job")

	failed := &fakeGlab{}
	failed.fail(serverError, jobRead)

	_, err = newForge(t, failed).CheckNotStarted(t.Context(), jobLink)
	require.ErrorContains(t, err, "cannot read the check at")
}

func TestIssueState_IsOpenOrClosed(t *testing.T) {
	t.Parallel()

	for state, want := range map[string]string{"opened": "OPEN", "closed": "CLOSED"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(`{"state":"`+state+`"}`, "/issues/12")

			got, err := newForge(t, run).IssueState(t.Context(), 12)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestIssueState_RefusesAStateThatAnIssueCannotHaveAndAFailedRead(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"merged", "odd"} {
		run := &fakeGlab{}
		run.on(`{"state":"`+state+`"}`, "/issues/12")

		_, err := newForge(t, run).IssueState(t.Context(), 12)
		require.ErrorContains(t, err, "GitLab says")
	}

	failed := &fakeGlab{}
	failed.fail(serverError, "/issues/12")

	_, err := newForge(t, failed).IssueState(t.Context(), 12)
	require.ErrorContains(t, err, "cannot read the state of issue 12")
}

func closingRun(target string) *fakeGlab {
	run := &fakeGlab{}
	run.on(`{"iid":7,"description":"Closes #5 and Fixes other-org/other-repo#3","target_branch":"`+target+`"}`, mrSeven)
	run.on(`{"default_branch":"main"}`, projectOnly)
	run.on(`[{"references":{"full":"group/sub/project#12"}},{"references":{"full":"other-org/other-repo#3"}},{"references":{"full":"group/sub/project#12"}},{"references":{"full":"junk"}}]`, mrPath+"/closes_issues")
	run.on(`[{"message":"Resolves #9"}]`, mrPath+"/commits")

	return run
}

func TestClosingRefs_OnTheDefaultBranchGitLabListsTheIssues(t *testing.T) {
	t.Parallel()

	got, err := newForge(t, closingRun("main")).ClosingRefs(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, model.ClosingRefs{BaseBranch: "main", DefaultBranch: "main", Issues: []int{12}, Elsewhere: []model.IssueRef{"other-org/other-repo#3"}}, got)
}

func TestClosingRefs_OnAnotherBaseTheClosingWordsOfTheTextStandIn(t *testing.T) {
	t.Parallel()

	got, err := newForge(t, closingRun("dev")).ClosingRefs(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, model.ClosingRefs{BaseBranch: "dev", DefaultBranch: "main", Issues: []int{5, 9}, Elsewhere: []model.IssueRef{"other-org/other-repo#3"}}, got)
}

func TestClosingRefs_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, target, failing string }{
		{"the merge request", "main", mrSeven},
		{"the project", "main", projectOnly},
		{"the closing issues", "main", "/closes_issues"},
		{"the commits", "dev", "/commits"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := closingRun(tc.target)
			run.fail(serverError, tc.failing)

			_, err := newForge(t, run).ClosingRefs(t.Context(), 7)
			require.ErrorContains(t, err, "cannot read the issues that pull request 7 closes")
		})
	}
}

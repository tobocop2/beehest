package gitlab_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const listPath = "/merge_requests?"

// row is a merge request of a list: its number, source and target branch, the id of its author and the merge status.
func row(iid int, source, target string, author int, status string) string {
	return fmt.Sprintf(`{"iid":%d,"title":"t%d","state":"opened","draft":false,"source_branch":%q,"target_branch":%q,"author":{"id":%d,"username":"u%d"},"detailed_merge_status":%q,"labels":[],"assignees":[]}`,
		iid, iid, source, target, author, author, status)
}

func rows(items ...string) string { return "[" + strings.Join(items, ",") + "]" }

func membersCalls(run *fakeGlab) int {
	count := 0

	for _, call := range run.Calls {
		if strings.Contains(strings.Join(call, " "), "/members/all/") {
			count++
		}
	}

	return count
}

func TestAssociation_IsTheRoleOfTheAuthorInTheProject(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, member string
		want         model.Association
	}{
		{"an owner", `{"access_level":50}`, model.AssociationOwner},
		{"a maintainer", `{"access_level":40}`, model.AssociationCollaborator},
		{"a developer", `{"access_level":30}`, model.AssociationCollaborator},
		{"a guest", `{"access_level":10}`, model.AssociationContributor},
		{"a role below guest", `{"access_level":5}`, model.AssociationNone},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(row(7, "feat", "main", 4, ""), mrSeven)
			run.on(tc.member, "/members/all/4")

			got, err := newForge(t, run).Association(t.Context(), 7)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestAssociation_AnAccountThatIsNoMemberIsNone(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(row(7, "feat", "main", 4, ""), mrSeven)
	run.fail(notFound, "/members/all/4")

	got, err := newForge(t, run).Association(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, model.AssociationNone, got)
}

func TestAssociation_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, failing, message string }{
		{"the merge request", mrSeven, "cannot read the author of #7"},
		{"the member", "/members/all/4", "cannot read how account 4 stands"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(row(7, "feat", "main", 4, ""), mrSeven)
			run.fail("glab: 500 Server Error", tc.failing)

			_, err := newForge(t, run).Association(t.Context(), 7)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestBranchPulls_AndSearchPullsGiveEachAuthorAssociationFromOneReadOfTheMember(t *testing.T) {
	t.Parallel()

	for name, list := range map[string]func(*testing.T, *fakeGlab) []model.PullRequest{
		"branch": func(t *testing.T, run *fakeGlab) []model.PullRequest {
			t.Helper()

			got, err := newForge(t, run).BranchPulls(t.Context(), "feat")
			require.NoError(t, err)

			return got
		},
		"search": func(t *testing.T, run *fakeGlab) []model.PullRequest {
			t.Helper()

			got, err := newForge(t, run).SearchPulls(t.Context(), "adapters")
			require.NoError(t, err)

			return got
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(rows(row(7, "feat", "main", 4, ""), row(8, "feat", "main", 4, ""), row(9, "feat", "main", 5, "")), listPath)
			run.on(`{"access_level":30}`, "/members/all/4")
			run.fail(notFound, "/members/all/5")

			got := list(t, run)
			require.Len(t, got, 3)
			assert.Equal(t, model.AssociationCollaborator, got[1].AuthorAssociation)
			assert.Equal(t, model.AssociationNone, got[2].AuthorAssociation)
			assert.Equal(t, 2, membersCalls(run), "one read for each author")
		})
	}
}

func TestBranchPulls_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	list := &fakeGlab{}
	list.fail("glab: 500 Server Error", listPath)

	_, err := newForge(t, list).BranchPulls(t.Context(), "feat")
	require.ErrorContains(t, err, "cannot list the pull requests of branch feat")

	member := &fakeGlab{}
	member.on(rows(row(7, "feat", "main", 4, "")), listPath)
	member.fail("glab: 500 Server Error", "/members/all/4")

	_, err = newForge(t, member).SearchPulls(t.Context(), "x")
	require.ErrorContains(t, err, "cannot read how account 4 stands")
}

func openRun() *fakeGlab {
	run := &fakeGlab{}
	run.on(rows(row(7, "feat", "main", 4, "requested_changes"), row(8, "other", "main", 5, "mergeable")), listPath)
	run.on(`{"approved_by":[]}`, "/merge_requests/7/approvals")
	run.on(`{"approved_by":[{"user":{"username":"carol"}}]}`, "/merge_requests/8/approvals")
	run.on(`{"access_level":50}`, "/members/all/4")
	run.on(`{"access_level":10}`, "/members/all/5")

	return run
}

func TestOpenPulls_CarryTheDecisionAndTheAssociation(t *testing.T) {
	t.Parallel()

	run := openRun()

	got, err := newForge(t, run).OpenPulls(t.Context(), "main")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "CHANGES_REQUESTED", got[0].ReviewDecision)
	assert.Equal(t, model.AssociationOwner, got[0].Association)
	assert.Equal(t, "APPROVED", got[1].ReviewDecision)
	assert.Equal(t, model.AssociationContributor, got[1].Association)
	assert.Contains(t, run.Calls[0][1], "target_branch=main")
}

func TestOpenPulls_WithNoBaseListsEveryOpenMergeRequest(t *testing.T) {
	t.Parallel()

	run := openRun()

	_, err := newForge(t, run).OpenPulls(t.Context(), "")
	require.NoError(t, err)
	assert.NotContains(t, run.Calls[0][1], "target_branch")
}

func TestOpenPulls_AMergeRequestWithNoBranchIsAHoleThatTheListKeeps(t *testing.T) {
	t.Parallel()

	run := openRun()
	run.on(rows(row(7, "feat", "main", 4, ""), row(8, "", "main", 5, "")), listPath)

	got, err := newForge(t, run).OpenPulls(t.Context(), "")
	require.Error(t, err)
	assert.Len(t, got, 2)
}

func TestOpenPulls_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, failing, message string }{
		{"the list", listPath, "cannot list the open pull requests"},
		{"the member", "/members/all/4", "cannot read how account 4 stands"},
		{"the approvals", "/merge_requests/7/approvals", "could not read the reviews of pull request 7"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := openRun()
			run.fail("glab: 500 Server Error", tc.failing)

			_, err := newForge(t, run).OpenPulls(t.Context(), "main")
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestIssueAssignees_AreTheLoginsThatHoldTheIssue(t *testing.T) {
	t.Parallel()

	own := &fakeGlab{}
	own.on(`{"assignees":[{"username":"bob"},{"username":"carol"}]}`, projectRead+"/issues/12 --hostname")

	got, err := newForge(t, own).IssueAssignees(t.Context(), "", 12)
	require.NoError(t, err)
	assert.Equal(t, []string{"bob", "carol"}, got)

	other := &fakeGlab{}
	other.on(`{"assignees":[]}`, "projects/other-org%2Fother-repo/issues/3 --hostname")

	got, err = newForge(t, other).IssueAssignees(t.Context(), "other-org/other-repo", 3)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)
}

func TestIssueAssignees_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(notFound, "/issues/12")

	_, err := newForge(t, run).IssueAssignees(t.Context(), "", 12)
	require.ErrorContains(t, err, "cannot read the assignees of issue 12")
}

func ownRun() *fakeGlab {
	run := &fakeGlab{}
	run.on(rows(row(7, "feat", "main", 4, "requested_changes")), listPath)
	run.on(`[{"id":"c2","committed_date":"2026-02-03T00:00:00Z"},{"id":"c1","committed_date":"2026-02-01T00:00:00Z"}]`, "/merge_requests/7/commits")
	run.on(`{"approved_by":[{"user":{"username":"carol"},"approved_at":"2026-02-04T00:00:00Z"},{"user":{"username":"dave"}}]}`, "/merge_requests/7/approvals")
	run.on(`[{"notes":[{"id":1,"resolvable":true,"resolved":false,"author":{"username":"bob"}}]},{"notes":[{"id":2,"resolvable":true,"resolved":true}]}]`, "/merge_requests/7/discussions")

	return run
}

func TestOwnPulls_AreTheReviewStateOfTheOpenMergeRequestsOfAnAuthor(t *testing.T) {
	t.Parallel()

	run := ownRun()

	got, err := newForge(t, run).OwnPulls(t.Context(), "alice")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Contains(t, run.Calls[0][1], "author_username=alice")
	assert.Equal(t, 7, got[0].Number)
	assert.Equal(t, "2026-02-03T00:00:00Z", got[0].Push)
	assert.Equal(t, []model.ReviewStamp{{Login: "carol", SubmittedAt: "2026-02-04T00:00:00Z"}, {Login: "dave"}}, got[0].Reviews)
	assert.Len(t, got[0].ChangeRequests, 1)
	assert.Equal(t, 1, got[0].OpenThreads)
}

func TestOwnPulls_AMergeRequestWithNoCommitHasNoPush(t *testing.T) {
	t.Parallel()

	run := ownRun()
	run.on(`[]`, "/merge_requests/7/commits")

	got, err := newForge(t, run).OwnPulls(t.Context(), "alice")
	require.NoError(t, err)
	assert.Empty(t, got[0].Push)
}

func TestOwnPulls_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, failing, message string }{
		{"the list", listPath, "cannot list the pull requests of alice"},
		{"the commits", "/merge_requests/7/commits", "cannot read the commits of pull request 7"},
		{"the approvals", "/merge_requests/7/approvals", "could not read the reviews of pull request 7"},
		{"the threads", "/merge_requests/7/discussions", "cannot read the threads of pull request 7"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := ownRun()
			run.fail("glab: 500 Server Error", tc.failing)

			_, err := newForge(t, run).OwnPulls(t.Context(), "alice")
			require.ErrorContains(t, err, tc.message)
		})
	}
}

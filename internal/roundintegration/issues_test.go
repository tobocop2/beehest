package roundintegration_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundintegration"
)

const (
	closesBlock = "## Issues this batch closes\n\n"
	refsBlock   = "## Issues this batch works on\n\n"
)

func member(number int, branch, body string) model.PullRequest {
	got := item(number, "Fix it", branch)
	got.Body = body

	return got
}

// issuesOf returns the body from the first issue heading on.
func issuesOf(body string) string {
	_, after, found := strings.Cut(body, "## Issues")
	if !found {
		return ""
	}

	return "## Issues" + strings.TrimSuffix(after, "\n")
}

func TestBody_ClosesOnlyTheIssuesThatAMemberClosesAndRefsTheOthers(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		members []model.PullRequest
		want    string
	}{
		"a_full_and_a_partial_fix": {
			members: []model.PullRequest{member(7, "12", "Closes #12\n"), member(8, "13", "Refs #13\n")},
			want:    closesBlock + "- Closes #12\n\n" + refsBlock + "- Refs #13",
		},
		"a_member_with_no_line_and_a_member_that_only_addresses": {
			members: []model.PullRequest{member(7, "12", "Some prose.\n"), member(8, "13", "Addresses #13\n")},
			want:    refsBlock + "- Refs #12\n- Refs #13",
		},
		"part_then_full_of_one_issue": {
			members: []model.PullRequest{member(7, "12", "Refs #12"), member(8, "12", "Closes #12")},
			want:    closesBlock + "- Closes #12",
		},
		"full_then_part_of_one_issue": {
			members: []model.PullRequest{member(7, "12", "Closes #12"), member(8, "12", "Refs #12")},
			want:    closesBlock + "- Closes #12",
		},
		"the_lines_name_the_issues_and_not_the_branch": {
			members: []model.PullRequest{member(7, "fix-a", "- fixes: #3, closes #4\r\n* Resolves other/repo#5\nRefs #6 and #7")},
			want:    closesBlock + "- Closes #3\n- Closes #4\n- Closes other/repo#5\n\n" + refsBlock + "- Refs #6\n- Refs #7",
		},
		"a_keyword_in_prose_a_comment_or_a_fence_closes_nothing": {
			members: []model.PullRequest{member(7, "12", "This does not close #12 yet.\n<!--\nCloses #13\n-->\n```\nCloses #14\n```\n")},
			want:    refsBlock + "- Refs #12",
		},
		"a_reverted_member_takes_its_line_with_it": {
			members: []model.PullRequest{member(7, "12", "Closes #12"), member(8, "13", "Closes #13"), member(9, "revert-7", "Reverts acme/tools#7")},
			want:    closesBlock + "- Closes #13",
		},
		"a_revert_of_a_revert_brings_the_line_back": {
			members: []model.PullRequest{member(7, "12", "Closes #12"), member(9, "revert-7", "Reverts #7"), member(10, "revert-9", "Reverts acme/tools#9")},
			want:    closesBlock + "- Closes #12",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, issuesOf(roundintegration.Body(repo, round, trunk, tc.members)))
		})
	}
}

func TestBody_ATitleWithAClosingKeywordClosesNothing(t *testing.T) {
	t.Parallel()

	got := item(7, "Retry the read (closes #5)", "x")

	assert.Contains(t, roundintegration.Body(repo, round, trunk, []model.PullRequest{got}), "| #7 | Retry the read (`closes #5`) |")
}

// rewritten is the body that a run writes over old when the merged pull requests are the members, or old when it writes none.
func rewritten(t *testing.T, old string, members ...model.PullRequest) string {
	t.Helper()

	open := pull(5, "OPEN")
	open.Body = old
	w := &world{found: []model.PullRequest{open}, merged: members}

	_, err := roundintegration.Run(t.Context(), w, request())
	require.NoError(t, err)

	if len(w.bodies) == 0 {
		return old
	}

	return w.bodies[0]
}

func TestRun_KeepsTheTextThatAPersonWroteInTheBody(t *testing.T) {
	t.Parallel()

	first := member(7, "12", "Closes #12")
	second := member(8, "13", "Refs #13")
	before := roundintegration.Body(repo, round, trunk, []model.PullRequest{first})
	// The last line has the form of a generated line. It follows text of a person, so it is text of a person too.
	notes := "\n## Notes\n\n- Closes #99 is a line of mine\n| #1 | my table |\n\n- Closes #98\n"
	edited := "Please read this first.\n\n" + before + notes

	got := rewritten(t, strings.ReplaceAll(edited, "\n", "\r\n"), first, second)

	want := "Please read this first.\n\n" + roundintegration.Body(repo, round, trunk, []model.PullRequest{first, second}) + notes
	assert.Equal(t, want, got)
	assert.Equal(t, got, rewritten(t, got, first, second), "a second run writes nothing")
}

func TestRun_WritesNoBodyThatDiffersOnlyInItsLineEnds(t *testing.T) {
	t.Parallel()

	first := member(7, "12", "Closes #12")
	open := pull(5, "OPEN")
	open.Body = strings.ReplaceAll(roundintegration.Body(repo, round, trunk, []model.PullRequest{first}), "\n", "\r\n")
	w := &world{found: []model.PullRequest{open}, merged: []model.PullRequest{first}}

	_, err := roundintegration.Run(t.Context(), w, request())
	require.NoError(t, err)

	assert.Empty(t, w.bodies)
}

func TestRun_AsksForTheBodyOfEachMergedPullRequest(t *testing.T) {
	t.Parallel()

	w := &world{found: []model.PullRequest{{Number: 3, CrossRepository: new(bool)}}, merged: []model.PullRequest{member(7, "12", "Closes #12")}}

	_, err := roundintegration.Run(t.Context(), w, request())
	require.NoError(t, err)

	assert.Contains(t, w.listed, []string{"--state", "merged", "--base", round, "--json", "number,title,state,headRefName,body"}, "the closing lines are in the bodies")
}

func TestRun_ChangesABodyOfTheFormThatClosedEveryItem(t *testing.T) {
	t.Parallel()

	partial := member(7, "12", "Refs #12")
	old := "Round s1 collects the item pull requests merged into integration/s1. The engine merges this pull request into integration/r1 when the round lands.\n\n" +
		"## Pull requests merged into this branch (1 pull request)\n\n| PR | Change |\n|---|---|\n| #7 | Fix it |\n\n## Issues this batch closes\n\n- Closes #12\n"

	assert.Equal(t, roundintegration.Body(repo, round, trunk, []model.PullRequest{partial}), rewritten(t, old, partial))
}

package github_test

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	readLine   = "gh: HTTP 403: API rate limit exceeded"
	readLater  = "later line with the token ghp_SECRET"
	readStderr = readLine + "\n" + readLater + "\n"
	readCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

type failedRead struct {
	name    string
	message string
	call    func(f *github.Forge) error
}

// failedReads names every read of the forge with the start of its error.
func failedReads() []failedRead {
	ctx := context.Background()
	drop := func(_ any, err error) error { return err }

	return []failedRead{
		{"Reviews_readPages", "could not read the reviews of pull request 7", func(f *github.Forge) error { return drop(f.Reviews(ctx, 7)) }},
		{"Committers_readPages", "could not read the committers of pull request 7", func(f *github.Forge) error { return drop(f.Committers(ctx, 7)) }},
		{"ReadyMarks_readPages", "could not read the ready marks of pull request 7", func(f *github.Forge) error { return drop(f.ReadyMarks(ctx, 7)) }},
		{"Comments_readPages", "could not read the comments of #7", func(f *github.Forge) error { return drop(f.Comments(ctx, 7)) }},
		{"PRBody", "cannot read the body of pull request 7 in owner/name", func(f *github.Forge) error { return drop(f.PRBody(ctx, 7)) }},
		{"PRView", "cannot read pull request 7 (state)", func(f *github.Forge) error { return drop(f.PRView(ctx, 7, "state")) }},
		{"PullRead", "cannot read pull request 7 (", func(f *github.Forge) error { return drop(f.PullRead(ctx, 7)) }},
		{"PullCounts", "cannot read the counts of pull request 7", func(f *github.Forge) error { _, _, err := f.PullCounts(ctx, 7); return err }},
		{"PRList", "cannot list pull requests (--json number)", func(f *github.Forge) error { return drop(f.PRList(ctx, 50, "--json", "number")) }},
		{"PRChecks", "cannot read the checks of pull request 7", func(f *github.Forge) error { return drop(f.PRChecks(ctx, 7)) }},
		{"CommitTree_text", "cannot read the tree of commit " + readCommit, func(f *github.Forge) error { return drop(f.CommitTree(ctx, readCommit)) }},
		{"Compare_text", "cannot compare commit " + readCommit + " with main", func(f *github.Forge) error { return drop(f.Compare(ctx, readCommit, "main")) }},
		{"Login_text", "cannot read the login of the active account", func(f *github.Forge) error { return drop(f.Login(ctx)) }},
		{"TreeBlobs", "cannot list the tree " + readCommit, func(f *github.Forge) error { return drop(f.TreeBlobs(ctx, readCommit)) }},
		{"FailedLog", "cannot read the failed log of job 123", func(f *github.Forge) error { return drop(f.FailedLog(ctx, "https://x/job/123")) }},
		{"OpenChangeRequests_readPull", "could not read the reviews of pull request 7", func(f *github.Forge) error { return drop(f.OpenChangeRequests(ctx, 7)) }},
		{"ClosingRefs", "cannot read the issues that pull request 7 closes", func(f *github.Forge) error { return drop(f.ClosingRefs(ctx, 7)) }},
		{"Association", "cannot read who wrote issue or pull request #7", func(f *github.Forge) error { return drop(f.Association(ctx, 7)) }},
		{"OpenPulls_readList", "cannot list the open pull requests", func(f *github.Forge) error { return drop(f.OpenPulls(ctx, "")) }},
		{"Search", "cannot search prs", func(f *github.Forge) error {
			return drop(f.Search(ctx, model.SearchRequest{Kind: model.SearchPulls, Involves: "me", Since: "2026-01-01", Limit: 50}))
		}},
		{"DefaultBranch", "cannot read the default branch of owner/name", func(f *github.Forge) error { return drop(f.DefaultBranch(ctx)) }},
		{"BranchRef", "cannot read the branch b", func(f *github.Forge) error { _, _, err := f.BranchRef(ctx, "b"); return err }},
		{"Title_issueField", "cannot read the title of #7", func(f *github.Forge) error { return drop(f.Title(ctx, 7)) }},
		{"IssueAssignees", "cannot read the assignees of owner/name#7", func(f *github.Forge) error { return drop(f.IssueAssignees(ctx, "", 7)) }},
		{"CheckNotStarted", "cannot read the annotations of check run 55", func(f *github.Forge) error { return drop(f.CheckNotStarted(ctx, "https://x/runs/55")) }},
	}
}

func TestReads_FailedReadKeepsFirstStderrLine(t *testing.T) {
	t.Parallel()

	for _, tc := range failedReads() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, _ := failing(t, readStderr)

			err := tc.call(f)
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), tc.message), err.Error())
			require.True(t, strings.HasSuffix(err.Error(), ": "+readLine), err.Error())
		})
	}
}

func TestReads_AFailedReadNamesGhBeforeALineThatDoesNotNameIt(t *testing.T) {
	t.Parallel()

	const line = "/opt/bin/gh: line 2: /opt/gone/gh: No such file or directory"

	f, _ := failing(t, line+"\n")

	_, err := f.Association(context.Background(), 7)

	require.EqualError(t, err, "cannot read who wrote issue or pull request #7: gh: "+line)
}

func TestReads_FailedReadDropsLaterStderrLines(t *testing.T) {
	t.Parallel()

	for _, tc := range failedReads() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, _ := failing(t, "\n  "+readStderr)

			require.NotContains(t, tc.call(f).Error(), "ghp_")
		})
	}
}

func TestReads_ABlankStderrAddsNoDetail(t *testing.T) {
	t.Parallel()

	for _, tc := range failedReads() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			blank, _ := failing(t, "\n \n")
			marked, _ := failing(t, "\n \nmark\n")

			withDetail := tc.call(marked)
			require.Error(t, withDetail)
			require.Equal(t, strings.TrimSuffix(withDetail.Error(), ": gh: mark"), tc.call(blank).Error())
		})
	}
}

func TestBranchRef_FailedRefReadWithMissingRepositoryKeepsStderr(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "HTTP 404: Not Found (https://api.github.com/repos/owner/name)\n"+readLater)

	_, found, err := f.BranchRef(context.Background(), "b")
	require.False(t, found)
	require.EqualError(t, err, "cannot read the branch b: gh: HTTP 404: Not Found (https://api.github.com/repos/owner/name)")
}

func TestReads_NoChecksStaysAnEmptyList(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "no checks reported on the 'x' branch\n")

	checks, err := f.PRChecks(context.Background(), 7)
	require.NoError(t, err)
	require.Empty(t, checks)
	require.NotNil(t, checks)
}

func TestReads_AFailedReadWithAWorkflowRefusalMarksIt(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "refusing to allow an OAuth App to create or update workflow\n")

	_, err := f.PRBody(context.Background(), 7)
	require.ErrorIs(t, err, forge.ErrWorkflowPermission)
}

func TestReads_ALongStderrLineIsCutAtACharacterBoundary(t *testing.T) {
	t.Parallel()

	long := "a" + strings.Repeat("é", 300)
	exact := strings.Repeat("b", 200)
	continuation := strings.Repeat("\x80", 250)

	tests := []struct {
		name   string
		stderr string
		want   string
	}{
		{"cuts_inside_a_character_back_to_its_start", long, "a" + strings.Repeat("é", 99) + "..."},
		{"keeps_a_line_of_exactly_the_limit", exact, exact},
		{"cuts_a_line_one_byte_over_the_limit", exact + "c", exact + "..."},
		{"cuts_inside_a_three_byte_character_back_to_its_start", strings.Repeat("b", 198) + "世世", strings.Repeat("b", 198) + "..."},
		{"cuts_inside_a_four_byte_character_back_to_its_start", strings.Repeat("b", 197) + "😀😀", strings.Repeat("b", 197) + "..."},
		{"cuts_a_line_of_only_continuation_bytes_at_the_limit", continuation, continuation[:200] + "..."},
		{"cuts_an_ascii_byte_then_continuation_bytes_at_the_limit", "x" + continuation, "x" + continuation[:199] + "..."},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, _ := failing(t, tc.stderr+"\n")

			_, _, err := f.PullCounts(context.Background(), 7)
			require.EqualError(t, err, "cannot read the counts of pull request 7: gh: "+tc.want)
			require.Equal(t, utf8.ValidString(tc.stderr), utf8.ValidString(err.Error()))
		})
	}
}

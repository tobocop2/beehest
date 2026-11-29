//go:build gitlablive

package gitlab_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/forge/gitlab"
	"github.com/tobocop2/beehest/internal/model"
)

// The live rows run against a seeded GitLab instance. scripts/gitlab-rig.sh starts the instance, seeds it, sets these variables and prints one LIVE line for each row.
// GITLAB_LIVE_FIXTURE names a JSON file that holds the forgetest.Fixture of the seed. GITLAB_LIVE_EDITION is ce or ee.

// live names the instance that the script seeded.
type live struct {
	host, project, token, edition string
	fixture                       forgetest.Fixture
}

func liveEnv(t *testing.T, name string) string {
	t.Helper()

	value := os.Getenv(name)
	if value == "" {
		t.Skipf("%s is not set: run scripts/gitlab-rig.sh", name)
	}

	return value
}

// liveNumber reads a seeded number from the environment.
func liveNumber(t *testing.T, name string) int {
	t.Helper()

	value, err := strconv.Atoi(liveEnv(t, name))
	require.NoError(t, err, name)

	return value
}

// liveRow prints the LIVE line of a row when its test ends.
func liveRow(t *testing.T, id string) {
	t.Helper()
	t.Cleanup(func() {
		switch {
		case t.Skipped():
			fmt.Printf("LIVE %s SKIP\n", id)
		case t.Failed():
			fmt.Printf("LIVE %s FAIL\n", id)
		default:
			fmt.Printf("LIVE %s ok\n", id)
		}
	})
}

func seeded(t *testing.T) live {
	t.Helper()

	text, err := os.ReadFile(liveEnv(t, "GITLAB_LIVE_FIXTURE"))
	require.NoError(t, err)

	got := live{host: liveEnv(t, "GITLAB_LIVE_HOST"), project: liveEnv(t, "GITLAB_LIVE_PROJECT"), token: liveEnv(t, "GITLAB_LIVE_TOKEN"), edition: os.Getenv("GITLAB_LIVE_EDITION")}
	require.NoError(t, json.Unmarshal(text, &got.fixture))

	return got
}

// forgeFor is the adapter as the writer account, through the role runner and the real glab.
func (l live) forgeFor(t *testing.T, token string) *gitlab.Forge {
	t.Helper()

	run := gitlab.RoleRunner(token, l.host, t.TempDir(), map[string]string{"PATH": os.Getenv("PATH")})

	f, err := gitlab.New(l.project, l.host, run)
	require.NoError(t, err)

	return f
}

func TestLive_SharedSuite(t *testing.T) {
	l := seeded(t)

	forgetest.TestForgeWith(t, func(t *testing.T, broken bool) (forge.Forge, forgetest.Fixture) {
		t.Helper()

		token := l.token
		if broken {
			token = "wrong-token-" + l.token
		}

		return l.forgeFor(t, token), l.fixture
	})
}

func TestLive_L1_GlabApiFlags(t *testing.T) {
	liveRow(t, "L1")

	l := seeded(t)
	run := gitlab.RoleRunner(l.token, l.host, t.TempDir(), map[string]string{"PATH": os.Getenv("PATH")})

	help := run.Run(t.Context(), []string{"api", "--help"})
	require.Zero(t, help.ExitCode, help.Stderr)

	for _, flag := range []string{"--paginate", "--method", "--raw-field", "--hostname"} {
		assert.Contains(t, help.Stdout, flag)
	}

	pages := run.Run(t.Context(), []string{"api", "projects/" + strings.ReplaceAll(l.project, "/", "%2F") + "/merge_requests?state=all&per_page=1", "--hostname", l.host, "--paginate"})
	require.Zero(t, pages.ExitCode, pages.Stderr)

	var all [][]json.RawMessage

	dec := json.NewDecoder(strings.NewReader(pages.Stdout))
	for dec.More() {
		var page []json.RawMessage
		require.NoError(t, dec.Decode(&page))

		all = append(all, page)
	}

	assert.Greater(t, len(all), 1, "with one row for each page, the seed's merge requests fill more than one page")
}

func TestLive_L2_UserTokenAndProject(t *testing.T) {
	liveRow(t, "L2")

	l := seeded(t)
	f := l.forgeFor(t, l.token)

	branch, err := f.DefaultBranch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, l.fixture.DefaultBranch, branch)

	write, err := f.CanWriteCI(t.Context())
	require.NoError(t, err)
	assert.Equal(t, l.fixture.CIWrite, write)
}

func TestLive_L3_CountsAndListCeiling(t *testing.T) {
	liveRow(t, "L3")

	l := seeded(t)
	f := l.forgeFor(t, l.token)

	commits, files, err := f.PullCounts(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	assert.Equal(t, l.fixture.Commits, commits)
	assert.Equal(t, l.fixture.Files, files)

	pulls, err := f.PRList(t.Context(), 1000, "--state", "all", "--json", "number,state")
	require.NoError(t, err)
	assert.Greater(t, len(pulls), 100, "the seed makes more merge requests than one page holds")
}

func TestLive_L4_MergePinsTheHead(t *testing.T) {
	liveRow(t, "L4")

	l := seeded(t)
	f := l.forgeFor(t, l.token)
	pr, sha := liveNumber(t, "GITLAB_LIVE_MERGE_MR"), liveEnv(t, "GITLAB_LIVE_MERGE_SHA")

	require.Error(t, f.MergePR(t.Context(), pr, strings.Repeat("a", 40)), "a moved head is refused")
	require.NoError(t, f.MergePR(t.Context(), pr, sha))

	state, err := f.PRView(t.Context(), pr, "state")
	require.NoError(t, err)
	require.NotNil(t, state.State)
	assert.Equal(t, "MERGED", *state.State)
}

func TestLive_L5_DraftPrefixAndHeadLookup(t *testing.T) {
	liveRow(t, "L5")

	l := seeded(t)
	f := l.forgeFor(t, l.token)

	pr, err := f.CreatePR(t.Context(), model.NewPull{Head: liveEnv(t, "GITLAB_LIVE_NEW_BRANCH"), Base: l.fixture.DefaultBranch, Title: "live draft", Body: "live"})
	require.NoError(t, err)

	view, err := f.PRView(t.Context(), pr, "isDraft", "headRefOid")
	require.NoError(t, err)
	require.NotNil(t, view.IsDraft)
	assert.True(t, *view.IsDraft)

	require.NotNil(t, view.HeadRefOid)
	assert.NoError(t, f.Probe(t.Context(), forge.AbilityOpener))

	require.NoError(t, f.SetDraft(t.Context(), pr, false))
}

func TestLive_L6_ReviewsAreApprovals(t *testing.T) {
	liveRow(t, "L6")

	l := seeded(t)

	reviews, err := l.forgeFor(t, l.token).Reviews(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	require.NotEmpty(t, reviews, "the seed approves the merge request")
	assert.Equal(t, model.ReviewApproved, reviews[0].State)
	assert.Empty(t, reviews[0].CommitID, "an approval names no commit on GitLab")
}

func TestLive_L7_ChecksOfAPipelineLessRepo(t *testing.T) {
	liveRow(t, "L7")

	l := seeded(t)

	checks, err := l.forgeFor(t, l.token).PRChecks(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	assert.Empty(t, checks, "the seed has no CI file, so a merge request has no pipeline")
}

func TestLive_L8_CEHasNeitherStatusChecksNorAlerts(t *testing.T) {
	liveRow(t, "L8")

	l := seeded(t)
	if l.edition == "ee" {
		t.Skip("this row is for the CE instance")
	}

	f := l.forgeFor(t, l.token)
	require.ErrorIs(t, f.Probe(t.Context(), forge.AbilityStatuses), forge.ErrNoCapability)
	require.ErrorIs(t, f.Probe(t.Context(), forge.AbilityAlerts), forge.ErrNoCapability)
}

func TestLive_L9_ProtectionOfAWildcardAndAnExactRule(t *testing.T) {
	liveRow(t, "L9")

	l := seeded(t)
	f := l.forgeFor(t, l.token)

	wild, err := f.Protection(t.Context(), liveEnv(t, "GITLAB_LIVE_WILDCARD_BRANCH"))
	require.NoError(t, err)
	assert.True(t, wild.PullRequest, "the rule integration/* lets no account push")

	exact, err := f.Protection(t.Context(), l.fixture.DefaultBranch)
	require.NoError(t, err)
	assert.True(t, exact.PullRequest)

	open, err := f.Protection(t.Context(), l.fixture.Branch)
	require.NoError(t, err)
	assert.False(t, open.PullRequest, "the feature branch has no rule")
	assert.Empty(t, open.RequiredStatuses)
}

func TestLive_L10_CommentsAndThreads(t *testing.T) {
	liveRow(t, "L10")

	l := seeded(t)
	f := l.forgeFor(t, l.token)

	talk, err := f.Comments(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	require.Len(t, talk, 1)
	assert.Equal(t, l.fixture.Comment, talk[0].Body)

	inline, err := f.ReviewComments(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	require.Len(t, inline, 1)
	assert.Equal(t, l.fixture.Inline, inline[0].Body)
	assert.NotEmpty(t, inline[0].Path)

	threads, err := f.UnresolvedThreads(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	assert.Len(t, threads, 1)
}

func TestLive_L11_AssigneesAndAssociation(t *testing.T) {
	liveRow(t, "L11")

	l := seeded(t)
	f := l.forgeFor(t, l.token)

	assignees, err := f.IssueAssignees(t.Context(), "", l.fixture.Issue)
	require.NoError(t, err)
	assert.Contains(t, assignees, l.fixture.Assignee)

	member, err := f.Association(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	assert.Equal(t, model.AssociationCollaborator, member)

	stranger, err := f.Association(t.Context(), liveNumber(t, "GITLAB_LIVE_STRANGER_MR"))
	require.NoError(t, err)
	assert.Equal(t, model.AssociationNone, stranger)
}

func TestLive_L12_TheSystemNoteOfADraftTurnedReady(t *testing.T) {
	liveRow(t, "L12")

	l := seeded(t)
	pr := liveNumber(t, "GITLAB_LIVE_READY_MR")
	run := gitlab.RoleRunner(l.token, l.host, t.TempDir(), map[string]string{"PATH": os.Getenv("PATH")})

	notes := run.Run(t.Context(), []string{"api", "projects/" + strings.ReplaceAll(l.project, "/", "%2F") + "/merge_requests/" + strconv.Itoa(pr) + "/notes", "--hostname", l.host})
	require.Zero(t, notes.ExitCode, notes.Stderr)
	assert.Contains(t, notes.Stdout, "marked this merge request as **ready**", "the system note that a ready mark can be read from")
}

func TestLive_L13_ForcePushWithLeaseOverHTTP(t *testing.T) {
	liveRow(t, "L13")

	l := seeded(t)
	url := liveEnv(t, "GITLAB_LIVE_PUSH_URL")
	dir := t.TempDir()

	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=echo", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=")

		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))

		return string(out)
	}

	authed := strings.Replace(url, "://", "://oauth2:"+l.token+"@", 1)

	git("init", "-q")
	git("-c", "user.name=live", "-c", "user.email=live@example.org", "commit", "-q", "--allow-empty", "-m", "live")
	git("push", "--force-with-lease", authed, "HEAD:refs/heads/live-lease")
}

func TestLive_U_UltimateRowsNeedAKey(t *testing.T) {
	l := seeded(t)
	if l.edition != "ee" {
		for _, id := range []string{"U1", "U2", "U3", "U4", "U5"} {
			fmt.Printf("LIVE %s SKIP\n", id)
		}

		t.Skip("no Ultimate key: the U rows are not covered")
	}

	f := l.forgeFor(t, l.token)

	require.NoError(t, f.Probe(t.Context(), forge.AbilityStatuses))
	fmt.Println("LIVE U1 ok")

	status := model.CommitStatus{SHA: l.fixture.Tip, Context: l.fixture.Check, State: model.StatusSuccess}
	require.NoError(t, f.PostStatus(t.Context(), status))
	fmt.Println("LIVE U2 ok")

	protection, err := f.Protection(t.Context(), l.fixture.DefaultBranch)
	require.NoError(t, err)
	assert.Contains(t, protection.RequiredStatuses, l.fixture.Check)
	fmt.Println("LIVE U3 ok")

	checks, err := f.PRChecks(t.Context(), l.fixture.Pull)
	require.NoError(t, err)
	assert.NotNil(t, checks)
	fmt.Println("LIVE U4 ok")

	require.NoError(t, f.Probe(t.Context(), forge.AbilityAlerts))
	fmt.Println("LIVE U5 ok")
}

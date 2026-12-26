//go:build forgejolive

// The live layer runs the adapter against a real Forgejo that the acceptance script starts. The gate never compiles it.
package forgejo

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	liveWait = 45 * time.Second
	liveTick = time.Second
)

func TestLive_ConformsToForge(t *testing.T) {
	forgetest.TestForgeWith(t, factory)
}

func TestLive_DeclaresItsAbilities(t *testing.T) {
	in := liveInstance(t)

	forgetest.TestForgeAbilities(t, in.forgeOf(t, liveOwner+"/none", liveWriter), []forge.Ability{
		forge.AbilityStatuses, forge.AbilityOpener, forge.AbilityAssignees, forge.AbilityAssociation, forge.AbilityReadyMarks, forge.AbilityAncestry, forge.AbilityTrees, forge.AbilityReviews,
	})
}

func TestLive_RolesAreTokenPerCall(t *testing.T) {
	in := liveInstance(t)

	for who, want := range map[string]string{liveWriter: liveWriter, liveReviewer: liveReviewer, liveOwner: liveOwner} {
		got, err := in.forgeOf(t, liveOwner+"/none", who).Login(t.Context())
		require.NoError(t, err, who)
		assert.Equal(t, want, got, who)
	}

	_, err := in.forgeOf(t, liveOwner+"/none", liveWriter).withToken("not-a-token").Login(t.Context())
	require.Error(t, err, "a token that the instance does not know")

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, in.address+"/api/v1/user", nil)
	require.NoError(t, err)

	response, err := in.client.Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, response.StatusCode, "a call with no token is refused")
}

// withToken is the same repository on the same instance for another token.
func (f *Forge) withToken(token string) *Forge {
	other := *f
	other.token = token

	return &other
}

// headOf reads the head commit of a pull request through the adapter.
func headOf(t *testing.T, f *Forge, pr int) string {
	t.Helper()

	facts, err := f.PullRead(t.Context(), pr)
	require.NoError(t, err)

	return facts.Head
}

// tipOf reads the tip of a branch through the adapter.
func tipOf(t *testing.T, f *Forge, branch string) string {
	t.Helper()

	tip, found, err := f.BranchRef(t.Context(), branch)
	require.NoError(t, err)
	require.True(t, found, branch)

	return tip
}

func TestLive_MergePRRefusesAMovedHead(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)
	pin := w.fx.Tip

	require.NoError(t, f.SetDraft(t.Context(), w.fx.Pull, false))

	c := w.clone
	c.git(t, "checkout", "feature")
	c.commit(t, map[string]string{"late.txt": "late\n"})
	c.git(t, "push", "origin", "feature")

	moved := c.git(t, "rev-parse", "HEAD")

	require.Eventually(t, func() bool { return headOf(t, f, w.fx.Pull) == moved }, liveWait, liveTick, "the instance reads the new head")

	before := tipOf(t, f, "main")

	require.Error(t, f.MergePR(t.Context(), w.fx.Pull, pin), "the pin is the old head")
	assert.Equal(t, before, tipOf(t, f, "main"), "the refused merge changed nothing")

	var last error

	merged := func() bool {
		last = f.MergePR(t.Context(), w.fx.Pull, moved)

		return last == nil
	}

	if !assert.Eventually(t, merged, liveWait, liveTick, "the merge at the right head") {
		require.NoError(t, last)
	}

	assert.NotEqual(t, before, tipOf(t, f, "main"), "the merge moved the base")
}

func TestLive_PostStatusThenProtection(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)

	require.NoError(t, f.PostStatus(t.Context(), model.CommitStatus{SHA: w.fx.Tip, Context: "beehest/gate", State: model.StatusSuccess, Description: "gate"}))
	assert.Contains(t, string(w.in.must(t, liveOwner, http.MethodGet, "/repos/"+w.repo+"/commits/"+w.fx.Tip+"/statuses", nil)), "beehest/gate")

	w.in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/branches", map[string]any{"new_branch_name": "integration/round", "old_ref_name": "main"})
	w.protect(t, "integration/round", "beehest/gate", "beehest/review")

	// The instance names the rule of a branch only to an admin of the repository, so the rule is read as the owner, and the writer gets an error and no guess.
	_, err := f.Protection(t.Context(), "integration/round")
	require.Error(t, err, "a writer that is no admin cannot read the rule")

	admin := w.in.forgeOf(t, w.repo, liveOwner)

	got, err := admin.Protection(t.Context(), "integration/round")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{PullRequest: true, RequiredStatuses: []string{"beehest/gate", "beehest/review"}}, got)

	open, err := admin.Protection(t.Context(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{RequiredStatuses: []string{}}, open, "a branch with no rule requires nothing")
}

// protect makes a rule for a branch: no direct push, and the statuses must pass.
func (w *world) protect(t *testing.T, branch string, contexts ...string) {
	t.Helper()

	w.in.must(t, liveOwner, http.MethodPost, "/repos/"+w.repo+"/branch_protections", map[string]any{
		"rule_name": branch, "branch_name": branch, "enable_push": false, "enable_status_check": true, "status_check_contexts": contexts,
	})
}

func TestLive_SetDraftRoundTrip_AndReadyMarks(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)

	read := func() bool {
		facts, err := f.PullRead(t.Context(), w.fx.Pull)
		require.NoError(t, err)

		return facts.Draft
	}

	require.True(t, read(), "the seed makes a draft")

	require.NoError(t, f.SetDraft(t.Context(), w.fx.Pull, false))
	assert.False(t, read())

	marks, err := f.ReadyMarks(t.Context(), w.fx.Pull)
	require.NoError(t, err)
	assert.Equal(t, []string{liveWriter}, marks)

	require.NoError(t, f.SetDraft(t.Context(), w.fx.Pull, true))
	assert.True(t, read())

	marks, err = f.ReadyMarks(t.Context(), w.fx.Pull)
	require.NoError(t, err)
	assert.Equal(t, []string{liveWriter}, marks, "putting the prefix back is not a ready mark")
}

func TestLive_QueuedMergeIgnoresThePin(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)

	require.NoError(t, f.SetDraft(t.Context(), w.fx.Pull, false))
	w.protect(t, "main", "beehest/gate")

	wrong := strings.Repeat("0", 40)
	require.NotEqual(t, wrong, w.fx.Tip)

	status, answer := w.in.call(t, liveWriter, http.MethodPost, fmt.Sprintf("/repos/%s/pulls/%d/merge", w.repo, w.fx.Pull),
		map[string]any{"Do": "merge", "merge_when_checks_succeed": true, "head_commit_id": wrong})

	// This test is the evidence that Forgejo has no queue that holds a pin. It fails on the day the instance checks the pin when it arms the merge.
	assert.Equal(t, http.StatusCreated, status, "a merge that waits for the checks is armed with a wrong pin: %s", answer)
}

func TestLive_ClosingRefsMatchTheFixture(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)

	got, err := f.ClosingRefs(t.Context(), w.fx.Pull)
	require.NoError(t, err)
	assert.Equal(t, w.fx.Closing, got)

	got, err = f.ClosingRefs(t.Context(), w.fx.NoClosing)
	require.NoError(t, err)
	assert.Equal(t, model.ClosingRefs{BaseBranch: "main", DefaultBranch: "main", Issues: []int{}, Elsewhere: []model.IssueRef{}}, got)
}

func TestLive_AssociationOfTheOutsider(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)

	issueBy := func(who string) int {
		return numberOf(t, w.in.must(t, who, http.MethodPost, "/repos/"+w.repo+"/issues", map[string]any{"title": "by " + who}), "number")
	}

	for who, want := range map[string]model.Association{liveOwner: model.AssociationOwner, liveReviewer: model.AssociationCollaborator, liveOutsider: model.AssociationNone} {
		got, err := f.Association(context.Background(), issueBy(who))
		require.NoError(t, err, who)
		assert.Equal(t, want, got.Association, who)
		assert.True(t, got.Account.Known(), "the instance gives the login and the number")
	}

	got, err := f.Association(t.Context(), w.fx.Pull)
	require.NoError(t, err)
	assert.Equal(t, model.AssociationCollaborator, got.Association, "the author of the pull request is the writer")
}

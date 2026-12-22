package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// newPullRig is the push rig with the clone of the project, the commit of the lane on refs/pull/7/head of the remote, as a forge keeps the head of a pull request, and a later commit in the lane.
func newPullRig(t *testing.T) *pushRig {
	t.Helper()

	r := newPushRig(t)
	r.cloned(t)
	git(t, r.lane, "push", "-q", r.remote, "HEAD:refs/pull/7/head")
	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "later")

	return r
}

func TestPusher_FetchPullBringsTheHeadOfThePullRequestToTheCloneAndTheLaneAndChecksNothingOut(t *testing.T) {
	t.Parallel()

	r := newPullRig(t)
	before := out(t, r.lane, "rev-parse", "HEAD")
	require.NotEqual(t, r.head, before, "the lane starts on a later commit")

	head, err := r.pusher.FetchPull(t.Context(), "p", "fix-7", 7)

	require.NoError(t, err)
	assert.Equal(t, r.head, head, "the call returns the commit that refs/pull/7/head names")
	assert.Equal(t, before, out(t, r.lane, "rev-parse", "HEAD"), "the fetch moves no folder")
	assert.Equal(t, r.head, out(t, r.lane, "rev-parse", worktree.PullRef(7)), "the lane holds the ref that the prompt names")
	assert.Equal(t, r.head, out(t, r.clone, "rev-parse", worktree.PullRef(7)), "the clone holds it too")
	assert.Equal(t, []string{"p"}, r.held, "the fetch runs under the lock of the clone")
}

func TestPusher_FetchPullRunsNoHookOfTheRepository(t *testing.T) {
	t.Parallel()

	r := newPullRig(t)
	marker := filepath.Join(t.TempDir(), "ran")
	hook := "#!/bin/sh\ntouch " + marker + "\n"
	require.NoError(t, os.MkdirAll(filepath.Join(r.clone, ".git", "hooks"), 0o700))
	require.NoError(t, exectest.Write(filepath.Join(r.clone, ".git", "hooks", "reference-transaction"), hook))

	_, err := r.pusher.FetchPull(t.Context(), "p", "fix-7", 7)

	require.NoError(t, err)
	assert.NoFileExists(t, marker, "the hook that git runs for each change of a ref did not run")
}

func TestPusher_FetchPullOfANumberThatTheRemoteLacksIsAnErrorAndLeavesTheLane(t *testing.T) {
	t.Parallel()

	r := newPullRig(t)
	before := out(t, r.lane, "rev-parse", "HEAD")

	_, err := r.pusher.FetchPull(t.Context(), "p", "fix-7", 8)

	require.ErrorContains(t, err, "fetch the head of pull request 8")
	assert.Equal(t, before, out(t, r.lane, "rev-parse", "HEAD"), "a failed fetch changes nothing in the lane")
}

func TestPusher_FetchPullOfAProjectWithNoSourceAndNoForgeIsAnErrorAndLeavesTheLane(t *testing.T) {
	t.Parallel()

	r := newPullRig(t)
	r.project.Source = ""
	before := out(t, r.lane, "rev-parse", "HEAD")

	_, err := r.pusher.FetchPull(t.Context(), "p", "fix-7", 7)

	require.ErrorIs(t, err, errNoForge)
	assert.Equal(t, before, out(t, r.lane, "rev-parse", "HEAD"), "a project whose remote cannot be read changes nothing in the lane")
	assert.Empty(t, r.held, "the call fails before it takes the lock of the clone")
}

func TestPusher_FetchPullOfAPullRefThatIsNotACommitIsAnErrorAndLeavesTheLane(t *testing.T) {
	t.Parallel()

	r := newPullRig(t)
	git(t, r.remote, "update-ref", "refs/pull/9/head", out(t, r.remote, "write-tree"))
	before := out(t, r.lane, "rev-parse", "HEAD")

	_, err := r.pusher.FetchPull(t.Context(), "p", "fix-7", 9)

	require.ErrorContains(t, err, "read the head of pull request 9")
	assert.Equal(t, before, out(t, r.lane, "rev-parse", "HEAD"), "a ref that names a tree changes nothing in the lane")
}

func TestPusher_FetchPullForAnItemWithNoLaneIsAnErrorThatNamesTheFolderOfTheLane(t *testing.T) {
	t.Parallel()

	r := newPullRig(t)

	_, err := r.pusher.FetchPull(t.Context(), "p", "nolane", 7)

	require.ErrorContains(t, err, "copy the head of pull request 7 into "+filepath.Join(r.repos, "absent"))
}

package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func TestLanes_EnsureSetsARemoteRefForEachBranchAndTagThatAPushSent(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	work := commit(t, dir, "work")
	_, pushed := worktree.PushRepository(r.clones.Repos, "p")
	require.NoError(t, os.MkdirAll(pushed, 0o700))
	git(t, pushed, "init", "-q", "--bare", "--template=")
	git(t, dir, "push", "-q", pushed, "HEAD:refs/heads/bb-1", "HEAD:refs/tags/v1")

	_, err = r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")

	require.NoError(t, err)
	assert.Equal(t, work, out(t, dir, "rev-parse", "refs/remotes/pushed/bb-1"))
	assert.Equal(t, work, out(t, dir, "rev-parse", "refs/remotes/pushed-tags/v1"))
}

func TestLanes_ASyncSetsARemoteRefForEachTagOfTheRemote(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)
	// A tag of the remote can hold a commit that no branch holds.
	tagged := out(t, r.clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit-tree", "refs/remotes/origin/main^{tree}", "-m", "tagged")
	git(t, r.clone, "tag", "v0", tagged)

	require.NoError(t, r.clones.SyncLanes(t.Context(), r.clone))

	assert.Equal(t, tagged, out(t, dir, "rev-parse", "refs/remotes/remote-tags/v0"))
}

func TestLanes_EnsureIsAnErrorWhenThePushRepositoryCannotBeRead(t *testing.T) {
	t.Parallel()

	for name, spoil := range map[string]func(t *testing.T, pushed string){
		"its config is a link to itself": func(t *testing.T, pushed string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(pushed, 0o700))
			require.NoError(t, os.Symlink("config", filepath.Join(pushed, "config")))
		},
		"it is no repository": func(t *testing.T, pushed string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(pushed, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(pushed, "config"), nil, 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			_, pushed := worktree.PushRepository(r.clones.Repos, "p")
			// The folder of the item is there already, so the call that follows reads the push repository to import its refs and for nothing else.
			_, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
			require.NoError(t, err)
			require.NoError(t, os.RemoveAll(pushed))
			require.NoError(t, os.MkdirAll(filepath.Dir(pushed), 0o700))
			spoil(t, pushed)

			_, err = r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")

			require.ErrorContains(t, err, pushed)
		})
	}
}

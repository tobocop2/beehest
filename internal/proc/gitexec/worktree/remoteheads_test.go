package worktree_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func TestRemoteHeads_TwoCallersAtTheSameMomentMakeOnePushRepository(t *testing.T) {
	t.Parallel()

	for range 40 {
		r := newCloneRig(t)
		r.clones.Hold = worktree.CloneLock{Repos: r.repos}.Hold
		require.NoDirExists(t, r.push)

		var (
			wait  sync.WaitGroup
			heads [2]string
			errs  [2]error
		)

		start := make(chan struct{})

		for i := range heads {
			wait.Go(func() {
				<-start
				heads[i], errs[i] = r.clones.RemoteHeads(t.Context(), "p")
			})
		}

		close(start)
		wait.Wait()

		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		assert.Contains(t, heads[0], "refs/heads/main")
		assert.Equal(t, heads[0], heads[1])
	}
}

func TestRemoteHeads_AFailureOfTheLockReadsNoRemote(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.blockPushRepository()
	r.clones.Hold = worktree.CloneLock{Repos: r.clones.Repos}.Hold

	_, err := r.clones.RemoteHeads(t.Context(), "p")

	require.ErrorContains(t, err, "p")
}

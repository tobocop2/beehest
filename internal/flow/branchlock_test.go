package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// unlockedReads serves the branches of the remote only to a caller that holds no lock of the clone.
type unlockedReads struct{ *fakeTrees }

func (unlockedReads) RemoteHeads(context.Context, string) (string, error) { return branchHeads, nil }

func TestRemoteBranch_ReadsTheRemoteAsACallerThatHoldsNoLockOfTheClone(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.trees.heads = "fedcba\trefs/heads/main\n"
	engine := launchedWith(t, h, func(deps *Deps) { deps.Trees = unlockedReads{h.trees} })
	s := &script{e: engine, in: ItemInput{Item: testItem, Project: testProject}}

	got, err := s.readRemoteBranch(t.Context(), testItem)

	require.NoError(t, err)
	require.Equal(t, headsTip, got.Outputs["sha"])
}

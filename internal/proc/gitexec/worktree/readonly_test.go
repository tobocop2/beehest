package worktree_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// marks is a git runner that notes for each call whether it is marked as a read.
type marks struct {
	runner proc.Runner
	seen   *[]bool
}

func (m marks) Run(ctx context.Context, args []string) model.CommandResult {
	*m.seen = append(*m.seen, proc.ReadOnly(ctx))

	return m.runner.Run(ctx, args)
}

func TestReads_TheGateTheMergeAndTheOwnerCommandMarkEachGitCallAsARead(t *testing.T) {
	t.Parallel()

	var seen []bool

	dir := repoWithCommit(t)
	head := out(t, dir, "rev-parse", "HEAD")
	git := func(ctx context.Context, project, dir string, timeout time.Duration, failure string, args ...string) (string, error) {
		seen = append(seen, proc.ReadOnly(ctx))

		return realGit(ctx, project, dir, timeout, failure, args...)
	}

	gate := worktree.GateReads{Git: git, Timeout: time.Minute}
	require.NoError(t, gate.Hold(t.Context(), "p", dir, "", head))

	_, err := gate.Tree(t.Context(), "p", dir)
	require.NoError(t, err)

	_, err = worktree.BatchReads{Git: git, Timeout: time.Minute}.Tree(t.Context(), "p", dir, head)
	require.NoError(t, err)

	assert.Equal(t, []bool{true, true, true, true}, seen)

	seen = nil
	r := newCloneRig(t)
	r.cloned(t)

	reads, runner := ownReads(r), marks{runner: r.clones.Git(r.clone), seen: &seen}
	tip := out(t, r.clone, "rev-parse", "HEAD")

	_, err = reads.Contains(t.Context(), runner, tip, tip)
	require.NoError(t, err)

	_, err = reads.RawChange(t.Context(), runner, tip, tip)
	require.NoError(t, err)

	_, err = reads.TextChange(t.Context(), runner, tip, tip)
	require.NoError(t, err)

	assert.Equal(t, []bool{true, true, true}, seen)
}

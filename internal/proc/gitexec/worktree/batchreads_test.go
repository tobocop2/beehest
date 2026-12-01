package worktree_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// tipForge is a forge that knows one branch tip, or fails.
type tipForge struct {
	forge.Forge

	commit string
	found  bool
	err    error
}

func (f tipForge) BranchRef(context.Context, string) (string, bool, error) {
	return f.commit, f.found, f.err
}

func TestBatchReads_FolderReturnsTheWorktreeOfTheItemAndRefusesAnItemWithNone(t *testing.T) {
	t.Parallel()

	got, err := worktree.BatchReads{Trees: folderIs{dir: "/tree"}}.Folder(t.Context(), "p", "1")
	require.NoError(t, err)
	assert.Equal(t, "/tree", got)

	_, err = worktree.BatchReads{Trees: folderIs{}}.Folder(t.Context(), "p", "1")
	require.ErrorContains(t, err, "item 1 of project p has no worktree, so merge cannot run git for it")

	_, err = worktree.BatchReads{Trees: folderIs{err: errFetch}}.Folder(t.Context(), "p", "1")
	require.ErrorIs(t, err, errFetch)
	require.ErrorContains(t, err, "find the folder of item 1")
}

func TestBatchReads_TreeReadsTheTreeIdOfACommitAndFailsForACommitThatIsNotThere(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	reads := worktree.BatchReads{Git: realGit, Timeout: time.Minute}
	head := out(t, dir, "rev-parse", "HEAD")

	got, err := reads.Tree(t.Context(), "p", dir, head)
	require.NoError(t, err)
	assert.Equal(t, out(t, dir, "rev-parse", head+"^{tree}"), got)

	_, err = reads.Tree(t.Context(), "p", dir, "no-such-commit")
	require.ErrorContains(t, err, "git rev-parse of no-such-commit in")
}

func TestBatchReads_FetchedFetchesTheRemoteAndReturnsTheFolderAndFetchesNothingForAnItemWithNoFolder(t *testing.T) {
	t.Parallel()

	var fetched []string
	reads := worktree.BatchReads{Trees: folderIs{dir: "/tree"}, Fetch: func(_ context.Context, project string) error {
		fetched = append(fetched, project)

		return nil
	}}

	got, err := reads.Fetched(t.Context(), "p", "1", "main")
	require.NoError(t, err)
	assert.Equal(t, "/tree", got)
	assert.Equal(t, []string{"p"}, fetched)

	reads.Fetch = func(context.Context, string) error { return errFetch }
	_, err = reads.Fetched(t.Context(), "p", "1", "main")
	require.ErrorIs(t, err, errFetch)
	require.ErrorContains(t, err, "fetch the base main of project p")

	fetched = nil
	reads.Trees = folderIs{}
	reads.Fetch = func(_ context.Context, project string) error {
		fetched = append(fetched, project)

		return nil
	}

	_, err = reads.Fetched(t.Context(), "p", "1", "main")
	require.ErrorContains(t, err, "has no worktree")
	assert.Empty(t, fetched, "no folder, no fetch")
}

func TestForgeTip_ReturnsTheTipThatTheForgeNamesAndNamesTheBaseWhenItCannotRead(t *testing.T) {
	t.Parallel()

	got, err := worktree.ForgeTip(t.Context(), tipForge{commit: "abc", found: true}, "p", "main")
	require.NoError(t, err)
	assert.Equal(t, "abc", got)

	_, err = worktree.ForgeTip(t.Context(), tipForge{err: errFetch}, "p", "main")
	require.ErrorIs(t, err, errFetch)
	require.ErrorContains(t, err, "cannot read the tip of main on the forge of project p")

	_, err = worktree.ForgeTip(t.Context(), tipForge{}, "p", "main")
	require.ErrorContains(t, err, "the branch is not there")
}

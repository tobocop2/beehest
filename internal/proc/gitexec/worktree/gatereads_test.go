package worktree_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var errFetch = errors.New("the fetch failed")

// realGit is a GitCall over the real git, with the output and the error text that program.Programs.Git gives.
func realGit(ctx context.Context, _, dir string, timeout time.Duration, failure string, args ...string) (string, error) {
	got := gitexec.New(dir, timeout).Run(ctx, args)
	if got.ExitCode != 0 {
		return "", fmt.Errorf("%s in %s: %s", failure, dir, strings.TrimSpace(got.Stderr))
	}

	return strings.TrimSpace(got.Stdout), nil
}

// answers is a GitCall that returns one text for every call, or the error.
func answers(text string, err error) worktree.GitCall {
	return func(context.Context, string, string, time.Duration, string, ...string) (string, error) {
		return text, err
	}
}

// folderIs is the trees of an item: one folder, or the error.
type folderIs struct {
	dir string
	err error
}

func (f folderIs) Path(context.Context, string, string) (string, error) { return f.dir, f.err }

func TestGateReads_TreeReadsTheHeadTheTreeOfTheHeadAndWhetherTheWorktreeIsClean(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	reads := worktree.GateReads{Git: realGit, Timeout: time.Minute}

	got, err := reads.Tree(t.Context(), "p", dir)
	require.NoError(t, err)
	assert.Equal(t, worktree.TreeState{Head: out(t, dir, "rev-parse", "HEAD"), Tree: out(t, dir, "rev-parse", "HEAD^{tree}"), Clean: true}, got)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("x"), 0o600))

	got, err = reads.Tree(t.Context(), "p", dir)
	require.NoError(t, err)
	assert.False(t, got.Clean, "an untracked file is a change")
}

func TestGateReads_TreeFailsWhenGitFailsOrAnswersWithTheWrongNumberOfLines(t *testing.T) {
	t.Parallel()

	_, err := worktree.GateReads{Git: realGit, Timeout: time.Minute}.Tree(t.Context(), "p", t.TempDir())
	require.ErrorContains(t, err, "git rev-parse in", "a folder that is no repository")

	_, err = worktree.GateReads{Git: answers("only-one-line", nil)}.Tree(t.Context(), "p", "/tree")
	require.ErrorContains(t, err, "git rev-parse in /tree printed 1 lines, and the head and the tree make 2")

	status := func(_ context.Context, _, _ string, _ time.Duration, _ string, args ...string) (string, error) {
		if args[0] == "status" {
			return "", errFetch
		}

		return "head\ntree", nil
	}
	_, err = worktree.GateReads{Git: status}.Tree(t.Context(), "p", "/tree")
	require.ErrorIs(t, err, errFetch, "the status read fails")
}

func TestGateReads_StateReadsTheWorktreeOfTheItemAndRefusesAnItemWithNoWorktree(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)

	folder, state, err := worktree.GateReads{Git: realGit, Timeout: time.Minute, Trees: folderIs{dir: dir}}.State(t.Context(), "p", "1")
	require.NoError(t, err)
	assert.Equal(t, dir, folder)
	assert.Equal(t, out(t, dir, "rev-parse", "HEAD"), state.Head)

	_, _, err = worktree.GateReads{Git: realGit, Trees: folderIs{}}.State(t.Context(), "p", "1")
	require.ErrorContains(t, err, "item 1 of project p has no worktree, so the gate cannot read the commit its program judges")

	_, _, err = worktree.GateReads{Git: realGit, Trees: folderIs{err: errFetch}}.State(t.Context(), "p", "1")
	require.ErrorIs(t, err, errFetch)
	require.ErrorContains(t, err, "find the folder of item 1")
}

func TestGateReads_HoldFetchesACommitTheCloneLacksOnceAndFailsWhenTheCloneStillLacksIt(t *testing.T) {
	t.Parallel()

	source := repoWithCommit(t)
	clone := filepath.Join(t.TempDir(), "clone")
	git(t, filepath.Dir(clone), "clone", "-q", source, clone)

	git(t, source, "commit", "-q", "--allow-empty", "-m", "late")
	late := out(t, source, "rev-parse", "HEAD")
	have := out(t, clone, "rev-parse", "HEAD")

	var fetched []string
	reads := worktree.GateReads{Git: realGit, Timeout: time.Minute, Fetch: func(ctx context.Context, _, remote, sha string) error {
		fetched = append(fetched, sha)

		return worktree.GitExit("fetch", clone, gitexec.New(clone, 0).Run(ctx, []string{"fetch", "-q", "--no-tags", remote, sha}))
	}}

	require.NoError(t, reads.Hold(t.Context(), "p", clone, source, have))
	assert.Empty(t, fetched, "a commit that the clone holds is not fetched")

	require.NoError(t, reads.Hold(t.Context(), "p", clone, source, late))
	assert.Equal(t, []string{late}, fetched)
	assert.Equal(t, late, out(t, clone, "rev-parse", late+"^{commit}"))

	missing := strings.Repeat("a", 40)

	err := reads.Hold(t.Context(), "p", clone, source, missing)
	require.ErrorContains(t, err, "fetch the commit", "the fetch of an id that the source lacks fails")

	noop := worktree.GateReads{Git: realGit, Timeout: time.Minute, Fetch: func(context.Context, string, string, string) error { return nil }}
	require.ErrorContains(t, noop.Hold(t.Context(), "p", clone, source, missing), "git cat-file", "a fetch that brings nothing leaves the commit missing")
}

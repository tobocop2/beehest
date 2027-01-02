package worktree

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// reviewsIn returns the checkouts under a new folder root, made from the clone source for every project.
func reviewsIn(root string, source Source) Reviews {
	return Reviews{Root: root, Source: func(string) Source { return source }}
}

func noteditable(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.Mode().Perm()&0o222 == 0
}

func TestReviews_CheckoutOfAStepWithEditsOrAFolderWithNoRepositoryIsTheFolderItself(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	reviews := Reviews{Root: filepath.Join(t.TempDir(), "checkouts"), Source: func(string) Source {
		t.Error("the source of a clone is read for a step that needs no checkout")

		return Source{}
	}}

	for name, test := range map[string]struct {
		request Review
		dir     string
	}{
		"a step with edits":            {Review{Project: "p", Item: "i"}, repo},
		"a folder with no repository":  {Review{Project: "p", Item: "i", NoEdits: true}, t.TempDir()},
		"a step with edits and no git": {Review{Project: "p", Item: "i"}, t.TempDir()},
	} {
		got, done, err := reviews.Checkout(t.Context(), test.request, test.dir)
		require.NoError(t, err, name)

		done()

		assert.Equal(t, test.dir, got, name)
	}
}

func TestCheckoutAt_IsAWorktreeAtTheCommitThatTheProgramMayWriteAndThatGoesAway(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	head := gitText(t, repo, "rev-parse", "HEAD")
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "later")

	source := sourceFor(repo, free)
	folder := func() (string, error) { return os.MkdirTemp(t.TempDir(), "at") }

	got, done, err := CheckoutAt(t.Context(), Review{Project: "p", Item: "i", At: head}, repo, source, folder)
	require.NoError(t, err)

	assert.Equal(t, head, gitText(t, got, "rev-parse", "HEAD"))
	assert.False(t, noteditable(got))
	assert.Equal(t, 1, worktreeRecords(t, repo))

	done()
	assert.NoDirExists(t, got)
	assert.Zero(t, worktreeRecords(t, repo))

	_, _, err = CheckoutAt(t.Context(), Review{Project: "p", Item: "i", At: "0123456789abcdef0123456789abcdef01234567"}, repo, source, folder)
	require.ErrorContains(t, err, "does not hold the commit")

	_, _, err = CheckoutAt(t.Context(), Review{Project: "p", Item: "i", At: head}, repo, source, func() (string, error) { return "", os.ErrPermission })
	require.ErrorIs(t, err, os.ErrPermission)
}

func TestCheckoutAt_ASecondDiscardKeepsTheNextCheckoutInTheSameFolder(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	head := gitText(t, repo, "rev-parse", "HEAD")
	tmp := filepath.Join(t.TempDir(), "0")
	folder := func() (string, error) { return tmp, os.Mkdir(tmp, ownerOnly) }

	_, first, err := CheckoutAt(t.Context(), Review{Project: "p", Item: "i", At: head}, repo, sourceFor(repo, free), folder)
	require.NoError(t, err)
	first()

	next, done, err := CheckoutAt(t.Context(), Review{Project: "p", Item: "i", At: head}, repo, sourceFor(repo, free), folder)
	require.NoError(t, err)

	first()

	assert.DirExists(t, next)
	assert.Equal(t, 1, worktreeRecords(t, repo), "git still knows the next checkout")

	done()

	assert.NoDirExists(t, tmp)
	assert.Zero(t, worktreeRecords(t, repo))
}

func TestReviews_CheckoutIsAFreshWorktreeAtTheHeadWithNoWriteBitForAStepWithNoSandbox(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	root := filepath.Join(t.TempDir(), "checkouts")
	request := Review{Project: "p", Item: "i", Call: "c", NoEdits: true}

	got, done, err := reviewsIn(root, sourceFor(repo, free)).Checkout(t.Context(), request, repo)
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(root, "p", "i", "c", "work"), got)
	assert.True(t, noteditable(got), "a step with no sandbox gets a checkout with no write bit")
	assert.Equal(t, 1, worktreeRecords(t, repo))

	done()

	assert.NoDirExists(t, filepath.Join(root, "p", "i", "c"), "the discard removes the copy")
	assert.Zero(t, worktreeRecords(t, repo), "the discard forgets the record of the copy")
}

func TestReviews_CheckoutOfASandboxedStepKeepsTheWriteBit(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	request := Review{Project: "p", Item: "i", NoEdits: true, Sandboxed: true}

	got, done, err := reviewsIn(filepath.Join(t.TempDir(), "checkouts"), sourceFor(repo, free)).Checkout(t.Context(), request, repo)
	require.NoError(t, err)

	defer done()

	assert.False(t, noteditable(got), "only the sandbox denies the write of a sandboxed step")
}

func TestReviews_CheckoutOfARerunHasTheSamePathAndDiscardsTheCheckoutThatAKilledRunLeft(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	reviews := reviewsIn(filepath.Join(t.TempDir(), "checkouts"), sourceFor(repo, free))
	request := Review{Project: "p", Item: "i", Call: "c", NoEdits: true, Sandboxed: true}

	first, _, err := reviews.Checkout(t.Context(), request, repo)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(first, "left"), []byte("x"), 0o600))

	second, done, err := reviews.Checkout(t.Context(), request, repo)
	require.NoError(t, err)

	defer done()

	assert.Equal(t, first, second)
	assert.NoFileExists(t, filepath.Join(second, "left"), "the checkout of the killed run is gone")
	assert.Equal(t, 1, worktreeRecords(t, repo))
}

func TestReviews_FolderNamesTheStepWhenTheCallIsEmpty(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "checkouts")
	reviews := Reviews{Root: root}

	named, err := reviews.Folder(Review{Project: "p", Item: "i", Call: "c"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "p", "i", "c"), named)

	unnamed, err := reviews.Folder(Review{Project: "p", Item: "i"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "p", "i", "step"), unnamed)

	info, err := os.Stat(root)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(ownerOnly), info.Mode().Perm())
}

func TestReviews_FolderKeepsTheCheckoutsOfTwoStateFoldersApart(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "checkouts")
	reviews := Reviews{Root: root}

	first, err := reviews.Folder(Review{Project: "p", Item: "i", Call: "c", State: "aa"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "state-aa", "p", "i", "c"), first)

	second, err := reviews.Folder(Review{Project: "p", Item: "i", Call: "c", State: "bb"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "state-bb", "p", "i", "c"), second)
}

func TestReviews_FolderIsAnErrorWhenTheRootCannotBeMadeOrAnotherUserCanWriteIt(t *testing.T) {
	t.Parallel()

	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))

	_, err := Reviews{Root: filepath.Join(blocker, "checkouts")}.Folder(Review{})
	require.Error(t, err, "a root below a file cannot be made")

	open := filepath.Join(t.TempDir(), "open")
	require.NoError(t, os.Mkdir(open, 0o700))
	require.NoError(t, exectest.ChmodFolder(open, 0o777))

	_, err = Reviews{Root: open}.Folder(Review{})
	require.ErrorContains(t, err, "can be written by another user")
}

func TestReviews_CheckoutStopsTheStepWhenTheFolderCannotBeMade(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	request := Review{Project: "p", Item: "i", NoEdits: true}

	_, done, err := reviewsIn(filepath.Join(blocker, "checkouts"), sourceFor(repo, free)).Checkout(t.Context(), request, repo)
	require.ErrorContains(t, err, "make the folder for the checkout of the review")
	assert.Nil(t, done)

	root := filepath.Join(t.TempDir(), "checkouts")
	require.NoError(t, os.Mkdir(root, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "p"), nil, 0o600), "a file where the folder of the project belongs")

	_, _, err = reviewsIn(root, sourceFor(repo, free)).Checkout(t.Context(), request, repo)
	require.ErrorContains(t, err, "make the folder for the checkout of the review")
	require.ErrorContains(t, err, "not a directory")
}

func TestReviews_CheckoutOfARepositoryWithNoCommitStopsTheStepAndLeavesNothing(t *testing.T) {
	t.Parallel()

	repo, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit(t, repo, "init", "-q", "-b", "main")

	root := filepath.Join(t.TempDir(), "checkouts")
	request := Review{Project: "p", Item: "i", NoEdits: true}

	_, done, err := reviewsIn(root, sourceFor(repo, free)).Checkout(t.Context(), request, repo)

	require.ErrorContains(t, err, "make the checkout of the step: make the worktree for the gate")
	assert.Nil(t, done)
	assert.NoDirExists(t, filepath.Join(root, "p", "i", "step"))
}

func TestReviews_CheckoutThatCannotTakeTheWriteBitDiscardsTheCopyAndStopsTheStep(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	if os.Getuid() == 0 {
		t.Skip("root ignores file modes")
	}

	repo := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(repo, ".git"), 0o700))
	// The fake git makes the folder of the worktree and names a record, so the record is read. It then takes every right from the folder, so the change of its mode fails.
	gitDir := filepath.Join(t.TempDir(), "g")
	fakeGit(t, "#!/bin/sh\ncase \"$*\" in\n*\"worktree add\"*) for a; do w2=$w1; w1=$a; done; mkdir -p \"$w2\";;\n*rev-parse*) chmod 000 \"$PWD\"; echo '"+gitDir+"'; echo '"+gitDir+"';;\nesac\nexit 0\n")

	root := filepath.Join(t.TempDir(), "checkouts")
	request := Review{Project: "p", Item: "i", NoEdits: true}

	_, done, err := reviewsIn(root, plainSource()).Checkout(t.Context(), request, repo)

	require.ErrorContains(t, err, "make the checkout of the step")
	require.ErrorIs(t, err, fs.ErrPermission, "the step stops at the change of the mode, after the record was read")
	assert.Nil(t, done)
	assert.NoDirExists(t, filepath.Join(root, "p", "i", "step"), "a copy that fails leaves nothing in the folder of the step")
}

// gitText returns what git prints for args in dir.
func gitText(t *testing.T, dir string, args ...string) string {
	t.Helper()

	got, err := gitIn(t.Context(), gitexec.New(dir, 0), args...)
	require.NoError(t, err)

	return strings.TrimSpace(got)
}

func TestReviews_CheckoutAtACommitHoldsThatCommitAndLeavesTheFolderOfTheItem(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	first := gitText(t, repo, "rev-parse", "HEAD")
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "later")
	later := gitText(t, repo, "rev-parse", "HEAD")
	reviews := reviewsIn(filepath.Join(t.TempDir(), "checkouts"), sourceFor(repo, free))

	got, done, err := reviews.Checkout(t.Context(), Review{Project: "p", Item: "i", Call: "c", At: first, NoEdits: true, Sandboxed: true}, repo)
	require.NoError(t, err)

	defer done()

	assert.Equal(t, first, gitText(t, got, "rev-parse", "HEAD"))
	assert.Equal(t, later, gitText(t, repo, "rev-parse", "HEAD"))
}

func TestReviews_CheckoutAtACommitThatTheCloneLacksSaysToStartTheItemAgain(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	root := filepath.Join(t.TempDir(), "checkouts")

	_, _, err := reviewsIn(root, sourceFor(repo, free)).Checkout(t.Context(), Review{Project: "p", Item: "i", At: "c0ffee", NoEdits: true}, repo)

	require.ErrorContains(t, err, "the clone of item i does not hold the commit c0ffee that the step reads. Start the item again: beehest cancel i, then beehest run i")

	var missing *MissingCommitError
	require.ErrorAs(t, err, &missing)
	require.ErrorIs(t, err, missing.Err, "the error of git stays in the chain")
	assert.NoDirExists(t, root, "no checkout is left")
}

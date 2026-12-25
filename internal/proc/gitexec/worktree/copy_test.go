package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
)

var errHeld = errors.New("the lock is held")

// runGit runs git in dir and fails the test when git fails.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	all := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)
	out := gitexec.New(dir, 0).Run(t.Context(), all)
	require.Zero(t, out.ExitCode, "git %v: %s", args, out.Stderr)
}

// repoWithCommit makes a git repository with one commit in a new folder and returns the folder, with its links resolved.
func repoWithCommit(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "one")

	return dir
}

// insideName is the reader of names that the engine gives the copies: path is parent or lies below it.
func insideName(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// realName resolves the links of a path that exists and keeps any other path as written.
func realName(name string) string {
	if resolved, err := filepath.EvalSymlinks(name); err == nil {
		return resolved
	}

	return name
}

var testPaths = PathReader{RealPath: realName, Inside: insideName}

// free is a lock that nobody holds.
func free(_ context.Context, fn func() error) error { return fn() }

// sourceFor is the clone of a copy whose repository is dir, in the folder of the clones that holds dir, with the lock hold.
func sourceFor(dir string, hold UnderLock) Source {
	return Source{Hold: hold, Git: GitOf(func(string) bool { return true }, "p", gitexec.NewRepositories(filepath.Dir(dir), gitexectest.Guard())), Paths: testPaths}
}

// plainSource is a clone of a project with no repository, so git runs in the folder of each call: a fake git on the path decides what each call does.
func plainSource() Source {
	return Source{Hold: free, Git: ProjectGit{Plain: true, Clones: gitexec.NewRepositories("", gitexectest.Unconfined())}, Paths: testPaths}
}

// fakeGit puts a fake git first on PATH.
func fakeGit(t *testing.T, script string) {
	t.Helper()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), script))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))
}

// lockSpan is what one hold of a lock saw: the worktree records of the repository when the hold started and when it ended.
type lockSpan struct{ before, after int }

// recordingLock is a lock of the clone that records, for each hold, the count of worktree records of the repository dir before and after fn.
// A worktree command that runs outside every hold changes the count between two spans, and no span shows it.
func recordingLock(t *testing.T, dir string, spans *[]lockSpan) UnderLock {
	t.Helper()

	return func(_ context.Context, fn func() error) error {
		before := worktreeRecords(t, dir)
		err := fn()
		*spans = append(*spans, lockSpan{before: before, after: worktreeRecords(t, dir)})

		return err
	}
}

func worktreeRecords(t *testing.T, dir string) int {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(dir, ".git", "worktrees"))
	if os.IsNotExist(err) {
		return 0
	}

	require.NoError(t, err)

	return len(entries)
}

func TestDisposableTree_AFolderWithNoGitEntryIsTheWorkFolderItself(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	copied, release, err := DisposableTree(t.Context(), dir, t.TempDir(), plainSource())
	require.NoError(t, err)

	release()

	assert.Equal(t, dir, copied.WorkTree)
	assert.Empty(t, copied.GitDir)
}

func TestDisposableTree_AddsTheCopyOfTheGateWhileItHoldsTheLockOfTheClone(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)

	var spans []lockSpan

	copied, release, err := DisposableTree(t.Context(), dir, t.TempDir(), sourceFor(dir, recordingLock(t, dir, &spans)))
	require.NoError(t, err)

	defer release()

	assert.Contains(t, spans, lockSpan{before: 0, after: 1}, "the git worktree add of the copy ran outside the lock of the clone")
	assert.NotEqual(t, dir, copied.WorkTree)
	assert.DirExists(t, copied.WorkTree)
}

func TestDisposableTree_RemovesTheRecordOfTheCopyWhileItHoldsTheLockOfTheClone(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)

	var spans []lockSpan

	_, release, err := DisposableTree(t.Context(), dir, t.TempDir(), sourceFor(dir, recordingLock(t, dir, &spans)))
	require.NoError(t, err)

	spans = nil

	release()

	assert.Equal(t, []lockSpan{{before: 1, after: 0}}, spans, "the record of the copy went outside the lock of the clone")
}

func TestDisposableTree_ALockThatFailsMakesNoCopy(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	tmp := t.TempDir()

	_, release, err := DisposableTree(t.Context(), dir, tmp, sourceFor(dir, func(context.Context, func() error) error { return errHeld }))

	require.ErrorIs(t, err, errHeld)
	assert.Nil(t, release)
	assert.NoDirExists(t, filepath.Join(tmp, "work"))
}

func TestDisposableTree_ARepositoryWithNoCommitMakesNoCopyAndNamesGit(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit(t, dir, "init", "-q", "-b", "main")

	_, release, err := DisposableTree(t.Context(), dir, t.TempDir(), sourceFor(dir, free))

	require.ErrorContains(t, err, "make the worktree for the gate")
	assert.Nil(t, release)
}

func TestDisposableTree_AGitThatCannotNameTheRecordOfTheCopyStopsTheGate(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o700))
	// The fake git makes the folder of the worktree, because git runs the next call in it.
	fakeGit(t, "#!/bin/sh\ncase \"$*\" in\n*\"worktree add\"*) for a; do w2=$w1; w1=$a; done; mkdir -p \"$w2\";;\n*rev-parse*) echo 'fatal: no record' >&2; exit 1;;\nesac\nexit 0\n")

	_, release, err := DisposableTree(t.Context(), dir, t.TempDir(), plainSource())

	require.ErrorContains(t, err, "find the git record of the worktree for the gate")
	require.ErrorContains(t, err, "fatal: no record")
	assert.Nil(t, release)
}

func TestDiscard_ForgetsTheRecordOfTheCopyWhileItHoldsTheLockOfTheClone(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	tmp := t.TempDir()

	var spans []lockSpan

	_, _, err := DisposableTree(t.Context(), dir, tmp, sourceFor(dir, recordingLock(t, dir, &spans)))
	require.NoError(t, err)

	spans = nil

	assert.Empty(t, Discard(t.Context(), tmp, dir, sourceFor(dir, recordingLock(t, dir, &spans))))
	assert.Equal(t, []lockSpan{{before: 1, after: 0}}, spans, "the git worktree remove of the discard ran outside the lock of the clone")
	assert.NoDirExists(t, tmp)
}

func TestDiscard_AFolderWithNoGitEntryTakesNoLockAndAFolderThatStaysIsNamed(t *testing.T) { //nolint:paralleltest // the test changes the mode of a folder
	if os.Getuid() == 0 {
		t.Skip("root ignores file modes")
	}

	parent := t.TempDir()
	tmp := filepath.Join(parent, "copy")
	require.NoError(t, os.Mkdir(tmp, 0o700))
	require.NoError(t, exectest.ChmodFolder(parent, 0o500))
	t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(parent, 0o700)) })

	held := false
	source := plainSource()
	source.Hold = func(context.Context, func() error) error {
		held = true

		return nil
	}

	note := Discard(t.Context(), tmp, t.TempDir(), source)

	assert.Contains(t, note, "the copy of the gate stays at "+tmp)
	assert.False(t, held, "a folder with no repository has no record to forget")
}

func TestForgetCopies_RemovesTheRecordOfACopyWhoseFolderIsGoneAndKeepsAnyOtherRecord(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	root := t.TempDir()
	gone := filepath.Join(root, "gone")
	kept := filepath.Join(root, "kept")
	away := filepath.Join(t.TempDir(), "away")
	runGit(t, dir, "worktree", "add", "--detach", "--quiet", gone, "HEAD")
	runGit(t, dir, "worktree", "add", "--detach", "--quiet", kept, "HEAD")
	runGit(t, dir, "worktree", "add", "--detach", "--quiet", away, "HEAD")
	require.NoError(t, os.RemoveAll(gone))
	require.NoError(t, os.RemoveAll(away))

	forgetCopies(t.Context(), gitexec.New(dir, 0), root, testPaths)

	list := gitexec.New(dir, 0).Run(t.Context(), []string{"worktree", "list", "--porcelain"})
	require.Zero(t, list.ExitCode, list.Stderr)
	assert.NotContains(t, list.Stdout, gone, "the record of the gate copy whose folder is gone is forgotten")
	assert.Contains(t, list.Stdout, kept, "a copy whose folder is there stays")
	assert.Contains(t, list.Stdout, away, "the record of an owner worktree outside the root stays")
}

func TestForgetCopies_AListThatFailsRemovesNoRecord(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	root := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	// The failed listing still prints the path of a gate copy that is gone. A listing that failed is not trusted, so no record goes.
	fakeGit(t, "#!/bin/sh\necho \"$*\" >> '"+calls+"'\necho 'worktree "+filepath.Join(root, "gone")+"'\necho 'fatal: not a git repository' >&2\nexit 128\n")

	forgetCopies(t.Context(), gitexec.New(t.TempDir(), 0), root, testPaths)

	text, err := os.ReadFile(calls) //nolint:gosec // a file of the test
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(text)), "\n")
	require.Len(t, lines, 1, "git ran the listing and nothing else")
	assert.Contains(t, lines[0], "worktree list --porcelain")
}

func TestIsRepository_IsTrueForAFolderWithAGitEntryOnly(t *testing.T) {
	t.Parallel()

	assert.True(t, isRepository(repoWithCommit(t)))
	assert.False(t, isRepository(t.TempDir()))
}

func TestEveryGitCallOfTheCopyRunsWithTheHooksOff(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := filepath.Join(t.TempDir(), "calls")
	fakeGit(t, "#!/bin/sh\necho \"$@\" >> "+log+"\nexit 0\n")

	repos := t.TempDir()
	dir := filepath.Join(repos, "p")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o700))

	_, err := gitIn(t.Context(), gitexec.NewRepositories(repos, gitexectest.Unconfined()).Runner(dir, 0), "status")
	require.NoError(t, err)

	data, err := os.ReadFile(log) //nolint:gosec // a file of the test
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	assert.True(t, strings.HasPrefix(lines[len(lines)-1], "-c "+model.GitHooksOff+" "), "git ran with %q", data)
}

func TestDisposableTree_ForgetsTheRecordOfACopyThatAnEarlierGateLeftBeforeItAddsItsOwn(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	root := t.TempDir()
	stale := filepath.Join(root, "gate-1", "work")
	runGit(t, dir, "worktree", "add", "--detach", "--quiet", stale, "HEAD")
	require.NoError(t, os.RemoveAll(filepath.Join(root, "gate-1")))
	require.Equal(t, 1, worktreeRecords(t, dir))

	_, release, err := DisposableTree(t.Context(), dir, filepath.Join(root, "gate-2"), sourceFor(dir, free))
	require.NoError(t, err)

	defer release()

	assert.Equal(t, 1, worktreeRecords(t, dir), "the record of the killed gate is gone and the record of this copy is the only one")
}

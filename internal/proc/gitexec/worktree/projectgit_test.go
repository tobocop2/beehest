package worktree_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// withRepository reports that every project has a repository. withNone reports that no project has one.
func withRepository(string) bool {
	return true
}

func withNone(string) bool {
	return false
}

// repoWithCommit makes a git repository with one commit in a new folder and returns the folder.
func repoWithCommit(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "one")

	return dir
}

func TestGitOf_AProjectWithARepositoryRunsGitOnlyWhereAClonePinsItAndAPlainProjectRunsGitAnywhere(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	found := gitexec.NewRepositories(t.TempDir(), gitexectest.Guard())

	pinned := worktree.GitOf(withRepository, "p", found).Runner(dir, 0).Run(t.Context(), []string{"rev-parse", "HEAD"})
	require.ErrorIs(t, pinned.SetupErr, gitexec.ErrUnknownRepository, "a project with a repository runs git only in a clone or its worktree")

	plain := worktree.GitOf(withNone, "p", found).Runner(dir, 0).Run(t.Context(), []string{"rev-parse", "HEAD"})
	require.Zero(t, plain.ExitCode, plain.Stderr)
	assert.NotEmpty(t, plain.Stdout)
}

func TestGitOf_AsksForTheNamedProject(t *testing.T) {
	t.Parallel()

	var asked string

	got := worktree.GitOf(func(name string) bool {
		asked = name

		return false
	}, "named", gitexec.NewRepositories(t.TempDir(), gitexectest.Guard()))

	assert.Equal(t, "named", asked)
	assert.True(t, got.Plain, "a project with no repository is plain")
	assert.False(t, worktree.GitOf(withRepository, "named", gitexec.NewRepositories(t.TempDir(), gitexectest.Guard())).Plain)
}

func TestProjectGit_CopyRecordOfAProjectWithARepositoryIsTheRecordOfItsClone(t *testing.T) {
	t.Parallel()

	repos := t.TempDir()
	clone := filepath.Join(repos, "p")
	require.NoError(t, os.MkdirAll(filepath.Join(clone, ".git"), 0o700))
	resolved, err := filepath.EvalSymlinks(clone)
	require.NoError(t, err)

	got, err := worktree.GitOf(withRepository, "p", gitexec.NewRepositories(repos, gitexectest.Guard())).CopyRecord(t.Context(), clone)

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(resolved, ".git"), got.GitDir)

	_, err = worktree.GitOf(withRepository, "p", gitexec.NewRepositories(repos, gitexectest.Guard())).CopyRecord(t.Context(), t.TempDir())
	require.ErrorIs(t, err, gitexec.ErrUnknownRepository, "a folder that no clone knows has no record")
}

func TestProjectGit_CopyRecordOfAPlainProjectNamesTheGitFolderAndTheCommonFolder(t *testing.T) {
	t.Parallel()

	dir := repoWithCommit(t)
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	got, err := worktree.GitOf(withNone, "p", gitexec.NewRepositories(t.TempDir(), gitexectest.Guard())).CopyRecord(t.Context(), dir)

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(resolved, ".git"), got.GitDir)
	assert.Equal(t, filepath.Join(resolved, ".git"), got.CommonDir)
}

func TestProjectGit_ACopyRecordThatGitCannotReadIsAnError(t *testing.T) {
	t.Parallel()

	_, err := worktree.GitOf(withNone, "p", gitexec.NewRepositories(t.TempDir(), gitexectest.Guard())).CopyRecord(t.Context(), t.TempDir())

	require.ErrorContains(t, err, "git rev-parse in")
}

func TestProjectGit_ACopyRecordOfOneLineIsAnError(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), "#!/bin/sh\necho /one/line\n"))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	_, err := worktree.GitOf(withNone, "p", gitexec.NewRepositories(t.TempDir(), gitexectest.Unconfined())).CopyRecord(t.Context(), t.TempDir())

	require.ErrorContains(t, err, "not a git dir and a common dir")
}

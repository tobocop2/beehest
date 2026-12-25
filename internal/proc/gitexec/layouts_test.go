package gitexec_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// projectFolders holds one folder of a project with no clone for each kind, and a repository that some of them use.
type projectFolders struct {
	root string
	main string
	// away is a folder that the sandbox does not let git read.
	away string
}

func newProjectFolders(t *testing.T) projectFolders {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	f := projectFolders{root: root, main: filepath.Join(root, "main"), away: filepath.Join(root, "away")}
	require.NoError(t, os.Mkdir(f.away, 0o700))
	plainGit(t, root, "init", "-q", "-b", "main", f.main)
	require.NoError(t, os.Mkdir(filepath.Join(f.main, "sub"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.main, "sub", "a.txt"), []byte("one\n"), 0o600))
	plainGit(t, f.main, "add", ".")
	plainGit(t, f.main, "commit", "-q", "-m", "first")

	return f
}

// clone clones the repository to a new folder with the options and returns the folder.
func (f projectFolders) clone(t *testing.T, name string, options ...string) string {
	t.Helper()

	dir := filepath.Join(f.root, name)
	plainGit(t, f.root, append(append([]string{"clone", "-q"}, options...), f.main, dir)...)

	return dir
}

// relative makes a linked worktree whose .git file and record name each other with relative paths. Git makes one since version 2.48.
func (f projectFolders) relative(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(f.root, "relative")
	plainGit(t, f.main, "worktree", "add", "-q", "--detach", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: ../main/.git/worktrees/relative\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.main, ".git", "worktrees", "relative", "gitdir"), []byte("../../../../relative/.git\n"), 0o600))

	return dir
}

func (f projectFolders) set(t *testing.T, dir, key, value string) string {
	t.Helper()
	plainGit(t, dir, "config", key, value)

	return dir
}

func TestEngineGit_EachKindOfProjectFolderWithNoClone(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	kinds := []struct {
		name string
		make func(t *testing.T, f projectFolders) string
		// refused is the setting that the refusal names, or "" for a folder in which git runs.
		refused string
	}{
		{"a repository", func(t *testing.T, f projectFolders) string { t.Helper(); return f.clone(t, "own") }, ""},
		{"a link to a folder", func(t *testing.T, f projectFolders) string {
			t.Helper()
			link := filepath.Join(f.root, "link")
			require.NoError(t, os.Symlink(f.clone(t, "target"), link))

			return link
		}, ""},
		{"a linked worktree", func(t *testing.T, f projectFolders) string {
			t.Helper()
			plainGit(t, f.main, "worktree", "add", "-q", "--detach", filepath.Join(f.root, "linked"))

			return filepath.Join(f.root, "linked")
		}, ""},
		{"a linked worktree with relative paths", func(t *testing.T, f projectFolders) string { t.Helper(); return f.relative(t) }, ""},
		{"a separate git folder", func(t *testing.T, f projectFolders) string {
			t.Helper()
			return f.clone(t, "separate", "--separate-git-dir", filepath.Join(f.root, "separate.git"))
		}, ""},
		{"a submodule", func(t *testing.T, f projectFolders) string {
			t.Helper()
			super := f.clone(t, "super")
			plainGit(t, super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", f.main, "module")

			return filepath.Join(super, "module")
		}, ""},
		{"a subfolder of a repository", func(t *testing.T, f projectFolders) string {
			t.Helper()
			return filepath.Join(f.clone(t, "whole"), "sub")
		}, ""},
		{"the objects of another repository", func(t *testing.T, f projectFolders) string { t.Helper(); return f.clone(t, "shared", "--shared") }, "objects/info/alternates"},
		{"an include of a file in another folder", func(t *testing.T, f projectFolders) string {
			t.Helper()
			more := filepath.Join(f.away, "more")
			require.NoError(t, os.WriteFile(more, []byte("[user]\n\tname = more\n"), 0o600))

			return f.set(t, f.clone(t, "include"), "include.path", more)
		}, "include.path"},
		{"an include of a file in the repository", func(t *testing.T, f projectFolders) string {
			t.Helper()
			dir := f.clone(t, "near")
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "more"), []byte("[user]\n\tname = more\n"), 0o600))

			return f.set(t, dir, "include.path", "more")
		}, ""},
		{"a filter program in another folder", func(t *testing.T, f projectFolders) string {
			t.Helper()
			program := filepath.Join(f.away, "filter")
			require.NoError(t, exectest.Write(program, "#!/bin/sh\nexec cat\n"))

			return f.set(t, f.clone(t, "filter"), "filter.x.clean", program+" %f")
		}, "filter.x.clean"},
		{"a filter program of the system", func(t *testing.T, f projectFolders) string {
			t.Helper()
			return f.set(t, f.clone(t, "cat"), "filter.x.clean", "cat")
		}, ""},
	}

	for _, kind := range kinds { //nolint:paralleltest // t.Setenv changes the git config of the process
		works := func(t *testing.T, guard gitexec.Guard, refused string) {
			t.Helper()

			f := newProjectFolders(t)
			dir := kind.make(t, f)
			run := gitexec.NewRepositories(filepath.Join(f.root, "none"), guard).Folder("p", dir, callLimit)
			copied := filepath.Join(f.root, "copy")

			for _, args := range [][]string{{"status", "--porcelain"}, {"worktree", "add", "-q", "--detach", copied, "HEAD"}, engineCommit()} {
				out := run.Run(t.Context(), args)
				if refused == "" {
					require.Zero(t, out.ExitCode, "%v: %s", args, out.Stderr)

					continue
				}

				require.Error(t, out.SetupErr, "%v", args)

				for _, words := range []string{refused, "the sandbox", "a source", `sandbox = "off"`} {
					require.ErrorContains(t, out.SetupErr, words)
				}
			}

			if refused == "" {
				assert.FileExists(t, filepath.Join(copied, "sub", "a.txt"))
				assert.Equal(t, "engine", plainGit(t, dir, "log", "-1", "--format=%s"))
			}
		}

		t.Run(kind.name, func(t *testing.T) {
			underEach(t, func(t *testing.T, guard gitexec.Guard) {
				t.Helper()
				works(t, guard, kind.refused)
			})
		})
		t.Run(kind.name+" with the sandbox off", func(t *testing.T) {
			works(t, gitexec.NewGuard(func(context.Context) (gitreads.Tools, error) {
				return gitreads.Tools{}, sandbox.ErrUnavailable
			}, func(project string) bool { return project == "p" }, &gitexec.Folders{}), "")
		})
	}
}

func TestEngineGit_AProjectWithItsSandboxOffRunsPlainGitInItsFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	f := newProjectFolders(t)
	guard := gitexec.NewGuard(func(context.Context) (gitreads.Tools, error) {
		assert.Fail(t, "no enforcer is looked up")

		return gitreads.Tools{}, nil
	}, func(string) bool { return true }, &gitexec.Folders{})

	out := gitexec.NewRepositories(filepath.Join(f.root, "none"), guard).Folder("p", f.clone(t, "shared", "--shared"), callLimit).Run(t.Context(), engineCommit())
	assert.Zero(t, out.ExitCode, out.Stderr)
}

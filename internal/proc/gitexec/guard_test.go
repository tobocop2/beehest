package gitexec_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// callLimit bounds each git call of these tests.
const callLimit = 20 * time.Second

// underEach runs test once for each enforcer that this machine has, with a guard over it. At least one must run.
func underEach(t *testing.T, test func(t *testing.T, guard gitexec.Guard)) {
	t.Helper()

	git, err := gitreads.MachineTools().Git(t.Context(), config.ProcessEnv()["PATH"])
	require.NoError(t, err)

	ran := 0

	for _, enforcer := range []sandbox.Enforcer{landlock.New(), seatbelt.New(), bubblewrap.New(config.ProcessEnv()["PATH"])} {
		if enforcer.Check() != nil {
			continue
		}

		ran++

		t.Run(enforcer.Name(), func(t *testing.T) {
			test(t, gitexec.NewGuard(func(context.Context) (gitreads.Tools, error) {
				return gitreads.Tools{Enforcer: enforcer, Git: git}, nil
			}, func(string) bool { return false }, &gitexec.Folders{}))
		})
	}

	require.Positive(t, ran, "no enforcer runs on this machine")
}

// engineCommit is a commit of the engine.
func engineCommit() []string {
	return []string{"-c", "user.name=engine", "-c", "user.email=engine@example.test", "commit", "-q", "--allow-empty", "-m", "engine"}
}

func readText(t *testing.T, path string) string {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // a file of the test
	require.NoError(t, err)

	return string(text)
}

func TestEngineGit_WritesOnlyInsideTheClone(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	underEach(t, func(t *testing.T, guard gitexec.Guard) {
		t.Helper()

		for _, name := range []string{"COMMIT_EDITMSG", "logs/HEAD", "logs/refs/heads/main", "worktrees/item/COMMIT_EDITMSG", "worktrees/item/logs/HEAD"} {
			t.Run(name, func(t *testing.T) {
				l := newEngineLayout(t)
				kept := filepath.Join(l.root, "kept")
				require.NoError(t, os.WriteFile(kept, []byte("kept"), 0o600))

				path := filepath.Join(l.clone, ".git", name)
				require.NoError(t, os.RemoveAll(path))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.Symlink(kept, path))

				for _, dir := range []string{l.clone, l.tree} {
					gitexec.NewRepositories(l.repos, guard).Runner(dir, callLimit).Run(t.Context(), engineCommit())
				}

				assert.Equal(t, "kept", readText(t, kept))
			})
		}
	})
}

func TestEngineGit_WritesOnlyInsideTheCloneWhileAStepRuns(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	underEach(t, func(t *testing.T, guard gitexec.Guard) {
		t.Helper()

		l := newEngineLayout(t)
		kept, path := filepath.Join(l.root, "kept"), filepath.Join(l.clone, ".git", "COMMIT_EDITMSG")
		require.NoError(t, os.WriteFile(kept, []byte("kept"), 0o600))

		stop := make(chan struct{})

		var swaps sync.WaitGroup

		swaps.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = os.Remove(path)        // git can hold or remove the file
					_ = os.Symlink(kept, path) //nolint:errcheck // the same

					time.Sleep(time.Millisecond)
				}
			}
		})

		run := gitexec.NewRepositories(l.repos, guard).Runner(l.clone, callLimit)
		for range 40 {
			run.Run(t.Context(), engineCommit())
			assert.Equal(t, "kept", readText(t, kept))
		}

		close(stop)
		swaps.Wait()
	})
}

func TestEngineGit_ANamedPipeInTheGitFolderEndsTheCallAtItsLimit(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)
	path := filepath.Join(l.clone, ".git", "info", "exclude")
	require.NoError(t, os.RemoveAll(path))
	require.NoError(t, mkfifo(path))

	began := time.Now()
	out := gitexec.NewRepositories(l.repos, gitexectest.Guard()).Runner(l.clone, 2*time.Second).Run(t.Context(), []string{"status"})

	assert.NotZero(t, out.ExitCode)
	assert.Less(t, time.Since(began), callLimit)
}

// noTools is a lookup that finds no enforcer.
func noTools(context.Context) (gitreads.Tools, error) {
	return gitreads.Tools{}, sandbox.ErrUnavailable
}

func TestEngineGit_NoEnforcerAndSandboxOnRefuses(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)

	for name, dir := range map[string]string{"clone": l.clone, "worktree": l.tree} {
		var asked string

		guard := gitexec.NewGuard(noTools, func(project string) bool {
			asked = project

			return false
		}, &gitexec.Folders{})
		out := gitexec.NewRepositories(l.repos, guard).Runner(dir, 0).Run(t.Context(), []string{"status"})

		require.ErrorIs(t, out.SetupErr, sandbox.ErrUnavailable, name)
		assert.NotZero(t, out.ExitCode, name)
		assert.Contains(t, out.Stderr, `sandbox = "off"`, name)
		assert.Equal(t, "p", asked, name)
	}

	out := gitexec.NewRepositories(l.repos, gitexec.Guard{}).Runner(l.clone, 0).Run(t.Context(), []string{"status"})
	assert.Error(t, out.SetupErr, "a guard that nothing built refuses too")
}

func TestEngineGit_NoEnforcerAndSandboxOffRunsGit(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)
	guard := gitexec.NewGuard(noTools, func(project string) bool { return project == "p" }, &gitexec.Folders{})

	out := gitexec.NewRepositories(l.repos, guard).Runner(l.tree, 0).Run(t.Context(), []string{"status", "--porcelain"})
	require.Zero(t, out.ExitCode, out.Stderr)
	assert.Contains(t, out.Stdout, "a.txt")
}

func TestEngineGit_AGitThatIsAScriptIsConfinedToo(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)
	real, err := gitreads.MachineTools().Git(t.Context(), config.ProcessEnv()["PATH"])
	require.NoError(t, err)

	folder := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(folder, "git"), "#!/bin/sh\nexec '"+real.Binary+"' \"$@\"\n"))

	kept, path := filepath.Join(l.root, "kept"), filepath.Join(l.clone, ".git", "COMMIT_EDITMSG")
	require.NoError(t, os.WriteFile(kept, []byte("kept"), 0o600))
	_ = os.Remove(path) // the clone has no message yet
	require.NoError(t, os.Symlink(kept, path))

	guard := gitexec.NewGuard(gitreads.EngineTools(folder+":"+config.ProcessEnv()["PATH"]), func(string) bool { return false }, &gitexec.Folders{})
	run := gitexec.NewRepositories(l.repos, guard).Runner(l.clone, callLimit)

	out := run.Run(t.Context(), []string{"status"})
	require.Zero(t, out.ExitCode, out.Stderr)
	run.Run(t.Context(), engineCommit())
	assert.Equal(t, "kept", readText(t, kept))
}

func TestGitFolder_NamesTheRepositoryOfALinkedWorktreeOnly(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)
	assert.Empty(t, gitexec.GitFolder(l.clone), "the git folder of a repository is in it")
	assert.Equal(t, filepath.Join(l.clone, ".git"), gitexec.GitFolder(l.tree), "a linked worktree uses the folder of its repository")
	assert.Empty(t, gitexec.GitFolder(l.repos), "a folder with no git")
	assert.Empty(t, gitexec.GitFolder(filepath.Join(l.root, "none", "none")), "a folder that is missing")

	other := filepath.Join(l.root, "worktrees", "other")
	require.NoError(t, os.MkdirAll(other, 0o700))

	link := filepath.Join(other, ".git")
	for name, record := range map[string]string{
		"a record that names another folder": filepath.Join(l.clone, ".git", "worktrees", "item"),
		"the folder itself as its record":    other,
		"a relative record":                  "../item",
	} {
		require.NoError(t, os.WriteFile(link, []byte("gitdir: "+record+"\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(other, "gitdir"), []byte(link+"\n"), 0o600))
		assert.Empty(t, gitexec.GitFolder(other), name)
	}
}

func TestEngineGit_ALinkedProjectFolderWritesTheGitFolderThatTheRunKept(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	underEach(t, func(t *testing.T, guard gitexec.Guard) {
		t.Helper()

		l := newEngineLayout(t)
		run := gitexec.NewRepositories(filepath.Join(l.root, "none"), guard).Folder("p", l.tree, callLimit)
		add := func(name string) int {
			return run.Run(t.Context(), []string{"worktree", "add", "-q", "--detach", filepath.Join(l.root, name), "HEAD"}).ExitCode
		}

		assert.Zero(t, add("first"), "a folder that no run kept is read at the first call")
		assert.FileExists(t, filepath.Join(l.root, "first", "a.txt"))

		guard.KeepGitFolder(l.tree, "")
		assert.NotZero(t, add("second"), "the folder that the run kept decides, and not the file")
		assert.NoDirExists(t, filepath.Join(l.root, "second"))

		guard.KeepGitFolder(l.tree, filepath.Join(l.clone, ".git"))
		assert.Zero(t, add("third"))
	})
}

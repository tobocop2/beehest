package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// plantedFsmonitor writes a global git config that names a core.fsmonitor command, in the HOME and XDG_CONFIG_HOME of the test, and returns the file that
// the command appends one line to at each run.
func plantedFsmonitor(t *testing.T) string {
	t.Helper()

	home := evaluated(t, t.TempDir())
	ran := filepath.Join(evaluated(t, t.TempDir()), "ran")
	command := filepath.Join(home, "fsmonitor")
	require.NoError(t, exectest.Write(command, "#!/bin/sh\necho run >> "+ran+"\n"))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\tfsmonitor = "+command+"\n"), 0o600))

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	require.NoError(t, os.Unsetenv("GIT_CONFIG_GLOBAL"))

	return ran
}

func monitorRuns(t *testing.T, ran string) int {
	t.Helper()

	data, err := os.ReadFile(ran) //nolint:gosec // a file of the test
	if os.IsNotExist(err) {
		return 0
	}

	require.NoError(t, err)

	return strings.Count(string(data), "run")
}

// TestEngineGit_ACommitIsUnsignedAndRunsNoSigningProgramOfTheUserGlobalConfig pins the unsigned commits of the engine: a gpg.program that an agent writes into
// the global config must not run, so the commit.gpgsign of the owner does not apply to a commit in an item worktree.
func TestEngineGit_ACommitIsUnsignedAndRunsNoSigningProgramOfTheUserGlobalConfig(t *testing.T) {
	remote := filepath.Join(evaluated(t, t.TempDir()), "remote.git")
	runGit(t, repoWithCommit(t), "clone", "-q", "--bare", ".", remote)

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p", Source: remote, BaseBranch: "main", Forge: forgegithub.Name}}}
	trees := newWorktrees(projects, flow.Options{StateDir: evaluated(t, t.TempDir())}, nil, nil, gitexectest.Guard())

	home := evaluated(t, t.TempDir())
	ran := filepath.Join(evaluated(t, t.TempDir()), "signed")
	signer := filepath.Join(home, "signer")
	require.NoError(t, exectest.Write(signer, "#!/bin/sh\necho run >> "+ran+"\nexit 1\n"))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = "+signer+"\n"), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	require.NoError(t, os.Unsetenv("GIT_CONFIG_GLOBAL"))

	tree, err := lanesOf(trees).Ensure(t.Context(), "p", pushItem, "", "")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(tree, "new.txt"), []byte("x\n"), 0o600))

	plain := exec.CommandContext(t.Context(), "git", "-C", tree, "-c", "user.name=e", "-c", "user.email=e@example.com", "commit", "--allow-empty", "-q", "-m", "x") //nolint:gosec // a test runs git on its own temporary folder
	require.Error(t, plain.Run(), "control: a plain commit asks the planted signer to sign, and the signer fails")
	require.Equal(t, 1, monitorRuns(t, ran), "control: a plain commit runs the planted signer")

	git := clonesOf(trees).Git(tree)
	require.Zero(t, git.Run(t.Context(), []string{"add", "new.txt"}).ExitCode)
	out := git.Run(t.Context(), []string{"-c", "user.name=e", "-c", "user.email=e@example.com", "commit", "-q", "-m", "x"})

	assert.Zero(t, out.ExitCode, out.Stderr)
	assert.Equal(t, 1, monitorRuns(t, ran), "the engine commit ran the signing program of the user config")
	assert.NotContains(t, git.Run(t.Context(), []string{"cat-file", "-p", "HEAD"}).Stdout, "gpgsig", "the engine commit is unsigned")
}

func TestEngineGit_NoCallOnAnItemWorktreeRunsTheFsmonitorOfTheUserGlobalConfig(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	remote := filepath.Join(evaluated(t, t.TempDir()), "remote.git")
	runGit(t, repoWithCommit(t), "clone", "-q", "--bare", ".", remote)

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p", Source: remote, BaseBranch: "main", Forge: forgegithub.Name}}}
	trees := newWorktrees(projects, flow.Options{StateDir: evaluated(t, t.TempDir())}, nil, nil, gitexectest.Guard())
	built := func(model.Project) (forge.Forge, error) { return fileForge{dir: t.TempDir()}, nil }
	pushes := pushing(pulls{projects: projects, forge: built, trees: trees})
	runs := program.Programs{Local: program.LocalRunner(repositoryOf(projects), gitexec.NewRepositories(trees.repos, gitexectest.Guard()), nil)}

	ran := plantedFsmonitor(t)

	control := filepath.Join(evaluated(t, t.TempDir()), "control")
	runGit(t, remote, "worktree", "add", "-q", "--detach", control, "main")
	runGit(t, control, "status", "--porcelain")
	require.Positive(t, monitorRuns(t, ran), "control: a plain git status in a worktree runs the planted command")

	var tree, head string

	steps := []struct {
		name string
		do   func()
	}{
		{"create the worktree", func() {
			var err error

			tree, err = lanesOf(trees).Ensure(t.Context(), "p", pushItem, "", "")
			require.NoError(t, err)
		}},
		{"read the status", func() {
			_, err := runs.Git(t.Context(), "p", tree, time.Minute, "git status", "status", "--porcelain")
			require.NoError(t, err)
		}},
		{"commit", func() {
			require.NoError(t, os.WriteFile(filepath.Join(tree, "new.txt"), []byte("x\n"), 0o600))
			git := clonesOf(trees).Git(tree)
			require.Zero(t, git.Run(t.Context(), []string{"add", "new.txt"}).ExitCode)
			out := git.Run(t.Context(), []string{"-c", "user.name=e", "-c", "user.email=e@example.com", "commit", "-q", "-m", "x"})
			require.Zero(t, out.ExitCode, out.Stderr)
			head = strings.TrimSpace(git.Run(t.Context(), []string{"rev-parse", "HEAD"}).Stdout)
		}},
		{"push to the remote", func() {
			require.NoError(t, pushes.Push(t.Context(), "p", pushItem, pushItem, head, ""))
		}},
		{"move the worktree", func() {
			require.NoError(t, lanesOf(trees).Reuse(t.Context(), "p", worktree.LaneOf(filepath.Join(trees.repos, "p"), pushItem), tree, pushItem, "HEAD", "HEAD"))
			require.NoError(t, lanesOf(trees).Place(t.Context(), "p", pushItem, head, pushItem))
			kept, err := lanesOf(trees).Kept(t.Context(), "p", pushItem)
			require.NoError(t, err)
			require.Empty(t, kept, "the commit that the move placed holds no work of the item")
		}},
		{"fetch the head by its id", func() {
			require.NoError(t, clonesOf(trees).FetchCommit(t.Context(), "p", remote, head), "the owner gate reads the head into the clone before it adds a worktree")
		}},
		{"add and remove a detached worktree", func() {
			dir, err := detachedOf(trees).Detach(t.Context(), projects["p"], "copy", head)
			require.NoError(t, err)
			require.NoError(t, detachedOf(trees).Drop(t.Context(), "p", dir))
		}},
	}

	for _, step := range steps {
		before := monitorRuns(t, ran)

		step.do()

		assert.Equal(t, before, monitorRuns(t, ran), "%s: the planted fsmonitor command of the user config ran", step.name)
	}
}

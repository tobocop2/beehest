package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func TestReleaseDeps_TheWorktreesOfTheClientReadTheAddressThatTheForgeNames(t *testing.T) {
	t.Parallel()

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p", Repo: "owner/name", Forge: forgegithub.Name}}}
	deps := releaseDeps(config.Config{Projects: projects}, flow.Options{StateDir: t.TempDir()}, newAdapters(nil, nil, nil))

	engine, ok := deps.Trees.(engineTrees) // the client passes the worktrees of the engine
	require.True(t, ok)
	trees := engine.worktrees

	remote, err := worktree.CloneSource(trees.projects["p"].Project, trees.forge)

	require.NoError(t, err)
	assert.Equal(t, "https://github.com/owner/name.git", remote, "the release reads the branches at the clone address of the forge")
}

func TestReleaseDeps_TheClientKnowsTheBaseBranchOfAProject(t *testing.T) {
	t.Parallel()

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p", BaseBranch: "trunk"}}}
	deps := releaseDeps(config.Config{Projects: projects}, flow.Options{StateDir: t.TempDir()}, newAdapters(nil, nil, nil))

	require.NotNil(t, deps.BaseBranch)
	assert.Equal(t, "trunk", deps.BaseBranch("p"))
	assert.Empty(t, deps.BaseBranch("gone"), "a project that the config does not hold")
}

func TestReleaseDeps_TheClientPlacesAForkInTheWorktreesOfTheEngine(t *testing.T) {
	t.Parallel()

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p", Repo: "owner/name", Forge: forgegithub.Name}}}
	deps := releaseDeps(config.Config{Projects: projects}, flow.Options{StateDir: t.TempDir()}, newAdapters(nil, nil, nil))

	_, ok := deps.Place.(engineTrees)

	assert.True(t, ok)
}

func TestReleaseDeps_TheClientKnowsAProjectWithNoRepositoryAndFindsItsFolderWithoutGit(t *testing.T) {
	t.Parallel()

	state := t.TempDir()
	dir := filepath.Join(state, "trees", "p", "bb-1")
	require.NoError(t, os.MkdirAll(dir, 0o700))

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p"}}}
	deps := releaseDeps(config.Config{Projects: projects}, flow.Options{StateDir: state}, newAdapters(nil, nil, nil))

	require.NotNil(t, deps.Repository)
	assert.False(t, deps.Repository("p"))

	var path string

	require.NoError(t, deps.Trees.WithTree(t.Context(), "p", "bb-1", func(dir string) { path = dir }))
	assert.Equal(t, dir, path)
}

func TestReleaseDeps_AProjectFolderThatIsALinkedWorktreeWritesTheGitFolderThatTheRunHolds(t *testing.T) {
	t.Parallel()

	owner, state := repoWithCommit(t), evaluated(t, t.TempDir())
	dir := filepath.Join(state, "trees", "p", "bb-1")
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o700))
	runGit(t, owner, "worktree", "add", "-q", "--detach", dir)

	projects := map[string]config.Project{"p": {Project: model.Project{Name: "p", Sandbox: model.SandboxOn}}}

	// Each start of beehest has a table of its own, with no kept folder.
	started := func() (flow.ReleaseDeps, func() int) {
		deps := releaseDeps(config.Config{Projects: projects}, flow.Options{StateDir: state}, newAdapters(nil, nil, nil))

		engine, ok := deps.Trees.(engineTrees)
		require.True(t, ok)

		git := gitexec.NewRepositories(engine.repos, engine.guard).Folder("p", dir, proc.DefaultTimeout)

		return deps, func() int {
			return git.Run(t.Context(), []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "engine"}).ExitCode
		}
	}

	deps, commit := started()
	held := deps.GitFolders.GitFolder("p", "bb-1")
	assert.Equal(t, filepath.Join(owner, ".git"), held)

	deps.GitFolders.KeepGitFolder("p", "bb-1", held)
	assert.Zero(t, commit(), "the run holds the git folder of the owner")

	_, commit = started()
	assert.Zero(t, commit(), "a run of an earlier build holds none, so the first call reads it")

	deps, commit = started()
	deps.GitFolders.KeepGitFolder("p", "bb-1", "")
	assert.NotZero(t, commit(), "the folder that the run holds decides")
}

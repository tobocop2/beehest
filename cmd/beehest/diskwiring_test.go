package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// lowDf puts a `df` first on the PATH that reports 1000 KiB free for any folder, so the real disk reader of each constructor finds a disk under every floor.
func lowDf(t *testing.T) {
	t.Helper()

	bin := t.TempDir()
	script := "#!/bin/sh\necho 'Filesystem 1024-blocks Used Available Capacity Mounted on'\necho '/dev/x 1000000 999000 1000 99% /'\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "df"), script))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+config.ProcessEnv()["PATH"])
}

func TestLaneStartWiring_NewAgentsRefusesAStepOnALowDisk(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH of the process
	lowDf(t)

	built := newAgents(config.Config{Projects: floorProjects()}, flow.Options{StateDir: t.TempDir()}, outerSystem, treeAt(t.TempDir()), newAdapters(nil, nil, nil), nil)

	assert.Contains(t, built.diskNote(t.Context(), "p"), "free-space floor")
}

func TestLaneStartWiring_NewWorktreesRefusesANewFolderOnALowDisk(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH of the process
	lowDf(t)

	trees := newWorktrees(floorProjects(), flow.Options{StateDir: t.TempDir()}, nil, nil, gitexectest.Guard())

	_, err := lanesOf(trees).Ensure(t.Context(), "plain", "1", "", "")

	require.ErrorIs(t, err, host.ErrDiskLow)
	assert.NoDirExists(t, filepath.Join(trees.root, "plain", "1"))
}

func TestLaneStartWiring_TheEngineRefusesEveryLocalStartOnALowDisk(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH of the process
	lowDf(t)

	deps := depsOn(config.Config{Projects: floorProjects()}, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	runs, ok := deps.Commands.(engineCommands)
	require.True(t, ok, "the engine builds programs")
	require.ErrorIs(t, runs.run.CheckDisk(t.Context(), "p"), host.ErrDiskLow)

	stated, ok := deps.Gate.(gateWithState)
	require.True(t, ok, "the engine builds a project gate")
	gates := stated.projectGate
	require.ErrorIs(t, gates.programs.CheckDisk(t.Context(), "p"), host.ErrDiskLow)

	built, ok := deps.Agents.(agents)
	require.True(t, ok, "the engine builds agents")
	assert.Contains(t, built.diskNote(t.Context(), "p"), "free-space floor")

	engine, ok := deps.Trees.(engineTrees)
	require.True(t, ok, "the engine builds worktrees")
	trees := engine.worktrees
	require.ErrorIs(t, trees.disk.check(t.Context(), "p"), host.ErrDiskLow)
}

func TestLaneStartWiring_TheOwnerGateRefusesItsCloneAndItsWorktreeOnALowDisk(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH of the process
	lowDf(t)

	table := newAdapters(nil, stateFolder(t.TempDir()), nil)
	table.forges = map[model.ForgeName]forgeAdapter{forgegithub.Name: {build: ownForgeBuild}}

	own, err := ownGateOf(config.Config{Projects: floorProjects()}, flow.Options{StateDir: t.TempDir()}, table, "p")
	require.NoError(t, err)

	require.ErrorIs(t, own.gate.programs.CheckDisk(t.Context(), "p"), host.ErrDiskLow)

	_, err = own.reads.Tip(t.Context(), "main")
	require.ErrorIs(t, err, host.ErrDiskLow)

	_, err = detachedOf(own.trees).Detach(t.Context(), own.project, "own-1", "abc")
	require.ErrorIs(t, err, host.ErrDiskLow)
}

func ownForgeBuild(model.Project) (forge.Forge, error) {
	return ownForge{pull: model.PullRequest{}, posted: &[]model.CommitStatus{}}, nil
}

func TestLaneStart_TheOwnerGateDoesNotCloneUnderTheFloor(t *testing.T) {
	t.Parallel()

	trees := worktrees{root: t.TempDir(), repos: t.TempDir(), disk: lowDisk(t)}
	own := ownGate{project: floorProjects()["p"], trees: trees, reads: worktree.OwnReads{Project: floorProjects()["p"], Clones: clonesOf(trees), Disk: trees.disk.check}}

	_, err := own.reads.Tip(t.Context(), "main")

	require.ErrorIs(t, err, host.ErrDiskLow)
	assert.Contains(t, err.Error(), "free-space floor")
	assert.Empty(t, mustRead(t, own.trees.repos), "no clone was made")
}

func TestLaneStart_TheOwnerGateDoesNotAddAWorktreeUnderTheFloor(t *testing.T) {
	t.Parallel()

	trees := worktrees{root: t.TempDir(), repos: t.TempDir(), disk: lowDisk(t)}

	dir, err := detachedOf(trees).Detach(t.Context(), floorProjects()["p"], "own-1", "abc")

	require.ErrorIs(t, err, host.ErrDiskLow)
	assert.NoDirExists(t, dir)
	assert.Empty(t, mustRead(t, trees.repos), "no clone was made")
}

func TestLaneStart_AForkDoesNotPlaceANewWorktreeUnderTheFloor(t *testing.T) {
	t.Parallel()

	trees, git := gitFixture(t, lowDisk(t))

	err := lanesOf(trees).Place(t.Context(), "p", "bb-1", "abc", "bb-1")

	require.ErrorIs(t, err, host.ErrDiskLow)
	assert.NoDirExists(t, filepath.Join(trees.root, "p", "bb-1"))

	for _, call := range git.calls {
		assert.NotContains(t, call, "worktree add", "git added no worktree")
	}
}

func TestLaneStart_AnUnsandboxedGateCommandDoesNotRunUnderTheFloor(t *testing.T) {
	t.Parallel()

	ran := filepath.Join(t.TempDir(), "ran")
	gate := projectGate{programs: program.Programs{Disk: lowDisk(t).check}}

	out, code := gate.shellFor("p")(t.Context(), t.TempDir(), "touch "+ran)

	assert.Equal(t, 1, code)
	assert.Contains(t, out, "free-space floor")
	assert.NoFileExists(t, ran, "the command did not start")
}

// mustRead lists the entries of a folder.
func mustRead(t *testing.T, folder string) []os.DirEntry {
	t.Helper()

	entries, err := os.ReadDir(folder)
	require.NoError(t, err)

	return entries
}

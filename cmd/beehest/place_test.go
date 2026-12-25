package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
)

const trackerItem = "12"

// workIn makes a commit in the worktree dir and returns its id.
func workIn(t *testing.T, dir, name string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	runGit(t, dir, "add", name)
	runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", name)

	return gitOut(t, dir, "rev-parse", "HEAD")
}

// chmodTest sets the mode of a folder that the test made.
func chmodTest(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()

	require.NoError(t, exectest.ChmodFolder(dir, mode))
}

func TestWorktrees_PlaceCutsAMissingRoundWorktreeDetachedAtTheHeadAndNeverAtTheTipOfTheBase(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t)
	dir, err := lanesOf(rig.trees).Ensure(t.Context(), "p", roundItem, "", "")
	require.NoError(t, err)

	head := workIn(t, dir, "one")
	workIn(t, dir, "two")
	runGit(t, rig.clone()+".lane."+filepath.Base(dir), "worktree", "remove", "--force", dir)
	commitOn(t, rig.origin, "integration/r1")

	require.NoError(t, lanesOf(rig.trees).Place(t.Context(), "p", roundItem, head, ""))

	assert.Equal(t, head, gitOut(t, dir, "rev-parse", "HEAD"))
	assert.Empty(t, gitOut(t, dir, "branch", "--show-current"), "the round worktree is detached")
}

func TestWorktrees_PlaceFindsNothingToPlaceInAProjectWithNoRepository(t *testing.T) {
	t.Parallel()

	projects := map[string]config.Project{"plain": {Project: model.Project{Name: "plain"}}}
	trees := newWorktrees(projects, flow.Options{StateDir: evaluated(t, t.TempDir())}, nil, nil, gitexectest.Guard())

	require.NoError(t, lanesOf(trees).Place(t.Context(), "plain", trackerItem, "abc", "12-r2"))
	assert.NoDirExists(t, filepath.Join(trees.root, "plain"), "no folder was made")
}

// pruneRefused is a git runner whose worktree prune exits with code 128.
type pruneRefused struct{ proc.Runner }

func (r pruneRefused) Run(ctx context.Context, args []string) model.CommandResult {
	if slices.Equal(args, []string{"worktree", "prune"}) {
		return model.CommandResult{ExitCode: 128, Stderr: "fatal: refused"}
	}

	return r.Runner.Run(ctx, args)
}

func TestWorktrees_PlaceRefusesAnUnknownProject(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t)

	require.ErrorIs(t, lanesOf(rig.trees).Place(t.Context(), "nope", trackerItem, "abc", "12-r2"), errUnknownProject)
}

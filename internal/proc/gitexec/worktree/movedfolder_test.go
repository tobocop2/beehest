package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// movesAway moves the folder of an item out of the trees, as the refusal says, and returns its new place.
func movesAway(t *testing.T, dir string) string {
	t.Helper()

	away := filepath.Join(t.TempDir(), "away")
	require.NoError(t, os.Rename(dir, away))

	return away
}

func TestLanes_AFolderOfTheSharedLayoutThatMovedAwayFreesTheItemAndKeepsItsFiles(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	r.cloned(t)

	old := filepath.Join(r.root, "p", "bb-2")
	git(t, r.clone, "worktree", "add", "-q", "-b", "bb-2", old, "origin/main")
	require.NoError(t, os.WriteFile(filepath.Join(old, "stray.txt"), []byte("x"), 0o600))

	_, err := r.lanes.Ensure(t.Context(), "p", "bb-2", "", "")
	require.ErrorIs(t, err, worktree.ErrSharedLayout)
	require.ErrorContains(t, err, "move the folder "+old+" of item bb-2 away, then run the item again")

	away := movesAway(t, old)

	got, err := r.lanes.Ensure(t.Context(), "p", "bb-2", "", "")
	require.NoError(t, err)
	assert.Equal(t, old, got)
	assert.Equal(t, out(t, r.remote, "rev-parse", "main"), out(t, got, "rev-parse", "HEAD"))
	assert.FileExists(t, filepath.Join(away, "stray.txt"))
}

func TestLanes_AWorktreeWithChangesThatMovedAwayFreesTheForkAndKeepsItsFiles(t *testing.T) {
	t.Parallel()

	r := newRoundLaneRig(t)
	dir := r.ensure(t, trackerItem)
	head := workIn(t, dir, "one")
	later := workIn(t, dir, "two")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))

	err := r.lanes.Place(t.Context(), "p", trackerItem, head, trackerItem+"-r2")
	require.ErrorIs(t, err, worktree.ErrKeptChanges)
	require.ErrorContains(t, err, "Move that folder away, then run the item again")

	away := movesAway(t, dir)

	require.NoError(t, r.lanes.Place(t.Context(), "p", trackerItem, head, trackerItem+"-r2"))
	assert.Equal(t, head, out(t, dir, "rev-parse", "HEAD"))
	assert.Empty(t, out(t, dir, "status", "--porcelain"))
	assert.FileExists(t, filepath.Join(away, "stray.txt"))
	assert.Equal(t, later, out(t, worktree.LaneOf(r.clone, trackerItem), "rev-parse", "refs/heads/"+trackerItem), "the branch keeps the later commit")
}

func TestLanes_ALockedRoundWorktreeThatMovedAwayFreesTheItemAndKeepsItsFiles(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(t *testing.T, dir string){
		"changes": func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "work.txt"), []byte("work"), 0o600))
		},
		"commits": func(t *testing.T, dir string) {
			t.Helper()
			workIn(t, dir, "work.txt")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newRoundLaneRig(t)
			dir := r.ensure(t, roundItem)
			start := out(t, dir, "rev-parse", "HEAD")
			change(t, dir)
			git(t, worktree.LaneOf(r.clone, roundItem), "worktree", "lock", dir)

			_, err := r.lanes.Ensure(t.Context(), "p", roundItem, "", "")
			require.ErrorIs(t, err, worktree.ErrKeptChanges)
			require.Regexp(t, "holds "+name+` that .*(run left|work\.txt\))\. Move that folder away, then run the item again\.`, err.Error())
			require.ErrorContains(t, err, "The moved folder keeps its files, but not its commits. Run no git in it, because git there changes the new worktree of the item")

			away := movesAway(t, dir)

			assert.Equal(t, dir, r.ensure(t, roundItem))
			assertCleanAt(t, dir, start)
			assert.FileExists(t, filepath.Join(away, "work.txt"))
		})
	}
}

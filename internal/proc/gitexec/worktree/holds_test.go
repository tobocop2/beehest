package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

const absentCommit = "1111111111111111111111111111111111111111"

func TestLanes_HoldsTellsWhetherTheNextRunOfTheItemStartsWithACommit(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	local := commit(t, dir, "work in the lane")
	require.NoError(t, os.RemoveAll(dir))

	merged := out(t, r.remote, "rev-parse", "main")
	other := r.advance(t, "other")
	git(t, r.remote, "checkout", "-q", "main")
	newer := commit(t, r.remote, "newer main")

	cases := map[string]struct {
		item, tip string
		want      bool
	}{
		"a_commit_of_the_base":                                         {item: "bb-1", tip: merged, want: true},
		"a_commit_of_the_branch_in_the_lane":                           {item: "bb-1", tip: local, want: true},
		"a_commit_that_only_the_remote_has":                            {item: "bb-1", tip: other},
		"a_newer_commit_of_the_base_that_the_branch_in_the_lane_lacks": {item: "bb-1", tip: newer},
		"a_newer_commit_of_the_base_for_an_item_with_no_branch":        {item: "bb-2", tip: newer, want: true},
		"a_commit_that_no_clone_has":                                   {item: "bb-1", tip: absentCommit},
		"an_item_with_no_lane_and_a_base_tip":                          {item: "bb-2", tip: merged, want: true},
		"an_item_with_no_lane_and_other_work":                          {item: "bb-2", tip: other},
	}

	// One after the other: the rig records the lock of the clone in a field, and takes no real lock.
	for name, tc := range cases {
		place, err := r.lanes.Holds(t.Context(), "p", tc.item, "", tc.tip)

		require.NoError(t, err, name)
		assert.Equal(t, tc.want, place.Held, name)
		assert.Equal(t, worktree.LaneOf(r.clone, tc.item), place.Lane, name)
		assert.Empty(t, place.Tree, "no worktree is left: "+name)
		assert.DirExists(t, place.Lane, "a command of a stop message runs in the lane: "+name)
	}
}

func TestLanes_HoldsNamesTheWorktreeThatHasTheBranch(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	place, err := r.lanes.Holds(t.Context(), "p", "bb-1", "", absentCommit)
	require.NoError(t, err)

	want, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	got, err := filepath.EvalSymlinks(place.Tree)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestLanes_HoldsOfARoundItemLooksAtItsBaseAlone(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)
	base := r.advance(t, "next")

	dir, err := r.lanes.Ensure(t.Context(), "p", "round/next", "", "")
	require.NoError(t, err)

	lane := worktree.LaneOf(r.clone, "round/next")
	local := commit(t, dir, "work of a round worktree")
	git(t, lane, "branch", model.ItemBranch("round/next"), local)

	place, err := r.lanes.Holds(t.Context(), "p", "round/next", "", local)
	require.NoError(t, err)
	assert.False(t, place.Held, "a round worktree is detached at its base, so the next run does not start with the branch")

	place, err = r.lanes.Holds(t.Context(), "p", "round/next", "", base)
	require.NoError(t, err)
	assert.True(t, place.Held)
}

func TestLanes_HoldsIsAnErrorWhenItCannotTell(t *testing.T) {
	t.Parallel()

	r := newLaneRig(t)

	place, err := r.lanes.Holds(t.Context(), "p", "bb-1", "absent", absentCommit)

	require.Error(t, err, "a base that the remote lacks cannot be read")
	assert.False(t, place.Held)

	require.NoError(t, os.WriteFile(worktree.LaneOf(r.clone, "bb-3"), nil, 0o600))

	place, err = r.lanes.Holds(t.Context(), "p", "bb-3", "", absentCommit)

	require.Error(t, err, "a lane that cannot be made is an error")
	assert.False(t, place.Held)

	r.clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoDisk }

	_, err = r.build().Holds(t.Context(), "p", "bb-1", "", absentCommit)

	require.ErrorIs(t, err, errNoDisk, "a project that cannot be read is an error")
}

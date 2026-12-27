package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// The answer of Holds agrees with the commit that the next worktree starts at, for each state of the branch on the remote.
func TestLanes_HoldsAgreesWithTheCommitThatTheNextWorktreeStartsWith(t *testing.T) {
	t.Parallel()

	const item = "bb-1"

	for name, tc := range map[string]struct {
		change func(t *testing.T, r *laneRig, dir string) string
		want   bool
	}{
		"the_worktree_was_removed": {want: true, change: func(t *testing.T, r *laneRig, dir string) string {
			t.Helper()
			tip := out(t, dir, "rev-parse", "HEAD")
			r.removeTree(t, item, dir)

			return tip
		}},
		"the_worktree_holds_files_that_are_not_committed": {want: true, change: func(t *testing.T, _ *laneRig, dir string) string {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "draft"), []byte("x"), 0o600))

			return out(t, dir, "rev-parse", "HEAD")
		}},
		"the_lane_is_gone": {change: func(t *testing.T, r *laneRig, dir string) string {
			t.Helper()
			tip := out(t, dir, "rev-parse", "HEAD")
			r.removeTree(t, item, dir)
			require.NoError(t, os.Rename(worktree.LaneOf(r.clone, item), filepath.Join(t.TempDir(), "gone")))

			return tip
		}},
		"the_branch_was_force_pushed": {change: func(t *testing.T, r *laneRig, dir string) string {
			t.Helper()
			r.removeTree(t, item, dir)
			git(t, r.remote, "checkout", "-q", "--detach", "main")
			tip := commit(t, r.remote, "another history")
			git(t, r.remote, "branch", "-f", item, tip)
			git(t, r.remote, "checkout", "-q", "main")

			return tip
		}},
		"the_branch_is_behind_the_base": {want: true, change: func(t *testing.T, r *laneRig, dir string) string {
			t.Helper()
			r.removeTree(t, item, dir)
			require.NoError(t, os.Rename(worktree.LaneOf(r.clone, item), filepath.Join(t.TempDir(), "gone")))
			tip := out(t, r.remote, "rev-parse", "main")
			commit(t, r.remote, "the base moved")

			return tip
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLaneRig(t)
			dir := r.ensure(t, item)
			workIn(t, dir, "one")
			git(t, r.remote, "fetch", "-q", dir, "HEAD:refs/heads/"+item)

			tip := tc.change(t, r, dir)
			held, err := r.lanes.Holds(t.Context(), "p", item, "", tip)
			require.NoError(t, err)
			assert.Equal(t, tc.want, held)

			next := r.ensure(t, item)
			starts := r.clones.Run(t.Context(), next, "merge-base", "--is-ancestor", tip, "HEAD") == nil
			assert.Equal(t, held, starts, "the next worktree starts with the commits exactly when Holds says so")
			t.Logf("CELL %s held=%v next-starts-with=%v", name, held, starts)
		})
	}
}

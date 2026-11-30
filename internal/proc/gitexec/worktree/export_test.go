package worktree

import (
	"context"

	"github.com/tobocop2/beehest/internal/config"
)

// LaneForTest runs the lane step of Clones.
func (c Clones) LaneForTest(ctx context.Context, project config.Project, clone, item string) (string, error) {
	return c.lane(ctx, project, clone, item)
}

// RefreshForTest runs the refresh step of Clones.
func (c Clones) RefreshForTest(ctx context.Context, project config.Project, clone, item, start, base string) (string, error) {
	return c.refresh(ctx, project, clone, item, start, base)
}

// HoldsForTest runs the holds check of Clones.
func (c Clones) HoldsForTest(ctx context.Context, project config.Project, clone, item, start string) error {
	return c.holds(ctx, project, clone, item, start)
}

// RefuseSharedLayoutForTest runs the shared layout check.
func RefuseSharedLayoutForTest(clone, dir, item string) error {
	return refuseSharedLayout(clone, dir, item)
}

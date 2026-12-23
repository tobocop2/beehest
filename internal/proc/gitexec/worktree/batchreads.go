package worktree

import (
	"context"
	"fmt"
	"time"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/proc"
)

// BatchReads is what merge reads: the worktree of an item, the tree of a commit in it, and the base tip on the forge.
type BatchReads struct {
	Git GitCall
	// Timeout is the time that one git call of merge may run.
	Timeout time.Duration
	Trees   ItemFolders
	// Fetch fetches every branch of the remote of a project, and the tags that git follows from them, into its clone.
	Fetch func(ctx context.Context, project string) error
}

// Folder returns the worktree of the item. An item with no worktree is an error: git with no folder runs in the folder of the beehest process,
// which is the checkout of the owner.
func (b BatchReads) Folder(ctx context.Context, project, item string) (string, error) {
	dir, err := b.Trees.Path(ctx, project, item)
	if err != nil {
		return "", fmt.Errorf("find the folder of item %s: %w", item, err)
	}

	if dir == "" {
		return "", fmt.Errorf("item %s of project %s has no worktree, so merge cannot run git for it. Make the worktree of the item first", item, project)
	}

	return dir, nil
}

// Tree reads the tree id of a commit in dir of the project.
func (b BatchReads) Tree(ctx context.Context, project, dir, commit string) (string, error) {
	return b.Git(proc.WithReadOnly(ctx), project, dir, b.Timeout, "git rev-parse of "+commit, gitRevParse, commit+"^{tree}")
}

// Fetched fetches the branches of the remote into the clone of the project and returns the folder of the worktree of the item.
func (b BatchReads) Fetched(ctx context.Context, project, item, base string) (string, error) {
	dir, err := b.Folder(ctx, project, item)
	if err != nil {
		return "", err
	}

	if err := b.Fetch(ctx, project); err != nil {
		return "", fmt.Errorf("fetch the base %s of project %s: %w", base, project, err)
	}

	return dir, nil
}

// ForgeTip reads the tip commit of the base on the built forge of the project.
func ForgeTip(ctx context.Context, built forge.Forge, project, base string) (string, error) {
	commit, found, err := built.BranchRef(ctx, base)
	if err != nil {
		return "", fmt.Errorf("cannot read the tip of %s on the forge of project %s: %w", base, project, err)
	}

	if !found {
		return "", fmt.Errorf("cannot read the tip of %s on the forge of project %s: the branch is not there", base, project)
	}

	return commit, nil
}

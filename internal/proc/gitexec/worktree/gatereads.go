package worktree

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
)

// GitCall runs git of a project with args in dir for at most timeout and returns what it printed, without the space at both ends.
// When git fails, the error starts with failure and ends with what git printed on stderr. program.Programs.Git is one.
type GitCall func(ctx context.Context, project, dir string, timeout time.Duration, failure string, args ...string) (string, error)

// ItemFolders finds the folder of the worktree of an item, or "" for an item that has none.
type ItemFolders interface {
	Path(ctx context.Context, project, item string) (string, error)
}

// headAndTree is the number of lines that `git rev-parse HEAD HEAD^{tree}` prints.
const headAndTree = 2

// TreeState is the head of a worktree, the tree of that head and whether the worktree has no uncommitted change.
// Changes is the text of git status --porcelain, and it is empty for a clean worktree.
type TreeState struct {
	Head    string
	Tree    string
	Clean   bool
	Changes string
}

// GateReads is what a gate reads of git: the commits that its clone holds, and the head and the tree of the worktree of an item.
type GateReads struct {
	Git GitCall
	// Fetch brings a commit of the address of a project into its clone by its id.
	Fetch func(ctx context.Context, project, remote, sha string) error
	// Timeout is the time that one git call of a gate may run.
	Timeout time.Duration
	Trees   ItemFolders
}

// Hold makes sure that the clone of dir holds the commit sha. When the commit is missing, it fetches that commit by its id from the remote that gave it, once.
func (g GateReads) Hold(ctx context.Context, project, dir, remote, sha string) error {
	has := func() error {
		_, err := g.Git(proc.WithReadOnly(ctx), project, dir, g.Timeout, "git cat-file", "cat-file", "-e", sha+"^{commit}")

		return err
	}

	err := has()
	if err == nil {
		return nil
	}

	if err := g.Fetch(ctx, project, remote, sha); err != nil {
		return fmt.Errorf("fetch the commit: %w", err)
	}

	return has()
}

// State reads the worktree of the item with the reader of the project gate: the folder, the head, the tree of the head and whether it is clean.
func (g GateReads) State(ctx context.Context, project, item string) (string, TreeState, error) {
	dir, err := g.Trees.Path(ctx, project, item)
	if err != nil {
		return "", TreeState{}, fmt.Errorf("find the folder of item %s: %w", item, err)
	}

	if dir == "" {
		return "", TreeState{}, fmt.Errorf("item %s of project %s has no worktree, so the gate cannot read the commit its program judges. Make the worktree of the item first", item, project)
	}

	state, err := g.Tree(ctx, project, dir)

	return dir, state, err
}

// Tree reads the head of the worktree in dir of the project, the tree of that head and whether it has no uncommitted change.
func (g GateReads) Tree(ctx context.Context, project, dir string) (TreeState, error) {
	// One call reads both, so the tree always belongs to the head.
	ids, err := g.Git(proc.WithReadOnly(ctx), project, dir, g.Timeout, "git rev-parse", gitRevParse, "HEAD", "HEAD^{tree}")
	if err != nil {
		return TreeState{}, err
	}

	lines := strings.Split(ids, "\n")
	if len(lines) != headAndTree {
		return TreeState{}, fmt.Errorf("git rev-parse in %s printed %d lines, and the head and the tree make %d", dir, len(lines), headAndTree)
	}

	head, tree := lines[0], lines[1]

	changes, err := g.Git(proc.WithReadOnly(ctx), project, dir, g.Timeout, "git status", "status", "--porcelain")
	if err != nil {
		return TreeState{}, err
	}

	return TreeState{Head: head, Tree: tree, Clean: changes == "", Changes: changes}, nil
}

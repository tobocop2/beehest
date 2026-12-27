// Package worktree finds the git worktree of an item under a trees folder.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// ErrLinkedFolder is the error of an item folder that is a symbolic link. The engine makes each item folder, so no link belongs there.
var ErrLinkedFolder = errors.New("it is a symbolic link. Remove the link, then run the item again")

// Finder finds the worktree of an item in the folder <Root>/<project>/<item>. The folder must be a worktree that git lists.
// Git returns the runner of git for a folder. Hold runs a function while it holds the lock of the clone of a project. Plain reports that a project has no repository.
type Finder struct {
	Root  string
	Git   func(dir string) proc.Runner
	Hold  func(ctx context.Context, project string, fn func(clone string) error) error
	Plain func(project string) bool
}

// Path returns the worktree of the item, or an empty path when the item has none. The git call that lists the worktrees runs under the lock of the clone.
func (f Finder) Path(ctx context.Context, project, item string) (string, error) {
	var found string

	if err := f.WithTree(ctx, project, item, func(dir string) { found = dir }); err != nil {
		return "", err
	}

	return found, nil
}

// WithTree runs fn with the worktree of the item, or with an empty path when the item has none. The lookup and fn run under the lock of the clone, so
// the release can remove the worktree while no sibling item adds or lists one.
func (f Finder) WithTree(ctx context.Context, project, item string, fn func(dir string)) error {
	dir, want, err := f.folder(project, item)
	if err != nil {
		return err
	}

	if dir == "" || f.Plain(project) {
		fn(dir)

		return nil
	}

	return f.Hold(ctx, project, func(string) error { return f.withListed(ctx, dir, want, fn) })
}

// Lookup is Path for a caller that holds the lock of the clone.
func (f Finder) Lookup(ctx context.Context, project, item string) (string, error) {
	dir, want, err := f.folder(project, item)
	if err != nil || dir == "" {
		return dir, err
	}

	return f.ifListed(ctx, dir, want)
}

// withListed runs fn with dir when git lists the folder want as a worktree, and with an empty path when it does not.
func (f Finder) withListed(ctx context.Context, dir, want string, fn func(dir string)) error {
	found, err := f.ifListed(ctx, dir, want)
	if err != nil {
		return err
	}

	fn(found)

	return nil
}

// folder returns the item folder and its real path, or empty paths when the folder does not exist. The item folder of a project with no repository can be a
// link of the owner, and the folder is then the one that the link leads to. In any other project a link is an error, and an empty folder counts as no
// folder: the engine makes it for a new worktree, and it stays when the engine ends before git fills it.
func (f Finder) folder(project, item string) (dir, resolved string, err error) {
	dir = filepath.Join(f.Root, model.SafeName(project), model.SafeName(item))

	plain := f.Plain(project)

	resolved, linked, err := realFolder(dir)
	switch {
	case linked && !plain:
		return "", "", fmt.Errorf("read the folder %s: %w", dir, ErrLinkedFolder)
	case errors.Is(err, os.ErrNotExist):
		return "", "", nil
	case err != nil:
		return "", "", fmt.Errorf("read the folder %s: %w", dir, err)
	case linked:
		return resolved, resolved, nil
	case !plain && isEmpty(resolved):
		return "", "", nil
	}

	return dir, resolved, nil
}

// realFolder returns the real path of dir, and whether dir itself is a link.
func realFolder(dir string) (resolved string, linked bool, err error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return "", false, err
	}

	resolved, err = filepath.EvalSymlinks(dir)

	return resolved, info.Mode()&os.ModeSymlink != 0, err
}

// isEmpty reports whether dir is a folder that holds nothing.
func isEmpty(dir string) bool {
	entries, err := os.ReadDir(dir)

	return err == nil && len(entries) == 0
}

// ifListed returns dir when git lists the folder want as a worktree, and an empty path when it does not.
func (f Finder) ifListed(ctx context.Context, dir, want string) (string, error) {
	listed, err := f.listed(ctx, dir)
	if err != nil {
		return "", err
	}

	if slices.ContainsFunc(listed, func(path string) bool {
		real, err := filepath.EvalSymlinks(path)

		return err == nil && real == want
	}) {
		return dir, nil
	}

	return "", nil
}

// listed returns the path of each worktree that git lists for the repository of dir.
func (f Finder) listed(ctx context.Context, dir string) ([]string, error) {
	out := f.Git(dir).Run(proc.WithReadOnly(ctx), []string{"worktree", "list", "--porcelain"})
	if err := GitExit("worktree list", dir, out); err != nil {
		return nil, err
	}

	return Paths(out.Stdout), nil
}

// Paths returns the path of each worktree in the output of git worktree list --porcelain.
func Paths(listing string) []string {
	var paths []string

	for line := range strings.Lines(listing) {
		if path, found := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "worktree "); found {
			paths = append(paths, path)
		}
	}

	return paths
}

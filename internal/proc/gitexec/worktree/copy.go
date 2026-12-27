package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// UnderLock runs fn under the lock of the clone whose worktree a disposable copy is made from.
type UnderLock func(ctx context.Context, fn func() error) error

// PathReader reads names of the file system for the copies. RealPath resolves the links of the longest part of a path that exists. Inside says whether path is parent or lies below it, by name.
type PathReader struct {
	RealPath func(name string) string
	Inside   func(parent, path string) bool
}

// Source is the clone whose worktree a disposable copy is made from: its lock, the git of the project that runs each git call of the copy, and the reader of paths.
type Source struct {
	Hold  UnderLock
	Git   ProjectGit
	Paths PathReader
}

// Discard removes the copy of a gate, also when the context is done, and then tells the repository in dir to forget the records of gate copies whose folder
// is gone. That covers the record that the gate could not name. It returns a line for the output when the copy stays.
func Discard(ctx context.Context, tmp, dir string, clone Source) string {
	note := ""
	if err := fstree.Remove(tmp); err != nil {
		note = fmt.Sprintf("beehest sandbox: the copy of the gate stays at %s: %v\n", tmp, err)
	}

	if isRepository(dir) {
		//nolint:errcheck // a lock that fails leaves the records, and the next gate tries again
		_ = clone.Hold(ctx, func() error {
			forgetCopies(ctx, clone.Git.Runner(dir, 0), filepath.Dir(tmp), clone.Paths)

			return nil
		})
	}

	return note
}

// isRepository says whether dir holds a .git entry, so git commands in dir act on a repository.
func isRepository(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))

	return err == nil
}

// forgetCopies tells the repository of git to forget the worktrees of gate copies whose folder is gone. A gate copy is a worktree whose path lies under root,
// the folder that beehest owns for them. Each record goes by its path, so the record of a worktree that the owner made, and whose folder is away (an
// unmounted disk), stays. It does nothing for a folder that is not a repository.
func forgetCopies(ctx context.Context, git gitexec.Runner, root string, paths PathReader) {
	ctx, cancel := context.WithTimeout(ctx, forgetLimit)
	defer cancel()

	out, err := gitIn(proc.WithReadOnly(ctx), git, "worktree", "list", "--porcelain")
	if err != nil {
		return
	}

	// Git prints the real path of a worktree, and root may reach it through a link.
	roots := []string{root, paths.RealPath(root)}

	for _, path := range Paths(out) {
		if !underAny(roots, path, paths.Inside) {
			continue
		}

		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			_, _ = gitIn(ctx, git, "worktree", "remove", "--force", path) //nolint:errcheck // a record that stays is tried again by the next gate
		}
	}
}

// underAny says whether path lies inside one of the folders, and is not the folder itself.
func underAny(roots []string, path string, inside func(parent, path string) bool) bool {
	return slices.ContainsFunc(roots, func(root string) bool {
		return inside(root, path) && filepath.Clean(path) != filepath.Clean(root)
	})
}

// forgetLimit bounds the git calls that forget the worktrees of gates that ended.
const forgetLimit = 30 * time.Second

// DisposableTree returns the folder that the gate command works in. When dir is a git work tree, that is a detached worktree of its head, made under tmp,
// and the function that removes the record of the worktree from the repository. The command then writes a copy that beehest throws away: the real git
// folder (its hooks, its config and the folder that core.hooksPath names) and the real work folder (.husky, .claude) are outside the plan, so a gate
// cannot plant a hook or an agent setting that runs later as the owner. A folder with no .git holds no hooks and is the work folder itself. The repository
// that it returns names the work folder in WorkTree, and the git folders of the copy when there is one.
func DisposableTree(ctx context.Context, dir, tmp string, clone Source) (gitexec.Repository, func(), error) {
	return disposableTreeAt(ctx, dir, tmp, headRevision, clone)
}

// headRevision is the revision of the head of a work tree.
const headRevision = "HEAD"

// disposableTreeAt is DisposableTree at the revision at of the repository of dir.
func disposableTreeAt(ctx context.Context, dir, tmp, at string, clone Source) (gitexec.Repository, func(), error) {
	if !isRepository(dir) {
		return gitexec.Repository{WorkTree: dir}, func() {}, nil
	}

	work, ctx := filepath.Join(tmp, "work"), gitexec.WithProjectFolder(ctx, dir)

	if err := clone.Hold(ctx, func() error { return addCopy(ctx, clone, dir, tmp, work, at) }); err != nil {
		return gitexec.Repository{}, nil, err
	}

	// The record of the worktree is forgotten after the removal of the copy, so a rev-parse that fails leaks nothing.
	// The record is read before the gate command starts, so the command cannot move it.
	record, err := clone.Git.CopyRecord(ctx, work)
	if err != nil {
		return gitexec.Repository{}, nil, fmt.Errorf("find the git record of the worktree for the gate: %w", err)
	}

	record.WorkTree = work

	return record, func() {
		//nolint:errcheck // a record that stays is forgotten by the discard of the copy, or by the next gate
		_ = clone.Hold(context.WithoutCancel(ctx), func() error { return os.RemoveAll(record.GitDir) })
	}, nil
}

// addCopy adds the worktree work at the revision at in the repository of dir. Records of copies that an earlier gate left, because it was killed, go first.
func addCopy(ctx context.Context, clone Source, dir, tmp, work, at string) error {
	forgetCopies(ctx, clone.Git.Runner(dir, 0), filepath.Dir(tmp), clone.Paths)

	if out, err := gitIn(ctx, clone.Git.Runner(dir, 0), "worktree", "add", "--detach", "--quiet", work, at); err != nil {
		return fmt.Errorf("make the worktree for the gate: %w: %s", err, out)
	}

	return nil
}

// gitIn runs git with the runner git and returns what it printed. A canceled context kills the process group of git, and a child that holds the output open
// does not keep the call past the grace period of the runner.
func gitIn(ctx context.Context, git gitexec.Runner, args ...string) (string, error) {
	result := git.Run(ctx, args)
	out := result.Stdout + result.Stderr

	if result.ExitCode != 0 {
		return out, fmt.Errorf("git %s: %s", gitFailure(ctx, result), strings.TrimSpace(result.Stderr))
	}

	return out, nil
}

// gitFailure names why a git call failed: it did not start, the time ran out, the context was canceled, or it exited with a code.
func gitFailure(ctx context.Context, result model.CommandResult) string {
	switch {
	case result.SetupErr != nil:
		return fmt.Sprintf("could not start (%v)", result.SetupErr)
	case result.TimedOut || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "timed out"
	case errors.Is(ctx.Err(), context.Canceled):
		return "was canceled"
	default:
		return fmt.Sprintf("exited with code %d", result.ExitCode)
	}
}

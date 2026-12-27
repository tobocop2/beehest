package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// ErrKeptChanges is the error of a worktree that a fresh run cannot reuse, because it holds changes or work.
var ErrKeptChanges = errors.New("a fresh run of a round item does not reuse a worktree with changes")

const (
	// placedMarks is the folder of the per-worktree ref that marks the commit that beehest placed a round worktree at. Git deletes it with the worktree.
	placedMarks = "refs/worktree/beehest/placed"
	// PlacedMark is the ref of a worktree that marks the commit that beehest placed the worktree at.
	PlacedMark = placedMarks + "/tree"
	// KeptFolder is the folder of the state folder that holds the worktrees that a new attempt moved away, one numbered folder for each.
	KeptFolder = "kept"
)

// ErrNoForkCommit is the refusal of a fork whose start commit the clone of the item does not hold.
var ErrNoForkCommit = errors.New("the commit is not in the clone")

// Place puts the worktree of the item at the commit head, for a fork. A round item gets a detached worktree at head. Any other item gets branch, cut at head,
// and the branch of the item stays as it is. A commit that the clone lacks is refused and named. So is a tracker worktree with changes. A round worktree
// with changes, or with commits that no remote branch holds and that head does not hold, moves to the kept folder (see Reuse). A project with no repository has nothing to place.
func (l Lanes) Place(ctx context.Context, project, item, head, branch string) error {
	if l.Finder.Plain(project) {
		return nil
	}

	found, err := l.Clones.Project(project)
	if err != nil {
		return err
	}

	return l.Clones.Hold(ctx, project, func(clone string) error { return l.placeLocked(ctx, found, clone, item, head, branch) })
}

// placeLocked is Place while Place holds the lock of the clone.
func (l Lanes) placeLocked(ctx context.Context, project config.Project, clone, item, head, branch string) error {
	lane := LaneOf(clone, item)

	if err := l.Clones.Run(proc.WithReadOnly(ctx), lane, "cat-file", "-e", head+"^{commit}"); err != nil {
		return fmt.Errorf("the clone of item %s does not hold the commit %s that the fork starts at: %w: %w", item, head, ErrNoForkCommit, err)
	}

	dir, err := l.Finder.Lookup(ctx, project.Name, item)
	if err != nil {
		return err
	}

	if dir == "" {
		if err := l.Disk(ctx, project.Name); err != nil {
			return fmt.Errorf("place the worktree of item %s: %w", item, err)
		}

		return l.placeNew(ctx, lane, filepath.Join(l.Root, model.SafeName(project.Name), model.SafeName(item)), item, head, branch)
	}

	return l.placeKept(ctx, project.Name, lane, dir, item, head, branch)
}

// placeNew adds the worktree of the item at head, from the lane of the item. A tracker item gets branch, which a try of the same attempt before it can have made. Git drops the record of a removed folder first, so that record does not hold the branch.
func (l Lanes) placeNew(ctx context.Context, lane, dir, item, head, branch string) error {
	if err := Absent(dir); err != nil {
		return err
	}

	if _, round := model.RoundBase(item); round {
		_, err := l.Add(ctx, lane, dir, item, head)

		return err
	}

	if err := os.MkdirAll(filepath.Dir(dir), ownerOnly); err != nil {
		return fmt.Errorf("make the folder for the worktree of item %s: %w", item, err)
	}

	if err := l.prune(ctx, lane); err != nil {
		return err
	}

	return l.Clones.Run(ctx, lane, gitWorktree, gitAdd, "-B", branch, dir, head)
}

// prune drops the records of the worktrees whose folder is gone, so that no such record holds a branch. A branch that a live worktree holds stays held.
func (l Lanes) prune(ctx context.Context, lane string) error {
	return l.Clones.Run(ctx, lane, gitWorktree, "prune")
}

// placeKept moves the kept worktree of the item to head. A tracker item with changes is refused. A round worktree that holds work moves to the kept folder
// first (see Reuse).
func (l Lanes) placeKept(ctx context.Context, project, lane, dir, item, head, branch string) error {
	if _, round := model.RoundBase(item); round {
		return l.Reuse(ctx, project, lane, dir, item, head, head)
	}

	changes, err := l.changes(ctx, dir, "the run before the fork left")
	if err != nil {
		return err
	}

	if changes != "" {
		return keptTree(dir, item, changes)
	}

	return l.Clones.Run(ctx, dir, "checkout", "--quiet", "-B", branch, head)
}

// Reuse puts the kept round worktree dir at revision. A worktree that holds work (see held) moves whole to a new folder of the kept folder with git worktree
// move, so git keeps its changes, its untracked and ignored files and its commits, and a clean worktree is added at dir. A clean worktree moves in place.
func (l Lanes) Reuse(ctx context.Context, project, lane, dir, item, revision string, keep ...string) error {
	holds, err := l.held(ctx, dir, keep...)
	if err != nil {
		return err
	}

	if holds == "" {
		return l.moveTo(ctx, dir, revision)
	}

	if err := l.shelve(ctx, project, lane, dir, item, holds); err != nil {
		return err
	}

	_, err = l.Add(ctx, lane, dir, item, revision)

	return err
}

// shelve moves the worktree dir to the first absent numbered folder of the kept folder of the item, once the disk holds the floor for the clean worktree
// that takes its place. A move that git refuses leaves the worktree where it is and gives the refusal of a kept worktree.
func (l Lanes) shelve(ctx context.Context, project, lane, dir, item, holds string) error {
	if err := l.Disk(ctx, project); err != nil {
		return fmt.Errorf("add the worktree of item %s: %w", item, err)
	}

	target, err := l.nextKept(ctx, project, item)
	if err != nil {
		return err
	}

	if err := l.Clones.Run(ctx, lane, gitWorktree, "move", dir, target); err != nil {
		return fmt.Errorf("%w. The move to %s failed: %w", keptTree(dir, item, holds), target, err)
	}

	return nil
}

// keptOf returns the folder that holds the kept worktrees of the item.
func (l Lanes) keptOf(project, item string) string {
	return filepath.Join(filepath.Dir(l.Root), KeptFolder, model.SafeName(project), model.SafeName(item))
}

// nextKept makes the kept folder of the item and returns its first numbered folder that does not exist.
func (l Lanes) nextKept(ctx context.Context, project, item string) (string, error) {
	kept, err := l.Kept(ctx, project, item)
	if err != nil {
		return "", err
	}

	folder := l.keptOf(project, item)
	if err := os.MkdirAll(folder, ownerOnly); err != nil {
		return "", fmt.Errorf("make the kept folder of item %s: %w", item, err)
	}

	for n := 1; ; n++ {
		if target := filepath.Join(folder, strconv.Itoa(n)); !slices.Contains(kept, target) {
			return target, nil
		}
	}
}

// Kept lists each folder of the kept folder of the item: the worktrees that new attempts of the item moved away. An item with none gives an empty list.
func (l Lanes) Kept(_ context.Context, project, item string) ([]string, error) {
	folder := l.keptOf(project, item)

	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read the kept folder of item %s: %w", item, err)
	}

	kept := make([]string, 0, len(entries))
	for _, entry := range entries {
		kept = append(kept, filepath.Join(folder, entry.Name()))
	}

	return kept, nil
}

// held returns what the worktree holds that a move would take off it: changes, else commits that no remote branch holds (see unpushed). It is empty when
// the worktree holds no work.
func (l Lanes) held(ctx context.Context, dir string, keep ...string) (string, error) {
	changes, err := l.changes(ctx, dir, "an earlier run left")
	if err != nil || changes != "" {
		return changes, err
	}

	return l.unpushed(ctx, dir, keep...)
}

// changes names the tracked or untracked changes of the worktree, with left saying which run left them. It is empty when the worktree has none.
func (l Lanes) changes(ctx context.Context, dir, left string) (string, error) {
	status := l.Clones.Local(dir).Run(proc.WithReadOnly(ctx), []string{"status", "--porcelain"})
	if err := GitExit("status", dir, status); err != nil {
		return "", err
	}

	if strings.TrimSpace(status.Stdout) != "" {
		return "changes that " + left, nil
	}

	return "", nil
}

// moveTo checks the worktree out detached at revision and marks that commit as the one that beehest placed the worktree at.
func (l Lanes) moveTo(ctx context.Context, dir, revision string) error {
	if err := l.Clones.Run(ctx, dir, "checkout", "--quiet", "--detach", revision); err != nil {
		return err
	}

	return l.markPlaced(ctx, dir)
}

// markPlaced marks the commit at HEAD of the worktree as the one that beehest placed it at.
func (l Lanes) markPlaced(ctx context.Context, dir string) error {
	return l.Clones.Run(ctx, dir, "update-ref", PlacedMark, "HEAD")
}

// unpushed names the commits of the worktree that no remote branch holds. It is empty when there are none.
// The commit that beehest placed the worktree at, and its history, are no work of the item, also after a force-push of the base took them off the remote.
// A commit that a commit in keep holds is not counted: a move back to that commit leaves it in place. With no keep, every commit counts.
func (l Lanes) unpushed(ctx context.Context, dir string, keep ...string) (string, error) {
	args := append([]string{"log", "--format=%h %s", "HEAD", "--not"}, keep...)

	found := l.Clones.Local(dir).Run(proc.WithReadOnly(ctx), append(args, "--remotes", "--glob="+placedMarks))
	if err := GitExit("log", dir, found); err != nil {
		return "", err
	}

	if commits := strings.TrimSpace(found.Stdout); commits != "" {
		return "commits that are on no remote branch (" + strings.ReplaceAll(commits, "\n", "; ") + ")", nil
	}

	return "", nil
}

// keptTree is the error for a kept worktree that a fresh run cannot reuse: it names the worktree and what it holds. A move of the folder keeps the files only.
func keptTree(dir, item, holds string) error {
	return fmt.Errorf("%w: the worktree %s of item %s holds %s. Move that folder away, then run the item again. The moved folder keeps its files, but not its commits. Run no git in it, because git there changes the new worktree of the item", ErrKeptChanges, dir, item, holds)
}

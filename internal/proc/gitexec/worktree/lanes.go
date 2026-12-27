package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// ErrNotListed is the error of an item folder that exists and that git does not list as a worktree.
var ErrNotListed = errors.New("the folder of the item exists and git does not list it as a worktree")

const (
	gitWorktree = "worktree"
	gitAdd      = "add"
	gitRevParse = "rev-parse"
)

// porcelain is the flag of git for output that a program reads.
const porcelain = "--porcelain"

// Lanes lays out the worktrees of the items under Root, in the folder <Root>/<project>/<item>, and adds a missing one from the lane of its item.
// Clones runs git in the clones and their lanes. Finder finds a worktree that git lists. Disk refuses a new worktree or plain folder when the disk is under the
// floor of the project.
type Lanes struct {
	Clones Clones
	Finder Finder
	Root   string
	Disk   func(ctx context.Context, project string) error
}

// Ensure returns the worktree of the item. An item with no worktree gets one, cut from base on a new branch named for the item.
// An empty base means the base branch of the project. A child item of a round passes the base of its round.
// If the branch of the item exists, the worktree uses it as it is, so earlier commits stay. A resume finds the worktree again and changes nothing.
// A round item gets a detached worktree at start, or at the tip of its own base branch on the remote when start is empty.
// With an empty start, a round worktree that exists moves to that tip when it is clean. When it holds work, it moves to the kept folder and a clean one takes
// its place (see Reuse). Any other item ignores start.
// A round item ignores base. A folder that git does not list as a worktree is an error. Ensure never deletes it. The lookup and the add run under the lock of the clone.
// A new worktree or plain folder is made only when the disk holds the floor of the project (see Disk). A resume that finds its folder reads no disk.
func (l Lanes) Ensure(ctx context.Context, project, item, start, base string) (string, error) {
	if l.Finder.Plain(project) {
		return l.ensurePlain(ctx, project, item)
	}

	found, err := l.Clones.Project(project)
	if err != nil {
		return "", err
	}

	var dir string

	if err := l.Clones.Hold(ctx, project, func(clone string) (held error) {
		dir, held = l.ensureImported(ctx, found, clone, item, start, base)

		return held
	}); err != nil {
		return "", err
	}

	return dir, nil
}

// ensureImported finds or adds the worktree of the item, then gives its lane the branches and tags that a push of the engine sent.
func (l Lanes) ensureImported(ctx context.Context, project config.Project, clone, item, start, base string) (string, error) {
	dir, err := l.ensureLocked(ctx, project, clone, item, start, base)
	if err != nil {
		return "", err
	}

	return dir, l.Clones.importPushed(ctx, project.Name, LaneOf(clone, item))
}

// ensureLocked finds or adds the worktree of the item while Ensure holds the lock of the clone.
func (l Lanes) ensureLocked(ctx context.Context, project config.Project, clone, item, start, base string) (string, error) {
	dir, err := l.Finder.Lookup(ctx, project.Name, item)
	if err != nil {
		return "", err
	}

	if dir == "" {
		return l.addLocked(ctx, project, clone, item, start, base)
	}

	if err := refuseSharedLayout(clone, dir, item); err != nil {
		return "", err
	}

	if base, round := model.RoundBase(item); round && start == "" {
		if err := l.moveToTip(ctx, project, clone, dir, base, item); err != nil {
			return "", err
		}
	}

	return dir, nil
}

// moveToTip moves the kept worktree of a round item to the tip of its base on the remote. A worktree that holds work moves to the kept folder first,
// and a clean worktree takes its place (see Reuse).
func (l Lanes) moveToTip(ctx context.Context, project config.Project, clone, dir, base, item string) error {
	lane := LaneOf(clone, item)

	if err := l.Clones.FetchBase(ctx, project, clone, base, item); err != nil {
		return err
	}

	if err := l.Clones.syncLane(ctx, clone, lane); err != nil {
		return err
	}

	return l.Reuse(ctx, project.Name, lane, dir, item, "origin/"+base)
}

// ensurePlain returns the plain folder of the item and makes it when it is missing, if the disk holds the floor. A resume finds the folder again with its files.
func (l Lanes) ensurePlain(ctx context.Context, project, item string) (string, error) {
	dir := filepath.Join(l.Root, model.SafeName(project), model.SafeName(item))

	found, _, err := l.Finder.folder(project, item)
	if err == nil && found == "" {
		err = l.Disk(ctx, project)
	}

	if err != nil {
		return "", fmt.Errorf("make the folder of item %s: %w", item, err)
	}

	if err := os.MkdirAll(dir, ownerOnly); err != nil {
		return "", fmt.Errorf("make the folder of item %s: %w", item, err)
	}

	return dir, nil
}

// addLocked refreshes the clone and adds the worktree of the item while Ensure holds the lock of the clone, so the first start makes the clone and each
// later start finds it ready. The lock also covers the fetch, because two fetches into one clone race on its ref locks.
func (l Lanes) addLocked(ctx context.Context, project config.Project, clone, item, start, base string) (string, error) {
	dir := filepath.Join(l.Root, model.SafeName(project.Name), model.SafeName(item))
	if err := Absent(dir); err != nil {
		return "", err
	}

	if err := l.Disk(ctx, project.Name); err != nil {
		return "", fmt.Errorf("add the worktree of item %s: %w", item, err)
	}

	revision, err := l.Clones.refresh(ctx, project, clone, item, start, base)
	if err != nil {
		return "", err
	}

	lane, err := l.Clones.lane(ctx, project, clone, item)
	if err != nil {
		return "", err
	}

	return l.Add(ctx, lane, dir, item, revision)
}

// Absent fails if dir exists. A caller passes a folder that the lookup did not find, so git does not list the folder. An empty folder is removed, so git also
// drops a record that names it.
func Absent(dir string) error {
	found, err := os.Lstat(dir)
	if err != nil {
		return nil
	}

	if !found.IsDir() || os.Remove(dir) != nil {
		return fmt.Errorf("%w: %s. Move it away, then run the item again", ErrNotListed, dir)
	}

	return nil
}

// Add makes the worktree dir from the lane of the item. A round item gets a detached worktree at revision, with --force, so git replaces the record of a round
// worktree whose folder someone removed and forgets no other record. Any other item first drops the records of removed folders, then uses the branch
// named item if the lane has one, and else starts that branch at revision. It returns dir.
func (l Lanes) Add(ctx context.Context, lane, dir, item, revision string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dir), ownerOnly); err != nil {
		return "", fmt.Errorf("make the folder for the worktree of item %s: %w", item, err)
	}

	args, err := l.addArgs(ctx, lane, dir, item, revision)
	if err != nil {
		return "", err
	}

	if err := l.Clones.Run(ctx, lane, args...); err != nil {
		return "", err
	}

	if _, round := model.RoundBase(item); round {
		if err := l.markPlaced(ctx, dir); err != nil {
			return "", err
		}
	}

	return dir, nil
}

// addArgs returns the git arguments that add the worktree dir of the item at revision. An existing branch of the item is added after a prune, so the record of a removed folder does not hold it.
func (l Lanes) addArgs(ctx context.Context, lane, dir, item, revision string) ([]string, error) {
	if _, round := model.RoundBase(item); round {
		return []string{gitWorktree, gitAdd, "--force", "--detach", dir, revision}, nil
	}

	branch := model.ItemBranch(item)
	if l.hasBranch(ctx, lane, branch) {
		return []string{gitWorktree, gitAdd, dir, branch}, l.prune(ctx, lane)
	}

	return []string{gitWorktree, gitAdd, "-b", branch, dir, revision}, nil
}

// Holds reports whether the next run of the item starts with the commit tip. A run starts from the branch of the item when its lane has that branch,
// and from the base else, as Add does. A round item always starts from its base. An empty base means the base branch of the project.
// It returns the lane, which it makes when it is missing, and the worktree of the lane that has the branch of the item checked out.
func (l Lanes) Holds(ctx context.Context, project, item, base, tip string) (place model.BranchPlace, err error) {
	found, err := l.Clones.Project(project)
	if err != nil {
		return model.BranchPlace{}, err
	}

	err = l.Clones.Hold(ctx, project, func(clone string) (failed error) {
		place, failed = l.holdsLocked(ctx, found, clone, item, base, tip)

		return failed
	})

	return place, err
}

// holdsLocked is Holds while it holds the lock of the clone.
func (l Lanes) holdsLocked(ctx context.Context, project config.Project, clone, item, base, tip string) (model.BranchPlace, error) {
	revision, err := l.Clones.refresh(ctx, project, clone, item, "", base)
	if err != nil {
		return model.BranchPlace{}, err
	}

	lane, err := l.Clones.lane(ctx, project, clone, item)
	if err != nil {
		return model.BranchPlace{}, err
	}

	place := model.BranchPlace{Lane: lane}

	if _, round := model.RoundBase(item); !round && l.hasBranch(ctx, lane, model.ItemBranch(item)) {
		revision = "refs/heads/" + model.ItemBranch(item)
		place.Tree = l.tree(ctx, lane, revision)
	}

	place.Held = l.Clones.Run(proc.WithReadOnly(ctx), lane, "merge-base", "--is-ancestor", tip, revision) == nil

	return place, nil
}

// tree returns the worktree of the lane that has ref checked out. A read that fails names none, and the command of the stop then updates the
// branch in the clone, which git refuses for a branch that a worktree has.
func (l Lanes) tree(ctx context.Context, lane, ref string) string {
	listing := l.Clones.Local(lane).Run(proc.WithReadOnly(ctx), []string{"worktree", "list", porcelain})

	return treeOf(listing.Stdout, ref)
}

// treeOf returns the path of the worktree that has ref checked out, in the output of git worktree list --porcelain, or an empty text. A record
// whose folder is gone is no worktree: git marks it prunable.
func treeOf(listing, ref string) string {
	for record := range strings.SplitSeq(listing, "\n\n") {
		lines := strings.Split(record, "\n")
		gone := slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "prunable") })

		if !gone && slices.Contains(lines, "branch "+ref) {
			return strings.TrimPrefix(lines[0], "worktree ")
		}
	}

	return ""
}

// hasBranch reports whether the lane has the branch.
func (l Lanes) hasBranch(ctx context.Context, lane, branch string) bool {
	return l.Clones.Local(lane).Run(proc.WithReadOnly(ctx), []string{gitRevParse, "--verify", "--quiet", "refs/heads/" + branch}).ExitCode == 0
}

package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// ErrNotListed is the error of an item folder that exists and that git does not list as a worktree.
// ErrUnknownProject is the error of a project that the config does not hold.
var (
	ErrNotListed      = errors.New("the folder of the item exists and git does not list it as a worktree")
	ErrUnknownProject = errors.New("the config has no project of this name")
)

const (
	gitWorktree = "worktree"
	gitAdd      = "add"
)

// Lanes lays out the worktrees of the items under Root, in the folder <Root>/<project>/<item>, and adds a missing one from the lane of its item.
// Clones runs git in the clones and their lanes. Finder finds a worktree that git lists. Disk refuses a new worktree or plain folder when the disk is under the
// floor of the project. Reuse, MarkPlaced and Prune are the steps of a round worktree that a kept tree takes: Reuse puts a kept round worktree at a revision,
// MarkPlaced marks the commit at HEAD of a worktree as the one that the worktree was placed at, and Prune drops the records of the worktrees whose folder is gone.
type Lanes struct {
	Clones     Clones
	Finder     Finder
	Root       string
	Disk       func(ctx context.Context, project string) error
	Reuse      func(ctx context.Context, project, lane, dir, item, revision string, keep ...string) error
	MarkPlaced func(ctx context.Context, dir string) error
	Prune      func(ctx context.Context, lane string) error
}

// ProjectOf returns the lookup of a project of the config by its name. A name that the config lacks gives ErrUnknownProject.
func ProjectOf(projects map[string]config.Project) func(name string) (config.Project, error) {
	return func(name string) (config.Project, error) {
		found, ok := projects[name]
		if !ok {
			return config.Project{}, fmt.Errorf("%w: %q", ErrUnknownProject, name)
		}

		return found, nil
	}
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
		dir, held = l.ensureLocked(ctx, found, clone, item, start, base)

		return held
	}); err != nil {
		return "", err
	}

	return dir, nil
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

	if _, err := os.Stat(dir); err != nil {
		if err = l.Disk(ctx, project); err != nil {
			return "", fmt.Errorf("make the folder of item %s: %w", item, err)
		}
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

// Absent fails if dir exists. A caller passes a folder that the lookup did not find, so git does not list the folder.
func Absent(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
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
		if err := l.MarkPlaced(ctx, dir); err != nil {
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
	if l.Clones.Local(lane).Run(ctx, []string{"rev-parse", "--verify", "--quiet", "refs/heads/" + branch}).ExitCode == 0 {
		return []string{gitWorktree, gitAdd, dir, branch}, l.Prune(ctx, lane)
	}

	return []string{gitWorktree, gitAdd, "-b", branch, dir, revision}, nil
}

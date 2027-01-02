package worktree

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// ErrNotListed is the error of an item folder that exists and that git does not list as a worktree.
var ErrNotListed = errors.New("the folder of the item exists and git does not list it as a worktree")

const (
	gitWorktree  = "worktree"
	gitAdd       = "add"
	gitRevParse  = "rev-parse"
	gitMergeBase = "merge-base"
	forceFlag    = "--force"
)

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

// Refresh sets the remote ref of the base in the kept worktree of the item to the tip of the remote, so the checks of a run read the base of the time the run starts.
// An empty base means the base branch of the project. It moves no branch, file, index or commit of the item.
// An item with no worktree needs none, because Ensure fetches the base when it adds one. Ensure moves a round worktree to the tip of its base, so Refresh leaves it.
func (l Lanes) Refresh(ctx context.Context, project, item, base string) error {
	if _, round := model.RoundBase(item); round || l.Finder.Plain(project) {
		return nil
	}

	found, err := l.Clones.Project(project)
	if err != nil {
		return err
	}

	return l.Clones.Hold(ctx, project, func(clone string) error { return l.refreshLocked(ctx, found, clone, item, base) })
}

// refreshLocked is Refresh while it holds the lock of the clone, so two fetches into one clone never race on its ref locks.
func (l Lanes) refreshLocked(ctx context.Context, project config.Project, clone, item, base string) error {
	dir, err := l.Finder.Lookup(ctx, project.Name, item)
	if err != nil || dir == "" {
		return err
	}

	if err := refuseSharedLayout(clone, dir, item); err != nil {
		return err
	}

	revision, err := l.Clones.refresh(ctx, project, clone, item, "", base)
	if err != nil {
		return fmt.Errorf("fetch the base of item %s, so that its checks read no old base. %s: %w", item, l.baseRepair(ctx, project, item, base, err), err)
	}

	ref := "refs/remotes/" + revision

	return l.Clones.Run(ctx, LaneOf(clone, item), "fetch", "-q", "--no-tags", "--no-write-fetch-head", clone, "+"+ref+":"+ref)
}

// baseRepair says what to do after a fetch of the base failed with cause. The run that failed takes a resume, and a second run is refused until then.
// A fetch that reached its time limit says nothing about the branch, and a second call to the same remote can take as long, so that repair reads no list.
// A remote that lists its branches and not the base has lost the base, so its access is good.
func (l Lanes) baseRepair(ctx context.Context, project config.Project, item, base string, cause error) string {
	if errors.Is(cause, ErrTimeLimit) {
		return "The fetch did not end within its time limit. Check that the remote answers, then run beehest resume " + item
	}

	branch := cmp.Or(base, project.BaseBranch)

	if err := l.listsBase(ctx, project.Name, branch); !errors.Is(err, gitexec.ErrNoTip) {
		return "Repair the access to the remote, then run beehest resume " + item
	}

	repair := fmt.Sprintf("The remote has no branch %q. Push that branch to the remote, then run beehest resume %s", branch, item)
	if base != "" {
		return repair
	}

	return repair + newBaseRepair(project.Name, item)
}

// listsBase asks the remote for its branches. The error is gitexec.ErrNoTip when the remote answers and has no such branch.
func (l Lanes) listsBase(ctx context.Context, project, branch string) error {
	heads, err := l.Clones.Heads(ctx, project)
	if err != nil {
		return err
	}

	_, err = gitexec.TipOf(heads, project, branch)

	return err
}

// newBaseRepair says what to do when the project has another base branch now.
func newBaseRepair(project, item string) string {
	return fmt.Sprintf(". If the project has a new base branch, set base_branch in the project file, then run beehest cancel %s and beehest run %s %s", item, item, project)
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

// Add makes the worktree dir from the lane of the item. A round item gets a detached worktree at revision, with --force twice, so git replaces the record of a round
// worktree whose folder someone removed, also a locked one, and forgets no other record. Any other item first drops the records of removed folders, then uses the branch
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
		return []string{gitWorktree, gitAdd, forceFlag, forceFlag, "--detach", dir, revision}, nil
	}

	branch := model.ItemBranch(item)
	if l.Clones.Local(lane).Run(proc.WithReadOnly(ctx), []string{gitRevParse, "--verify", "--quiet", "refs/heads/" + branch}).ExitCode == 0 {
		return []string{gitWorktree, gitAdd, dir, branch}, l.prune(ctx, lane)
	}

	return []string{gitWorktree, gitAdd, "-b", branch, dir, revision}, nil
}

// Holds reports whether the next run of the item starts with the commit tip. A run starts from the branch of the item when its lane has that branch,
// and from the base else, as Add does. A round item always starts from its base. An empty base means the base branch of the project.
// Holds makes no lane and changes none. It fetches the base into the clone of the project, when the disk holds the floor of the project.
// A read of git that gives no answer is an error.
func (l Lanes) Holds(ctx context.Context, project, item, base, tip string) (held bool, err error) {
	found, err := l.Clones.Project(project)
	if err != nil {
		return false, err
	}

	err = l.Clones.Hold(ctx, project, func(clone string) (failed error) {
		held, failed = l.holdsLocked(ctx, found, clone, item, base, tip)

		return failed
	})

	return held, err
}

// holdsLocked is Holds while it holds the lock of the clone.
func (l Lanes) holdsLocked(ctx context.Context, project config.Project, clone, item, base, tip string) (bool, error) {
	if err := l.Disk(ctx, project.Name); err != nil {
		return false, fmt.Errorf("read the branch of item %s: %w", item, err)
	}

	revision, err := l.Clones.refresh(ctx, project, clone, item, "", base)
	if err != nil {
		return false, err
	}

	dir, start, err := l.startOf(ctx, clone, item, revision)
	if err != nil {
		return false, err
	}

	// A commit that the repository does not have is in none of its histories.
	if has, err := l.says(ctx, dir, "cat-file", "-e", tip); !has {
		return false, err
	}

	return l.says(ctx, dir, gitMergeBase, "--is-ancestor", tip, start)
}

// startOf returns the repository and the revision that the next worktree of the item starts at: the branch of the item in its lane when the lane has it, and
// revision in the clone of the project else.
func (l Lanes) startOf(ctx context.Context, clone, item, revision string) (dir, start string, err error) {
	if _, round := model.RoundBase(item); round {
		return clone, revision, nil
	}

	lane := LaneOf(clone, item)
	// A lane that cannot be read fails at the read of its branch.
	if _, err := os.Stat(filepath.Join(lane, ".git")); errors.Is(err, os.ErrNotExist) {
		return clone, revision, nil
	}

	branch := "refs/heads/" + model.ItemBranch(item)
	if has, err := l.says(ctx, lane, gitRevParse, "--verify", "--quiet", branch); !has {
		return clone, revision, err
	}

	return lane, branch, nil
}

// says is saysIn with the local runner of the clones.
func (l Lanes) says(ctx context.Context, dir string, args ...string) (bool, error) {
	return saysIn(ctx, l.Clones.Local(dir), dir, args...)
}

// saysIn runs a read of git in dir that answers yes with the exit code 0 and no with the exit code 1. Each other end, also of a context that ended, is an error.
func saysIn(ctx context.Context, git proc.Runner, dir string, args ...string) (bool, error) {
	out := git.Run(proc.WithReadOnly(ctx), args)
	if out.ExitCode == 1 {
		return false, nil
	}

	err := GitExit(args[0], dir, out)

	return err == nil, err
}

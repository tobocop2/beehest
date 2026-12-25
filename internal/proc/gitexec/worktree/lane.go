package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// ErrSharedLayout is the error of a worktree that git lists under the clone of the project, with no lane of its own.
var ErrSharedLayout = errors.New("the worktree of the item is in the clone of the project and has no clone of its own")

// LaneOf returns the folder of the private clone of the item, beside the clone of the project.
func LaneOf(clone, item string) string {
	return clone + gitexec.LaneMark + model.SafeName(item)
}

// newLaneMark joins the folder of the clone of a project to the name of an item in the folder where the lane of the item is made. No lane and no clone of a
// project has such a name, because a name that SafeName makes never holds a dot.
const newLaneMark = ".new."

// refuseSharedLayout fails when the worktree dir of the item has no lane: git lists it under the clone of the project, where every lane would share its refs.
// The error names the command that removes it.
func refuseSharedLayout(clone, dir, item string) error {
	_, err := os.Lstat(LaneOf(clone, item))
	if err == nil {
		return nil
	}

	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the clone of item %s: %w", item, err)
	}

	return fmt.Errorf("%w: remove the worktree %s of item %s with git -C %s worktree remove --force %s, then run the item again", ErrSharedLayout, dir, item, clone, dir)
}

// lane returns the private clone of the item, and makes it when it is missing. The clone is a copy of the clone of the project, so it shares
// no ref and no object file with it. Its origin is the address of the project, so a fetch in a step reaches the remote as before. Each call copies the
// remote branches of the clone of the project into the lane. The config of the lane holds the setting that turns the hooks off at each call, so the git of the owner runs
// no hook from the lane, whatever a step planted there.
func (c Clones) lane(ctx context.Context, project config.Project, clone, item string) (string, error) {
	lane := LaneOf(clone, item)

	remote, err := CloneSource(project.Project, c.Forge)
	if err != nil {
		return "", err
	}

	if err := c.cut(ctx, project.Name, clone, item); err != nil {
		return "", err
	}

	if err := c.Run(ctx, lane, "remote", "set-url", "origin", remote); err != nil {
		return "", err
	}

	if err := c.Run(ctx, lane, "config", model.GitHooksKey, model.GitHooksValue); err != nil {
		return "", err
	}

	return lane, c.syncLane(ctx, clone, lane)
}

// cut makes the lane of the item, a clone of the clone of the project with a copy of each object file and no checkout, unless it is there. A lane that is
// there stays as it is. The caller holds the lock of the clone.
func (c Clones) cut(ctx context.Context, project, clone, item string) error {
	lane := LaneOf(clone, item)

	_, err := os.Stat(filepath.Join(lane, ".git"))
	if err == nil {
		return nil
	}

	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the clone %s: %w", lane, err)
	}

	return c.make(ctx, project, clone, clone+newLaneMark+model.SafeName(item), lane)
}

// make clones the clone of the project to the folder made, which no step can write, and the complete clone then takes the name lane in one rename. A folder that
// an engine left when it stopped is made again.
func (c Clones) make(ctx context.Context, project, clone, made, lane string) error {
	if err := os.RemoveAll(made); err != nil {
		return fmt.Errorf("remove the unfinished clone: %w", err)
	}

	if err := GitExit("clone", c.Repos, c.Reach(project, c.Repos, clone).Run(ctx, []string{"clone", "-q", "--no-hardlinks", "--no-checkout", clone, made})); err != nil {
		return err
	}

	if err := syscall.Rename(made, lane); err != nil {
		return fmt.Errorf("move the new clone %s to %s: %w", made, lane, err)
	}

	return nil
}

// syncLane copies the remote branches and the tags of the clone of the project into the lane over the file transport. The symbolic ref origin/HEAD stays out,
// because it names a branch that the same fetch updates.
func (c Clones) syncLane(ctx context.Context, clone, lane string) error {
	return c.Run(ctx, lane, "fetch", "-q", "--no-tags", "--no-write-fetch-head", clone, "+"+RemoteRefs+":"+RemoteRefs, "+refs/tags/*:refs/tags/*", "+refs/tags/*:refs/remotes/remote-tags/*", "^"+RemoteHead)
}

// importPushed copies the branches and the tags that the pushes of beehest sent into the remote refs of the lane, from the push repository of the project.
// A push goes out of that repository, so git sets no remote ref of the lane for it. A project with no push repository has pushed nothing.
func (c Clones) importPushed(ctx context.Context, project, lane string) error {
	_, pushed := PushRepository(c.Repos, project)

	_, err := os.Stat(filepath.Join(pushed, "config"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read the push repository %s: %w", pushed, err)
	}

	return c.Run(ctx, lane, "fetch", "-q", "--no-tags", "--no-write-fetch-head", pushed, "+refs/heads/*:refs/remotes/pushed/*", "+refs/tags/*:refs/remotes/pushed-tags/*")
}

// SyncLanes copies the remote branches and the tags of the clone of the project into each lane of the project.
func (c Clones) SyncLanes(ctx context.Context, clone string) error {
	return c.EachLane(clone, func(lane string) error { return c.syncLane(ctx, clone, lane) })
}

// EachLane runs fn for each lane of the project whose clone is clone. A lane that fn fails on stays as it is and does not stop the other lanes: an agent can
// change the config of its own lane, the engine refuses that lane, and the refusal must not block the gates and the fetches of the other items. The item of
// that lane meets the refusal at its next call in the lane, with the text of git.
func (c Clones) EachLane(clone string, fn func(lane string) error) error {
	entries, err := os.ReadDir(filepath.Dir(clone))
	if err != nil {
		return fmt.Errorf("read the folder of the clones: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), filepath.Base(clone)+gitexec.LaneMark) {
			_ = fn(filepath.Join(filepath.Dir(clone), entry.Name())) //nolint:errcheck // a lane that fails does not stop the others, see the comment of the function
		}
	}

	return nil
}

// refresh makes the clone of the project if it is missing, fetches the branch of the item into it, and returns the revision to add the worktree at.
// The branch is the base of a round item, else base when it is not empty, else the base branch of the project. A base that the remote lacks gives an error that names it.
// A round item with a start fetches nothing and returns start: the clone holds the commit that the worktree was first made at.
func (c Clones) refresh(ctx context.Context, project config.Project, clone, item, start, base string) (string, error) {
	if err := c.Clone(ctx, project, clone); err != nil {
		return "", err
	}

	branch, round := model.RoundBase(item)
	if round && start != "" {
		return start, c.holds(ctx, project, clone, item, start)
	}

	if round {
		return "origin/" + branch, c.FetchBase(ctx, project, clone, branch, item)
	}

	if base == "" {
		base = project.BaseBranch
	}

	return "origin/" + base, c.FetchBranch(ctx, project, clone, base)
}

// holds checks that the clone has the commit that the worktree of a round item was first made at. A clone that was made again, or a commit that git pruned
// after a push rewrote the base, gives an error that says so and how to go on.
func (c Clones) holds(ctx context.Context, project config.Project, clone, item, start string) error {
	if err := c.Run(proc.WithReadOnly(ctx), clone, "cat-file", "-e", start+"^{commit}"); err != nil {
		return fmt.Errorf("the clone of project %s does not hold the commit %s that the worktree of item %s was made at, so the worktree cannot be made again. "+
			"End the failed run first: beehest cancel %s. Start the item again: beehest run %s: %w", project.Name, start, item, item, item, err)
	}

	return nil
}

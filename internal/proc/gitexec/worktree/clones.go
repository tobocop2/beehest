package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// RemoteRefs are the refs of the branches of the remote, in the push repository, the clone and each lane. RemoteHead is the symbolic ref that a clone makes for the remote head.
const (
	RemoteRefs = "refs/remotes/origin/*"
	RemoteHead = "refs/remotes/origin/HEAD"

	remoteRefPrefix = "refs/remotes/origin/"
)

// ErrTimeLimit is the error of a git call that its time limit ended.
var ErrTimeLimit = errors.New("git reached its time limit")

// Push is the push repository of a project. Dir is its folder. Run runs git in it and returns what git printed.
type Push struct {
	Dir string
	Run func(ctx context.Context, args ...string) (string, error)
}

// Clones runs git in the clones of the projects under Repos, and fetches from the remote of a project into them.
type Clones struct {
	// Repos is the folder that holds the clones.
	Repos string
	// Local returns the runner of git for a folder, with the file transport only.
	Local func(dir string) proc.Runner
	// Reach returns the runner of a call in a folder that reaches the address of a remote.
	Reach func(project, dir, remote string) proc.Runner
	// Project returns the config of a named project.
	Project func(name string) (config.Project, error)
	// Forge builds the forge of a project, which names the clone URL.
	Forge func(model.Project) (forge.Forge, error)
	// Hold runs a function while it holds the lock of the clone of a project.
	Hold func(ctx context.Context, project string, fn func(clone string) error) error
	// PushCheck checks the config of the push repository before each call that reaches a remote; nil means the allow list.
	PushCheck func(ctx context.Context, dir string) error
}

// Fetch fetches every branch of the remote of the project onto refs/remotes/origin of its clone, and the tags that point into them, as git fetch origin does. It runs under the lock of the clone, and the fetch from the remote runs in the push repository.
func (c Clones) Fetch(ctx context.Context, project string) error {
	found, err := c.Project(project)
	if err != nil {
		return err
	}

	return c.Hold(ctx, project, func(clone string) error { return c.fetchAll(ctx, found, clone) })
}

// fetchAll fetches every branch from the address of the project into the push repository, then copies the branches into the clone over the file transport. Git follows the tags that point into the branches in both fetches, as it does in git fetch origin.
func (c Clones) fetchAll(ctx context.Context, project config.Project, clone string) error {
	remote, err := CloneSource(project.Project, c.Forge)
	if err != nil {
		return err
	}

	repo, err := c.Open(ctx, project.Name, remote)
	if err != nil {
		return err
	}

	if _, err := repo.Run(ctx, "fetch", "-q", "--no-write-fetch-head", remote, "+refs/heads/*:"+RemoteRefs); err != nil {
		return err
	}

	if err := c.Run(ctx, clone, "fetch", "-q", "--no-write-fetch-head", repo.Dir, "+"+RemoteRefs+":"+RemoteRefs); err != nil {
		return err
	}

	return c.SyncLanes(ctx, clone)
}

// FetchBase fetches the base branch of a round item into the clone. A base that the remote lacks gives an error that names it.
func (c Clones) FetchBase(ctx context.Context, project config.Project, clone, base, item string) error {
	if err := c.FetchBranch(ctx, project, clone, base); err != nil {
		return fmt.Errorf("fetch the base branch %q of round item %s. Push the base branch to the remote, then run the item again: %w", base, item, err)
	}

	return nil
}

// FetchBranch fetches branch from the address of the project into the push repository, which reads no setting of the clone config, and sets refs/remotes/origin/<branch> of the clone to the tip that it fetched. The clone takes the objects from the push repository over the file transport only, so no git call in the clone reaches the network. The caller holds the lock of the clone, which also covers the push repository.
func (c Clones) FetchBranch(ctx context.Context, project config.Project, clone, branch string) error {
	remote, err := CloneSource(project.Project, c.Forge)
	if err != nil {
		return err
	}

	ref := remoteRefPrefix + branch

	dir, tip, err := c.fetchRemote(ctx, project.Name, remote, branch, ref)
	if err != nil {
		return err
	}

	if err := c.Run(ctx, clone, "fetch", "-q", "--no-tags", "--no-write-fetch-head", dir, ref); err != nil {
		return err
	}

	return c.Run(ctx, clone, "update-ref", ref, tip)
}

// fetchKnown sets the ref of branch in the push repository to the tip of the remote of the project. It changes no clone and no lane. The caller holds the lock of the clone.
func (c Clones) fetchKnown(ctx context.Context, project config.Project, branch string) error {
	remote, err := CloneSource(project.Project, c.Forge)
	if err != nil {
		return err
	}

	_, _, err = c.fetchRemote(ctx, project.Name, remote, branch, remoteRefPrefix+branch)

	return err
}

// fetchRemote fetches branch from remote onto ref of the push repository of the project, and returns the repository and the commit that ref then names.
func (c Clones) fetchRemote(ctx context.Context, project, remote, branch, ref string) (dir, tip string, err error) {
	repo, err := c.Open(ctx, project, remote)
	if err != nil {
		return "", "", err
	}

	if _, err := repo.Run(ctx, "fetch", "-q", "--no-tags", "--no-write-fetch-head", remote, "+refs/heads/"+branch+":"+ref); err != nil {
		return "", "", err
	}

	tip, err = repo.Run(proc.WithReadOnly(ctx), gitRevParse, "--verify", ref+"^{commit}")

	return repo.Dir, strings.TrimSpace(tip), err
}

// Heads returns the lines of git ls-remote --heads for the address of the project, which the engine reads from the project file or the forge. The call runs in the push repository of the project, so no setting of the clone config reaches it. The caller holds the lock of the clone, as WithTree does.
func (c Clones) Heads(ctx context.Context, project string) (string, error) {
	return c.heads(ctx, project, c.Open)
}

// RemoteHeads is Heads for a caller that does not hold the lock of the clone. It takes the lock to open the push repository, and the read of the remote holds none.
func (c Clones) RemoteHeads(ctx context.Context, project string) (string, error) {
	return c.heads(ctx, project, c.OpenLocked)
}

// heads reads the branches of the remote in the push repository that open returns.
func (c Clones) heads(ctx context.Context, project string, open func(ctx context.Context, project, remote string) (Push, error)) (string, error) {
	found, err := c.Project(project)
	if err != nil {
		return "", err
	}

	remote, err := CloneSource(found.Project, c.Forge)
	if err != nil {
		return "", err
	}

	repo, err := open(ctx, project, remote)
	if err != nil {
		return "", err
	}

	return repo.Run(proc.WithReadOnly(ctx), "ls-remote", "--heads", remote)
}

// BaseTip reads the commit that branch names at remote, the address of the project, with git ls-remote in the push repository. The runner is the one that Reach picks, so no setting of the clone config reaches the read, and a project with credentials reads as its writer. The read holds no lock, so the gates of one project do not wait on each other for the latency of the source.
func (c Clones) BaseTip(ctx context.Context, project, remote, branch string) (string, error) {
	repo, err := c.OpenLocked(ctx, project, remote)
	if err != nil {
		return "", err
	}

	listing, err := repo.Run(proc.WithReadOnly(ctx), "ls-remote", "--", remote, gitexec.TipRef(branch))
	if err != nil {
		return "", err
	}

	return gitexec.TipOf(listing, remote, branch)
}

// FetchCommit fetches the commit sha by its id from remote into the push repository, then copies it into the clone over the file transport, as FetchBranch does. A source that speaks protocol version 2 serves any commit it holds by its id.
func (c Clones) FetchCommit(ctx context.Context, project, remote, sha string) error {
	return c.InPush(ctx, project, remote, func(clone string, repo Push) error {
		if _, err := repo.Run(ctx, "fetch", "-q", "--no-tags", "--no-write-fetch-head", "--", remote, sha); err != nil {
			return fmt.Errorf("a fetch by id needs a source that serves a commit by its id (git protocol version 2); if the base moved since the read, run again: %w", err)
		}

		if err := c.Run(ctx, clone, "fetch", "-q", "--no-tags", "--no-write-fetch-head", repo.Dir, sha); err != nil {
			return err
		}

		// A gate reads the commit in the lane of its item, so each lane takes it too.
		return c.EachLane(clone, func(lane string) error {
			return c.Run(ctx, lane, "fetch", "-q", "--no-tags", "--no-write-fetch-head", repo.Dir, sha)
		})
	})
}

// Clone makes the clone of the repository of the project in dir, unless it is there. The clone comes from the source of the project, or else from its forge.
func (c Clones) Clone(ctx context.Context, project config.Project, dir string) error {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	if err == nil {
		return nil
	}

	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the clone of project %s: %w", project.Name, err)
	}

	remote, err := CloneSource(project.Project, c.Forge)
	if err != nil {
		return err
	}

	return GitExit("clone", c.Repos, c.Reach(project.Name, c.Repos, remote).Run(ctx, []string{"clone", remote, dir}))
}

// CloneSource returns what git clones the repository of the project from: its source when the project sets one, else the clone URL of its forge. A project with neither gets the error of the forge, which matches forge.ErrNoForge.
func CloneSource(project model.Project, forges func(model.Project) (forge.Forge, error)) (string, error) {
	if project.Source != "" {
		return project.Source, nil
	}

	remote, err := forges(project)
	if err != nil {
		return "", err
	}

	return remote.CloneURL(), nil
}

// Run runs git with args in dir and returns an error that carries what git printed when it fails.
func (c Clones) Run(ctx context.Context, dir string, args ...string) error {
	out := c.Local(dir).Run(ctx, args)
	return GitExit(args[0], dir, out)
}

// GitExit returns nil when git exited with code 0, and an error that carries what git printed when it did not. The error of a call that its time limit ended matches ErrTimeLimit.
func GitExit(name, dir string, out model.CommandResult) error {
	if out.TimedOut {
		return fmt.Errorf("git %s in %s: %w: %s", name, dir, ErrTimeLimit, strings.TrimSpace(out.Stderr))
	}

	if out.ExitCode != 0 {
		return fmt.Errorf("git %s in %s exited with code %d: %s", name, dir, out.ExitCode, strings.TrimSpace(out.Stderr))
	}

	return nil
}

// Git returns the runner of the engine for git in a clone or a worktree, pinned to the repository that the records of the clones name.
func (c Clones) Git(dir string) proc.Runner { //nolint:ireturn // the trees contract of the engine returns the interface
	return c.Local(dir)
}

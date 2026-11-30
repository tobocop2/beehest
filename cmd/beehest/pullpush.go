package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

var errNoCloneToPush = errors.New("the project has no clone to push from")

// Push pushes head to branch on the remote of the project, from the engine process. The head is first copied from the clone into the push repository of
// the project, which only the engine writes, by git upload-pack under the sandbox enforcer of the project with read on the clone folder and the system folders. The push then
// runs in that repository, with the hooks off, to the address that the engine read from the project file or the forge, never a remote name.
// With expect, the push carries a lease on the branch; with no expect, git takes only a new branch or a fast forward. Git checks no lease when the branch
// is already at head and exits 0, so a replay after the push landed passes. A project with no source and no forge is an error: such a project pushes nothing.
func (p pulls) Push(ctx context.Context, project, item, branch, head, expect string) error {
	remote, err := p.pushRemote(project)
	if err != nil {
		return err
	}

	dir, err := p.copyHead(ctx, project, item, branch, head)
	if err != nil {
		return fmt.Errorf("push %s to the branch %s for item %s: %w", head, branch, item, err)
	}

	out := p.pusher(project, dir, remote).Run(ctx, pushArgs(remote, branch, head, expect))
	if out.ExitCode == 0 {
		return nil
	}

	return fmt.Errorf("push %s to the branch %s of %s for item %s: git exited with code %d: %s. Read the branch on the remote: a branch that moved since the last push of the run stops the item",
		head, branch, remote, item, out.ExitCode, strings.TrimSpace(out.Stderr))
}

// pusher returns the git runner that pushes from the push repository dir to the address remote: the writer of the project when it has credentials, else the
// runner of the owner (see writers.git).
func (p pulls) pusher(project, dir, remote string) proc.Runner { //nolint:ireturn // both runners are the interface of the push
	return checkedPush{git: p.writers.git(p.projects, project, dir, remote, nil, pushEnv(dir), "GIT_DIR="+dir), dir: dir, check: p.trees.pushCheck}
}

// checkedPush runs a call from the push repository dir only when check accepts the config of that repository; a nil check refuses a key outside the allow list.
type checkedPush struct {
	git   proc.Runner
	dir   string
	check func(ctx context.Context, dir string) error
}

// Run refuses the call when the config of the push repository holds a setting outside the allow list, and runs it otherwise.
func (c checkedPush) Run(ctx context.Context, args []string) model.CommandResult {
	check := c.check
	if check == nil {
		check = func(ctx context.Context, dir string) error { return gitexec.CheckBare(ctx, dir, proc.DefaultTimeout) }
	}

	if err := check(ctx, c.dir); err != nil {
		return model.CommandResult{ExitCode: 1, Stderr: err.Error(), SetupErr: err}
	}

	return c.git.Run(ctx, args)
}

// pushRemote returns the address that the clone of the project came from: its source, or else the clone address of its forge. A project with neither is an error.
func (p pulls) pushRemote(project string) (string, error) {
	found, err := p.projectOf(project)
	if err != nil {
		return "", err
	}

	return worktree.CloneSource(found.Project, p.forge)
}

// headCopy is what the copy of a head needs: the enforcer that a sandbox_enforcer value names, and the path of this program, which git runs as upload-pack.
type headCopy struct {
	enforcer   func(name string) (sandbox.Enforcer, error)
	executable func() (string, error)
}

// newHeadCopy returns the copy with the enforcers of this machine and this program.
func newHeadCopy() headCopy {
	return headCopy{enforcer: gitreads.ChooseEnforcer, executable: os.Executable}
}

// copyHead fetches head from the lane of the item onto refs/heads/branch of the push repository of the project, under the lock of the clone, and
// returns the repository. The repository is made on the first copy and kept, so a later copy fetches only the new objects.
func (p pulls) copyHead(ctx context.Context, project, item, branch, head string) (string, error) {
	folder, program, err := p.copySource(project, item)
	if err != nil {
		return "", err
	}

	root, dir := pushRepository(p.trees.repos, project)

	err = cloneLock{repos: p.trees.repos}.hold(ctx, project, func(string) error { return fetchHead(ctx, root, dir, folder, program, branch, head) })

	return dir, err
}

// copySource returns the lane folder of the item with its links resolved, and the upload-pack program that reads it under the enforcer of the project.
// The lane holds the commits of the item, and it holds its objects as files of its own, so the copy refuses no list of other object stores.
// A machine where no enforcer runs, and an item with no lane, are errors.
func (p pulls) copySource(project, item string) (folder, program string, err error) {
	enforcer, err := p.copier.enforcer(p.projects[project].SandboxEnforcer)
	if err != nil {
		return "", "", fmt.Errorf("the push copies the head from the clone under the sandbox, and %w. Set sandbox_enforcer to an enforcer that runs on this machine", err)
	}

	folder, err = filepath.EvalSymlinks(laneOf(filepath.Join(p.trees.repos, model.SafeName(project)), item))
	if err != nil {
		return "", "", fmt.Errorf("%w: item %s of project %s: %w", errNoCloneToPush, item, project, err)
	}

	self, err := p.copier.executable()
	if err != nil {
		return "", "", fmt.Errorf("find the beehest program, which copies the head from the clone: %w", err)
	}

	return folder, gitreads.UploadPackProgram(self, enforcer.Name(), folder), nil
}

// pushRepository returns the owner-only folder of the push repositories, beside the repos folder, and the push repository of the project in it.
func pushRepository(repos, project string) (root, dir string) {
	root = filepath.Join(filepath.Dir(repos), "push")

	return root, filepath.Join(root, model.SafeName(project)+".git")
}

// openPushRepository makes the push repository dir in the owner-only folder root with git when it is missing, with no template and so no hooks.
func openPushRepository(ctx context.Context, git proc.Runner, root, dir string) error {
	if err := os.MkdirAll(dir, ownerOnly); err != nil {
		return fmt.Errorf("make the push repository: %w", err)
	}

	if err := fstree.TrustedRoot(root, os.Getuid()); err != nil {
		return fmt.Errorf("the folder of the push repositories: %w", err)
	}

	return worktree.GitExit("init", dir, git.Run(ctx, []string{"init", "-q", "--bare", "--template=", dir}))
}

// fetchHead opens the push repository dir in root and fetches head from the clone folder onto refs/heads/branch with program as git upload-pack.
func fetchHead(ctx context.Context, root, dir, folder, program, branch, head string) error {
	git := pushLocal(dir)
	if err := openPushRepository(ctx, git, root, dir); err != nil {
		return err
	}

	out := git.Run(ctx, []string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", "--upload-pack=" + program, folder, "+" + head + ":refs/heads/" + branch})
	if out.ExitCode != 0 {
		return fmt.Errorf("copy %s from the clone: git exited with code %d: %s. The copy reads only the clone folder, so a head that needs an object from outside the clone, "+
			"through a list of other object stores or a link, is refused", head, out.ExitCode, strings.TrimSpace(out.Stderr))
	}

	return nil
}

// pushEnv returns the environment of a git call in the push repository dir: no prompt for a password, and GIT_DIR names the repository, so git does not
// look for one in a parent folder.
func pushEnv(dir string) []string {
	return []string{noPromptEnv, "GIT_DIR=" + dir}
}

// pushLocal runs git in the push repository dir with the hooks off and the file transport only: the copy of a head reads the clone folder and no remote.
func pushLocal(dir string) gitexec.Runner {
	runner := gitexec.New(dir, proc.DefaultTimeout)
	runner.Env = pushEnv(dir)

	return runner
}

// pushArgs returns the git arguments that push head to the branch at remote: with --force-with-lease=<ref>:<expect> when expect is set, and as a plain
// push, which takes only a new branch or a fast forward, when it is empty.
func pushArgs(remote, branch, head, expect string) []string {
	ref := "refs/heads/" + branch

	args := []string{"push", "--no-verify"}
	if expect != "" {
		args = append(args, "--force-with-lease="+ref+":"+expect)
	}

	return append(args, remote, head+":"+ref)
}

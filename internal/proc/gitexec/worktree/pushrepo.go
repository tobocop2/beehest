package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// ErrNoCloneToPush is the error of a push for an item that has no lane.
var ErrNoCloneToPush = errors.New("the project has no clone to push from")

// ownerOnly is the mode of the folder of the push repositories.
const ownerOnly = 0o700

// headRefPrefix and tagRefPrefix start the name of a branch and of a tag.
const (
	headRefPrefix = "refs/heads/"
	tagRefPrefix  = "refs/tags/"
)

// NoPromptEnv is the git setting that fails a call that would ask for a password.
const NoPromptEnv = "GIT_TERMINAL_PROMPT=0"

// Pusher pushes a head from the lane of an item to a branch on the remote of a project, from the engine process. Clones holds the clone folders, the clone lock, the project and its forge. Writer returns the git runner that pushes from the push repository dir to the address remote. Enforcer returns the name of the enforcer that the sandbox_enforcer value of a project names. Program returns the upload-pack program that reads the folder under that enforcer. Lane returns the folder of the lane of an item in a clone.
type Pusher struct {
	Clones   Clones
	Writer   func(project, dir, remote string) proc.Runner
	Enforcer func(project string) (string, error)
	Program  func(enforcer, folder string) (string, error)
	Lane     func(clone, item string) string
}

// Push pushes head to branch on the remote of the project, from the engine process. The head is first copied from the clone into the push repository of the project, which only the engine writes, by git upload-pack under the sandbox enforcer of the project with read on the clone folder and the system folders. The push then runs in that repository, with the hooks off, to the address that the engine read from the project file or the forge, never a remote name. With expect, the push carries a lease on the branch; with no expect, git takes only a new branch or a fast forward. Git checks no lease when the branch is already at head and exits 0, so a replay after the push landed passes. A project with no source and no forge is an error: such a project pushes nothing.
func (p Pusher) Push(ctx context.Context, project, item, branch, head, expect string) error {
	return p.push(ctx, project, item, head, refPush{
		noun:  "the branch " + branch,
		hint:  "Read the branch on the remote: a branch that moved since the last push of the run stops the item",
		stage: func(ctx context.Context) (string, error) { return p.CopyHead(ctx, project, item, branch, head) },
		args:  func(remote string) []string { return PushArgs(remote, branch, head, expect) },
	})
}

// PushTag pushes head to the lightweight tag on the remote of the project, from the engine process, by the path of Push: the copy of the head, the allow list of the push repository and the credential of the project. The push never forces: git refuses to move a tag, and takes a tag that is at head already with no error, so a replay after the push landed passes. A tag at another commit is an error and the tag on the remote stays.
func (p Pusher) PushTag(ctx context.Context, project, item, tag, head string) error {
	return p.push(ctx, project, item, head, refPush{
		noun: "the tag " + tag,
		hint: "A tag never moves: push another tag",
		stage: func(ctx context.Context) (string, error) {
			return p.copyRef(ctx, project, item, tagRefPrefix+tag, head)
		},
		args: func(remote string) []string { return PushTagArgs(remote, tag, head) },
	})
}

// refPush is one push of a head to a ref of the remote: noun names the ref in an error, hint tells the reader what to do after a refusal, stage puts the head in the push repository and returns it, and args returns the git arguments of the push to the address remote.
type refPush struct {
	noun  string
	hint  string
	stage func(ctx context.Context) (dir string, err error)
	args  func(remote string) []string
}

// push copies head into the push repository of the project and runs the push that r describes from it.
func (p Pusher) push(ctx context.Context, project, item, head string, r refPush) error {
	remote, err := p.pushRemote(project)
	if err != nil {
		return err
	}

	dir, err := r.stage(ctx)
	if err != nil {
		return fmt.Errorf("push %s to %s for item %s: %w", head, r.noun, item, err)
	}

	out := p.pusher(project, dir, remote).Run(ctx, r.args(remote))
	if out.ExitCode == 0 {
		return nil
	}

	return fmt.Errorf("push %s to %s of %s for item %s: git exited with code %d: %s. %s", head, r.noun, remote, item, out.ExitCode, strings.TrimSpace(out.Stderr), r.hint)
}

// pusher returns the git runner that pushes from the push repository dir to the address remote: the writer of the project when it has credentials, else the runner of the owner.
func (p Pusher) pusher(project, dir, remote string) proc.Runner { //nolint:ireturn // both runners are the interface of the push
	return CheckedPush{Git: p.Writer(project, dir, remote), Dir: dir, Check: p.Clones.PushCheck}
}

// CheckedPush runs a call from the push repository Dir only when Check accepts the config of that repository; a nil Check refuses a key outside the allow list.
type CheckedPush struct {
	Git   proc.Runner
	Dir   string
	Check func(ctx context.Context, dir string) error
}

// Run refuses the call when the config of the push repository holds a setting outside the allow list, and runs it otherwise.
func (c CheckedPush) Run(ctx context.Context, args []string) model.CommandResult {
	check := c.Check
	if check == nil {
		check = func(ctx context.Context, dir string) error { return gitexec.CheckBare(ctx, dir, proc.DefaultTimeout) }
	}

	if err := check(ctx, c.Dir); err != nil {
		return model.CommandResult{ExitCode: 1, Stderr: err.Error(), SetupErr: err}
	}

	return c.Git.Run(ctx, args)
}

// pushRemote returns the address that the clone of the project came from: its source, or else the clone address of its forge. A project with neither is an error.
func (p Pusher) pushRemote(project string) (string, error) {
	found, err := p.Clones.Project(project)
	if err != nil {
		return "", err
	}

	return CloneSource(found.Project, p.Clones.Forge)
}

// CopyHead fetches head from the lane of the item onto refs/heads/branch of the push repository of the project, under the lock of the clone, and returns the repository. The repository is made on the first copy and kept, so a later copy fetches only the new objects.
func (p Pusher) CopyHead(ctx context.Context, project, item, branch, head string) (string, error) {
	return p.copyRef(ctx, project, item, headRefPrefix+branch, head)
}

// copyRef fetches head from the lane of the item onto ref of the push repository of the project, under the lock of the clone, and returns the repository.
func (p Pusher) copyRef(ctx context.Context, project, item, ref, head string) (string, error) {
	folder, program, err := p.CopySource(project, item)
	if err != nil {
		return "", err
	}

	root, dir := PushRepository(p.Clones.Repos, project)

	err = p.Clones.Hold(ctx, project, func(string) error { return fetchRef(ctx, root, dir, folder, program, ref, head) })

	return dir, err
}

// CopySource returns the lane folder of the item with its links resolved, and the upload-pack program that reads it under the enforcer of the project. The lane holds the commits of the item, and it holds its objects as files of its own, so the copy refuses no list of other object stores. A machine where no enforcer runs, and an item with no lane, are errors.
func (p Pusher) CopySource(project, item string) (folder, program string, err error) {
	enforcer, err := p.Enforcer(project)
	if err != nil {
		return "", "", fmt.Errorf("the push copies the head from the clone under the sandbox, and %w. Set sandbox_enforcer to an enforcer that runs on this machine", err)
	}

	folder, err = filepath.EvalSymlinks(p.Lane(filepath.Join(p.Clones.Repos, model.SafeName(project)), item))
	if err != nil {
		return "", "", fmt.Errorf("%w: item %s of project %s: %w", ErrNoCloneToPush, item, project, err)
	}

	program, err = p.Program(enforcer, folder)
	if err != nil {
		return "", "", fmt.Errorf("find the beehest program, which copies the head from the clone: %w", err)
	}

	return folder, program, nil
}

// PushRepository returns the owner-only folder of the push repositories, beside the repos folder, and the push repository of the project in it.
func PushRepository(repos, project string) (root, dir string) {
	root = filepath.Join(filepath.Dir(repos), "push")

	return root, filepath.Join(root, model.SafeName(project)+".git")
}

// OpenPushRepository makes the push repository dir in the owner-only folder root with git when it has no config file, with no template and so no hooks. A repository that has a config file is read through git and refused when it is damaged.
func OpenPushRepository(ctx context.Context, git proc.Runner, root, dir string) error {
	if err := os.MkdirAll(dir, ownerOnly); err != nil {
		return fmt.Errorf("make the push repository: %w", err)
	}

	if err := fstree.TrustedRoot(root, os.Getuid()); err != nil {
		return fmt.Errorf("the folder of the push repositories: %w", err)
	}

	_, err := os.Stat(filepath.Join(dir, "config"))
	if err == nil {
		return readPushRepository(ctx, git, dir)
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the config of the push repository %s: %w", dir, err)
	}

	return GitExit("init", dir, git.Run(ctx, []string{"init", "-q", "--bare", "--template=", dir}))
}

// readPushRepository reads the existing push repository dir through git, which refuses a folder with no HEAD or no objects, and returns that refusal as a damaged repository.
func readPushRepository(ctx context.Context, git proc.Runner, dir string) error {
	out := git.Run(proc.WithReadOnly(ctx), []string{"--git-dir=" + dir, gitRevParse, "--git-dir"})
	if out.SetupErr == nil && out.ExitCode != 0 {
		return fmt.Errorf("the push repository %s is damaged: git %s exited with code %d: %s. Remove the folder %s, and the next open creates it again",
			dir, gitRevParse, out.ExitCode, strings.TrimSpace(out.Stderr), dir)
	}

	return GitExit(gitRevParse, dir, out)
}

// FetchHead opens the push repository dir in root and fetches head from the clone folder onto refs/heads/branch with program as git upload-pack.
func FetchHead(ctx context.Context, root, dir, folder, program, branch, head string) error {
	return fetchRef(ctx, root, dir, folder, program, headRefPrefix+branch, head)
}

// fetchRef opens the push repository dir in root and fetches head from the clone folder onto ref with program as git upload-pack. Git refuses a ref name that is not valid, so a name with a colon, two dots or a space writes no ref.
func fetchRef(ctx context.Context, root, dir, folder, program, ref, head string) error {
	return copyFrom(ctx, root, dir, folder, program, head, "+"+head+":"+ref)
}

// copyCommits opens the push repository dir in root and copies the commits from the clone folder into it, with program as git upload-pack. It writes no ref.
func copyCommits(ctx context.Context, root, dir, folder, program string, commits ...string) error {
	return copyFrom(ctx, root, dir, folder, program, strings.Join(commits, " and "), commits...)
}

// copyFrom opens the push repository dir in root and fetches the refspecs from the clone folder with program as git upload-pack. what names the commits in an error.
func copyFrom(ctx context.Context, root, dir, folder, program, what string, refspecs ...string) error {
	git := PushLocal(dir)
	if err := OpenPushRepository(ctx, git, root, dir); err != nil {
		return err
	}

	out := git.Run(ctx, append([]string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", "--upload-pack=" + program, folder}, refspecs...))
	if out.ExitCode != 0 {
		return fmt.Errorf("copy %s from the clone: git exited with code %d: %s. The copy reads only the clone folder, so a head that needs an object from outside the clone, "+
			"through a list of other object stores or a link, is refused", what, out.ExitCode, strings.TrimSpace(out.Stderr))
	}

	return nil
}

// PushEnv returns the environment of a git call in the push repository dir: no prompt for a password, and GIT_DIR names the repository, so git does not look for one in a parent folder.
func PushEnv(dir string) []string {
	return []string{NoPromptEnv, "GIT_DIR=" + dir}
}

// PushLocal runs git in the push repository dir with the hooks off and the file transport only: the copy of a head reads the clone folder and no remote.
func PushLocal(dir string) gitexec.Runner {
	runner := gitexec.New(dir, proc.DefaultTimeout)
	runner.Env = PushEnv(dir)

	return runner
}

// PushArgs returns the git arguments that push head to the branch at remote: with --force-with-lease=<ref>:<expect> when expect is set, and as a plain push, which takes only a new branch or a fast forward, when it is empty.
func PushArgs(remote, branch, head, expect string) []string {
	ref := headRefPrefix + branch

	args := []string{"push", "--no-verify"}
	if expect != "" {
		args = append(args, "--force-with-lease="+ref+":"+expect)
	}

	return append(args, remote, head+":"+ref)
}

// PushTagArgs returns the git arguments that push head to the tag at remote. They carry no force, no lease and no plus: git refuses a tag that holds another commit, and passes a tag that holds head.
func PushTagArgs(remote, tag, head string) []string {
	return []string{"push", "--no-verify", remote, head + ":" + tagRefPrefix + tag}
}

// InPush runs fn with the clone and the push repository of the project, under the lock of the clone.
func (c Clones) InPush(ctx context.Context, project, remote string, fn func(clone string, repo Push) error) error {
	return c.Hold(ctx, project, func(clone string) error {
		repo, err := c.Open(ctx, project, remote)
		if err != nil {
			return err
		}

		return fn(clone, repo)
	})
}

// OpenLocked makes the push repository of the project under the lock of the clone, and gives the lock back before the caller reaches the remote. A call that only reads the remote does not touch the clone or the objects of the push repository, so it needs no lock.
func (c Clones) OpenLocked(ctx context.Context, project, remote string) (repo Push, err error) {
	err = c.Hold(ctx, project, func(string) error {
		repo, err = c.Open(ctx, project, remote)

		return err
	})

	return repo, err
}

// Open makes the push repository of the project when it is missing and returns it. The caller holds the lock of the clone, which also covers the push repository.
func (c Clones) Open(ctx context.Context, project, remote string) (Push, error) {
	root, dir := PushRepository(c.Repos, project)
	git := CheckedPush{Git: c.Reach(project, dir, remote), Dir: dir, Check: c.PushCheck}
	repo := Push{Dir: dir, Run: func(ctx context.Context, args ...string) (string, error) {
		out := git.Run(ctx, append([]string{"--git-dir=" + dir}, args...))

		return out.Stdout, GitExit(args[0], dir, out)
	}}

	return repo, OpenPushRepository(ctx, git, root, dir)
}

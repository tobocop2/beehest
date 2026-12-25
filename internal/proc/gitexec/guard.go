package gitexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/internal/gitbin"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// LaneMark joins the folder of the clone of a project to the name of an item in the folder of the lane. A name that SafeName makes never holds a dot, so
// no project clone and no lock file of a clone has the name of a lane.
const LaneMark = ".lane."

// worktreeCommand is the git command that changes the worktrees of a repository.
const worktreeCommand = "worktree"

// errNoGuard is the refusal of a guard that nothing built.
var errNoGuard = errors.New("no sandbox was chosen for git")

// Guard confines the local git calls of the engine. A call writes the clone, the work folder and the folder of a new worktree, and it has no network.
// The zero Guard refuses each call.
type Guard struct {
	tools   func(ctx context.Context) (gitreads.Tools, error)
	off     func(project string) bool
	folders *Folders
}

// NewGuard returns the guard that starts the git of tools under the enforcer of tools. off reports whether the project with a folder name has its sandbox
// off: git runs there with no enforcer when tools gives an error, and always in the folder of a project with no clone. In every other project the call is
// refused. folders holds the git folders of the projects with no clone, and a guard for such a project needs it.
func NewGuard(tools func(ctx context.Context) (gitreads.Tools, error), off func(project string) bool, folders *Folders) Guard {
	return Guard{tools: tools, off: off, folders: folders}
}

// KeepGitFolder keeps folder as the git folder of the project folder dir, for every guard that shares the folders of this one.
func (g Guard) KeepGitFolder(dir, folder string) {
	if tree, err := filepath.EvalSymlinks(dir); err == nil && g.folders != nil {
		g.folders.Keep(tree, folder)
	}
}

// toolsOf returns the tools for a call of the project, or no tools for a call that runs with no enforcer.
func (g Guard) toolsOf(ctx context.Context, project string) (gitreads.Tools, error) {
	if g.tools == nil {
		return gitreads.Tools{}, errNoGuard
	}

	found, err := g.tools(ctx)
	if err == nil {
		return found, nil
	}

	if g.off(project) {
		return gitreads.Tools{}, nil
	}

	return gitreads.Tools{}, fmt.Errorf("git does not start with no sandbox: %w. Set sandbox = \"off\" in the project to run it with no sandbox", err)
}

// projectOf returns the folder name of the project whose clone or lane holds repo.
func projectOf(repo Repository) string {
	project, _, _ := strings.Cut(filepath.Base(filepath.Dir(repo.CommonDir)), LaneMark)

	return project
}

// call is one git call of a guarded runner. The zero tools start git as it is.
type call struct {
	git   proc.ExecRunner
	tools gitreads.Tools
	// clone is the folder of the clone, or "" for a project with no clone.
	clone string
	// write lists the folders that each command of the call writes.
	write []string
	// read lists more folders that each command of the call reads.
	read []string
}

// callOf returns the call that spec starts in the folder of the runner. A folder of a clone that is a link is refused.
func (r Runner) callOf(ctx context.Context, spec proc.ExecRunner) (call, error) {
	if r.repo == (Repository{}) {
		return r.folderCall(ctx, spec)
	}

	tools, err := r.guard.toolsOf(ctx, r.project)
	if err != nil {
		return call{}, err
	}

	tree, err := sandbox.ExactPath(spec.Dir)
	if err != nil {
		return call{}, err
	}

	clone, err := sandbox.ExactPath(filepath.Dir(r.repo.CommonDir))

	return call{git: spec, tools: tools, clone: clone, write: []string{tree, clone}}, err
}

// do runs git with args. The engine takes its part of the worktree commands that change a folder outside the clone and the work folder.
func (c call) do(ctx context.Context, args []string) model.CommandResult {
	if len(args) < 2 || args[0] != worktreeCommand {
		return c.run(ctx, args)
	}

	switch args[1] {
	case "add":
		return c.add(ctx, args)
	case "move":
		return c.move(args[2:])
	case "remove":
		return c.remove(ctx, args)
	case "prune":
		return c.prune(ctx)
	}

	return c.run(ctx, args)
}

// run runs git with args, and lets it write more on top of the folders of the call. The automatic clean-up of git drops no record of a worktree, because an
// enforcer can hide the folder of a live one: prune does it.
func (c call) run(ctx context.Context, args []string, more ...string) model.CommandResult {
	if c.tools.Enforcer == nil {
		return gitbin.Run(ctx, c.git, gitbin.Args(args))
	}

	plan := sandbox.Plan{
		Read:         slices.Concat(sandbox.SystemRead(), c.tools.Git.Reads, c.tools.Git.Shared, c.read, namedPaths(args)),
		Write:        slices.Concat([]string{os.DevNull}, c.write, more),
		CloseNetwork: true,
	}

	spec := c.git
	spec.Starter = func(ctx context.Context, cmd *exec.Cmd) (*exec.Cmd, error) {
		return c.tools.Enforcer.Start(ctx, plan, 0, sandbox.Command{
			Argv: append([]string{c.tools.Git.Binary}, cmd.Args[1:]...), Dir: cmd.Dir, Env: cmd.Env, Stdin: cmd.Stdin, Stdout: cmd.Stdout, Stderr: cmd.Stderr,
		})
	}

	return gitbin.Run(ctx, spec, append([]string{"-c", "gc.worktreePruneExpire=never"}, gitbin.Args(args)...))
}

// namedPaths returns each absolute path in args, also the value of an option, and the path that it leads to: git reads the files and repositories that the
// engine names.
func namedPaths(args []string) []string {
	var paths []string

	for _, word := range args {
		if option, value, found := strings.Cut(word, "="); found && strings.HasPrefix(option, "-") {
			word = value
		}

		if !filepath.IsAbs(word) {
			continue
		}

		paths = append(paths, word)

		if target, err := filepath.EvalSymlinks(word); err == nil && target != word {
			paths = append(paths, target)
		}
	}

	return paths
}

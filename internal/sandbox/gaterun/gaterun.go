// Package gaterun runs the gate commands of a project under its sandbox enforcer, in a disposable copy of the work folder.
package gaterun

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Settle gives the output and the code of a gate command after its test reports are carried to the real folder.
type Settle func(out string, code int) (string, int)

// Policy is what the plan of a gate needs of the entry point: the rules that name the paths to deny, read and write, and the reads of the git of a project.
type Policy struct {
	// Source returns the clone that a disposable copy is made from, with its lock and the git of its project.
	Source func(hold worktree.UnderLock, git worktree.ProjectGit) worktree.Source
	// RepositoryOf tells for the projects whether a project has a git repository.
	RepositoryOf func(projects map[string]config.Project) func(string) bool
	// SharedGitDirs returns the git folders that the clone of dir shares.
	SharedGitDirs func(found gitexec.Repositories, dir string) []string
	// CredentialPaths returns the paths of the credentials of the owner and the extra paths to deny.
	CredentialPaths func(home, configDir string, extra []string) []string
	// WithSocket adds the SSH agent socket to the paths to deny.
	WithSocket func(deny []string, socket string) []string
	// SocketOf returns the SSH agent socket that env names.
	SocketOf func(env []string) string
	// ExpandAll expands the home folder in each path.
	ExpandAll func(paths []string, home string) []string
	// ReadNote returns the reason that a sandbox_read path is refused, or "". projects are all projects of the config.
	ReadNote func(projects map[string]config.Project, read []string, home string, deny []string) string
	// WritablePaths returns the gate_allow_write paths that may be written, or the reason that one is refused.
	WritablePaths func(paths []string, home, dir string, closed []string) ([]string, string)
	// CommonOf returns the common git folder of a work folder.
	CommonOf func(repo gitexec.Repository) []string
	// ClosedPaths returns the paths of dir that no gate_allow_write path may reach.
	ClosedPaths func(ctx context.Context, git gitexec.Runner, dir, home string) ([]string, error)
	// WithoutSocket returns env without the SSH agent.
	WithoutSocket func(env []string) []string
	// GitIdentity returns the identity that git of the engine commits with.
	GitIdentity func(ctx context.Context, git gitexec.Runner) agent.GitIdentity
	// StartCarry reads the test reports of the copy before the command runs, and returns the call that carries them out after it.
	StartCarry func(patterns []string, from, to string) (Settle, error)
}

// Sandbox runs the gate commands of the projects that have their sandbox on and build here under the enforcer that the project asks for.
type Sandbox struct {
	Projects map[string]config.Project
	// Enforcer returns the enforcer for the sandbox_enforcer value of a project.
	Enforcer func(name string) (sandbox.Enforcer, error)
	Home     func() (string, error)
	// Environ is the environment of beehest. A command gets the short list of a command step from it, and a gate also the gate_env variables of its project.
	Environ []string
	// Clones is the lock of the clone of each project. The gate adds, lists and removes the worktree of its copy under it.
	Clones worktree.CloneLock
	// Git confines the git calls that make, read and forget a copy.
	Git gitexec.Guard
	// Folders is the set of the folders that the engine made. The engine builds one set, and a second set on one root removes the live folders of the first.
	Folders *fstree.Folders
	// ownGit is true for a command call: git reads the identity of the engine in place of the config file of the owner, which the plan closes.
	ownGit bool
	// call is true for a command call, which is no gate.
	call bool
	// keep is the most bytes of output that a command holds, or zero for model.OutputLimit. The project gate reads the end of an output only.
	keep int
	// Developer is the developer folder of Apple that the engine found at start, or "" when it found none. A gate plan reads it, and the command env names it.
	Developer string
	// Scoped says whether a command runs in a systemd user scope, which stops the processes that the command leaves behind. Nil means that no command does.
	Scoped func() bool
	// Judge gives the output and the code of a command that ran, while its temporary folder is still there. Nil keeps both.
	Judge  func(ctx context.Context, out string, code int) (string, int)
	Policy Policy
}

// Asked returns the sandbox for a command call whose keyword is box: the network list of the call replaces gate_network of the project, and gate_env does not
// apply, because the call names its own variables. A nil box is a gate, which keeps the lists of the project.
func (g Sandbox) Asked(project string, box *model.Sandbox) Sandbox {
	if box == nil {
		return g
	}

	found := g.Projects[project]
	found.GateNetwork, found.GateEnv = slices.Clone(box.Network), nil

	g.Projects = maps.Clone(g.Projects)
	g.Projects[project] = found
	g.ownGit, g.call = true, true

	return g
}

// Applies says whether a gate of the project runs under the sandbox on this machine: the project has the sandbox on and the gate runs here.
func (g Sandbox) Applies(project string, program bool) bool {
	return config.GateRefused(g.Projects[project].Project, program)
}

// Run runs argv in dir under the plan of the project and returns what it printed and its exit code. The first line of the output is the plan,
// so the report of the gate step records it. The gate command ran no code when the code is model.SandboxFailed and the first words are "beehest sandbox".
func (g Sandbox) Run(ctx context.Context, project, dir string, argv, env []string, limit time.Duration) (out string, code int) {
	return g.runAt(ctx, project, folder{path: dir}, argv, env, limit)
}

// RunGate is Run for the command of a step of the project gate: the files that the command writes below a report glob of the project in the copy of the work
// folder are carried to the real folder, where the gate reads them.
func (g Sandbox) RunGate(ctx context.Context, project, dir string, argv, env []string, limit time.Duration) (out string, code int) {
	g.keep = model.ReportLimit

	return g.runAt(ctx, project, folder{path: dir, reports: g.Projects[project].ReportGlobs()}, argv, env, limit)
}

// RunJob is Run for the job of a gate_program in the empty folder root that beehest made. The job clones the head from the repository at from, so the plan
// also lets it read that repository, its shared git folders and the source of the project when that is a folder.
func (g Sandbox) RunJob(ctx context.Context, project, from, root string, argv, env []string, limit time.Duration) (out string, code int) {
	g.ownGit, g.keep = true, model.ReportLimit

	return g.runAt(ctx, project, folder{path: root, own: true, readFrom: from}, argv, env, limit)
}

// folder is the folder that a gate command works in. own is true for an empty folder that beehest made for the command: the command may write it. A folder
// that is not own and has no .git is the real work folder of a project with no repository. reports are the report globs to carry out of the copy, or none.
// readFrom is a repository that the command may also read, or empty.
type folder struct {
	path     string
	own      bool
	reports  []string
	readFrom string
}

// readable returns the paths that the command may read besides its folder: the repository readFrom with its shared git folders, and the local source of the project.
func (at folder) readable(project config.Project, git worktree.ProjectGit, shared func(found gitexec.Repositories, dir string) []string) []string {
	if at.readFrom == "" {
		return nil
	}

	paths := append([]string{at.readFrom}, shared(git.Clones, at.readFrom)...)
	if filepath.IsAbs(project.Source) {
		paths = append(paths, project.Source)
	}

	return paths
}

// gitOf returns the git that reads the folder. An empty folder that beehest made, with no repository to read, is in no clone, so its git is plain.
func (at folder) gitOf(git worktree.ProjectGit) worktree.ProjectGit {
	if at.own && at.readFrom == "" {
		git.Plain = true
	}

	return git
}

// RunOwn is Run for a folder that beehest made for the command alone.
func (g Sandbox) RunOwn(ctx context.Context, project, dir string, argv, env []string, limit time.Duration) (out string, code int) {
	return g.runAt(ctx, project, folder{path: dir, own: true}, argv, env, limit)
}

// runAt is Run for the folder at. A folder with no .git that is not own is read-only for the project gate and the program gate alike.
func (g Sandbox) runAt(ctx context.Context, project string, at folder, argv, env []string, limit time.Duration) (out string, code int) {
	dir := at.path
	found := g.Projects[project]

	enforcer, err := g.Enforcer(found.SandboxEnforcer)
	if err != nil {
		return notStarted(err.Error())
	}

	tmp, err := g.gateTemp()
	if err != nil {
		return notStarted(fmt.Sprintf("make the temporary folder: %v", err))
	}

	clone := g.source(project)

	defer func() { out += worktree.Discard(context.WithoutCancel(ctx), tmp, dir, clone) }()

	out, code = g.runIn(ctx, enforcer, found, tmp, at, clone, argv, env, limit)

	return g.judge(ctx, out, code)
}

// judge gives the output and the code to Judge, when there is one.
func (g Sandbox) judge(ctx context.Context, out string, code int) (string, int) {
	if g.Judge == nil {
		return out, code
	}

	return g.Judge(ctx, out, code)
}

// source is the clone of the project that a copy is made from.
func (g Sandbox) source(project string) worktree.Source {
	return g.Policy.Source(g.Clones.Of(project), worktree.GitOf(g.Policy.RepositoryOf(g.Projects), project, gitexec.NewRepositories(g.Clones.Repos, g.Git)))
}

// Checkout returns a new checkout of the commit at, made from the repository of the item folder dir, and the function that discards it. A gate that judges a
// fetched pull request gets it as its folder, whether or not the project has the sandbox on.
func (g Sandbox) Checkout(ctx context.Context, project, item, dir, at string) (string, func(), error) {
	return worktree.CheckoutAt(ctx, worktree.Review{Project: project, Item: item, At: at}, dir, g.source(project), g.gateTemp)
}

// gateTemp makes the temporary folder of one gate under the one folder that beehest owns for them.
func (g Sandbox) gateTemp() (string, error) {
	return g.Folders.Make(filepath.Join(TempDir(), fmt.Sprintf("beehest-gate-%d", os.Getuid())))
}

// TempDir is the temporary folder below which a gate on this machine works.
func TempDir() string { return os.TempDir() }

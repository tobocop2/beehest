package gaterun

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// runIn makes the disposable work folder of dir under the temporary folder tmp, makes the plan for it and runs the command there.
func (g Sandbox) runIn(ctx context.Context, enforcer sandbox.Enforcer, project config.Project, tmp string, at folder, clone worktree.Source, argv, env []string,
	limit time.Duration,
) (string, int) {
	dir := at.path

	copied, release, err := worktree.DisposableTree(ctx, dir, tmp, clone)
	if err != nil {
		return notStarted(err.Error())
	}

	defer release()

	return g.runCopied(ctx, enforcer, project, tmp, at, copied, clone, argv, env, limit)
}

// runCopied makes the plan for the work folder copied, runs the command there, and carries the test report back to the real folder of at.
func (g Sandbox) runCopied(ctx context.Context, enforcer sandbox.Enforcer, project config.Project, tmp string, at folder, copied gitexec.Repository, clone worktree.Source,
	argv, env []string, limit time.Duration,
) (string, int) {
	dir, git := at.path, at.gitOf(clone.Git)

	// A folder with no .git has no copy. The plan then never grants it for writing, unless beehest made it for the command: a write there would change the
	// real folder, where a planted hook folder or agent setting runs later as the owner. A project with no repository still writes through gate_allow_write.
	plan, note := g.plan(ctx, project, cmp.Or(at.readFrom, dir), copied, tmp, git, copied.WorkTree == dir && !at.own)
	if note != "" {
		return notStarted(note)
	}

	plan.Read = append(plan.Read, at.readable(project, git, g.Policy.SharedGitDirs)...)
	plan, developer := plan.WithDeveloper(g.Developer, tmp)

	settle, err := g.Policy.StartCarry(at.reports, copied.WorkTree, dir)
	if err != nil {
		return notStarted(err.Error() + ". The gate did not run.")
	}

	command := sandbox.Command{Argv: argv, Dir: copied.WorkTree, Env: append(g.commandEnv(ctx, env, tmp, git.Runner(dir, proc.DefaultTimeout)), developer...), Scope: g.scope()}

	// The gate reads the test report in the real work folder, and the command wrote it in the copy that beehest throws away.
	return settle(execute(ctx, enforcer, plan, command, limit))
}

// scope returns the name of a new systemd user scope for one command, or "" when the commands of the engine run in none.
func (g Sandbox) scope() string {
	if g.Scoped == nil || !g.Scoped() {
		return ""
	}

	return proc.NewUnit()
}

// stopScope kills every process that the command left in the scope unit, and returns the line for a stop that failed, or "". An empty unit is no scope.
// The stop runs also after the cancel or the time limit of ctx.
func stopScope(ctx context.Context, unit string) string {
	if unit == "" {
		return ""
	}

	if err := proc.StopScope(ctx, unit); err != nil {
		// The line must not start as a refusal does: a reader of refusals would take a command that ran for one that did not (see program.ErrNoSandbox).
		return "beehest: the systemd scope of the command did not stop, so a process of the command may still run: " + err.Error() + "\n"
	}

	return ""
}

// commandEnv returns the environment of the command: env without the SSH agent, its temporary folder, and for a command call the git variables of the engine.
func (g Sandbox) commandEnv(ctx context.Context, env []string, tmp string, git gitexec.Runner) []string {
	run := append(g.Policy.WithoutSocket(g.envOf(env)), "TMPDIR="+tmp)
	if g.ownGit {
		run = append(run, gitVariables(g.Policy.GitIdentity(ctx, git))...)
	}

	return run
}

// gitVariables returns the variables that give git the identity of the engine and no config file of the owner: the plan closes ~/.gitconfig, so git would fail
// on it. The identity goes by GIT_CONFIG_COUNT, which git reads as config values, so no file holds it and no quoting is needed. A value that is empty is left out.
func gitVariables(identity agent.GitIdentity) []string {
	vars := []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

	var pairs [][2]string

	for _, pair := range [][2]string{{"user.name", identity.Name}, {"user.email", identity.Email}} {
		if pair[1] != "" {
			pairs = append(pairs, pair)
		}
	}

	vars = append(vars, "GIT_CONFIG_COUNT="+strconv.Itoa(len(pairs)))

	for i, pair := range pairs {
		vars = append(vars, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, pair[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, pair[1]))
	}

	return vars
}

// envOf returns env, or the environment that the sandbox was made with when env is nil. The caller drops the SSH agent from it.
func (g Sandbox) envOf(env []string) []string {
	if env == nil {
		return g.Environ
	}

	return env
}

// notStarted is the output and the code of a gate that the sandbox could not start.
func notStarted(reason string) (string, int) {
	return "beehest sandbox: " + reason + "\n", model.SandboxFailed
}

// withLimit returns ctx with a deadline of limit, or ctx itself when limit is not set.
func withLimit(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit > 0 {
		return context.WithTimeout(ctx, limit)
	}

	return ctx, func() {}
}

// execute runs the command under the enforcer, with the limit when it is set, and puts the plan before the output. A command that the limit killed has the code model.ExitTimedOut.
// A command with a scope leaves no process behind: the scope stops when the command ends, however it ends. A command whose scope did not start is one that the sandbox did not start.
func execute(ctx context.Context, enforcer sandbox.Enforcer, plan sandbox.Plan, command sandbox.Command, limit time.Duration) (text string, code int) {
	started, err := proc.ExpectStart(command.Scope)
	if err != nil {
		return notStarted(err.Error() + ". The command did not run.")
	}

	ctx, cancel := withLimit(ctx, limit)
	defer cancel()
	defer func() { text += stopScope(ctx, command.Scope) }()

	var out bytes.Buffer

	command.Stdout, command.Stderr = &out, &out

	code, err = sandbox.Execute(ctx, enforcer, plan, command)

	return result(ctx, plan.Describe(enforcer.Name())+"\n", out.String(), code, err, started())
}

// result is the output and the code of a command that ran under the plan head, or that the sandbox did not start.
func result(ctx context.Context, head, printed string, code int, err error, ran bool) (string, int) {
	text := head + printed

	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return text, model.ExitTimedOut
	case err != nil:
		return text + "beehest sandbox: " + err.Error() + "\n", model.SandboxFailed
	// systemd-run exits with 1 when it cannot start the unit.
	case code == model.SandboxFailed && !ran:
		refusal, _ := notStarted("the systemd scope of the command did not start, so the command did not run. " + proc.ScopeAdvice())

		return head + refusal + printed, model.SandboxFailed
	}

	return text, code
}

// plan makes the plan of a gate command. The command may read the system folders, the work folder of copied (the disposable copy), the common git folder
// of the copy and the sandbox_read paths of the project, and nothing else under the home folder. It may write the whole work folder, its own
// temporary folder and the gate_allow_write paths. A real folder with no .git has no copy, so it is read-only unless beehest made it for the command. It may reach the gate_network domains through the proxy and nothing else. The real work folder and the real
// git folder are never writable: a gate_allow_write path that is or holds one of them, or the hooks folder that core.hooksPath names, is refused.
func (g Sandbox) plan(ctx context.Context, project config.Project, dir string, copied gitexec.Repository, tmp string, git worktree.ProjectGit, readOnly bool) (sandbox.Plan, string) {
	home, err := g.Home()
	if err != nil {
		return sandbox.Plan{}, "beehest cannot find the home folder, so the sandbox cannot deny it. The gate did not run."
	}

	deny := g.Policy.WithSocket(g.Policy.CredentialPaths(home, "", project.SandboxDeny), g.Policy.SocketOf(g.Environ))
	read := g.Policy.ExpandAll(project.SandboxRead, home)

	if note := g.Policy.ReadNote(read, home, deny); note != "" {
		return sandbox.Plan{}, note
	}

	closed, refused := g.protected(ctx, project.Name, git, dir, home, deny)
	write, note := g.Policy.WritablePaths(project.GateAllowWrite, home, copied.WorkTree, closed)

	if note = cmp.Or(refused, note); note != "" {
		return sandbox.Plan{}, strings.Replace(note, " The step did not start.", "", 1) + " The gate did not run."
	}

	return planOf(project.GateNetwork, copied.WorkTree, tmp, slices.Concat(g.Policy.CommonOf(copied), read), write, readOnly), ""
}

// protected returns the paths that no gate_allow_write path may reach: the credential paths deny, the closed paths of dir and its shared git folders.
// In a project with a repository, a folder that plain git reads is in no clone. It then names no clone to protect, so the folder of all clones is protected.
// It returns the reason instead when the clone of dir is refused, so no plan leaves out the hooks folder of the clone.
func (g Sandbox) protected(ctx context.Context, project string, git worktree.ProjectGit, dir, home string, deny []string) ([]string, string) {
	closed, err := g.Policy.ClosedPaths(ctx, git.Runner(dir, proc.DefaultTimeout), dir, home)
	if err != nil {
		return nil, err.Error()
	}

	if git.Plain && g.Policy.RepositoryOf(g.Projects)(project) {
		closed = append(closed, g.Clones.Repos)
	}

	return slices.Concat(deny, closed, g.Policy.SharedGitDirs(git.Clones, dir)), ""
}

// planOf joins the system paths, the work folder, the temporary folder and the lists of the project into one plan. The work folder is read-only when readOnly is true.
func planOf(network []string, work, tmp string, read, write []string, readOnly bool) sandbox.Plan {
	own := []string{work, tmp}
	if readOnly {
		own = []string{tmp}
	}

	return sandbox.Plan{
		Read:    slices.Concat(sandbox.SystemRead(), []string{work}, read),
		Write:   slices.Concat(sandbox.SystemWrite(), own, write),
		Network: len(network) > 0,
		Domains: slices.Clone(network),
	}
}

package gaterun

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

	return g.carried(ctx, enforcer, project, plan, developer, tmp, at, copied.WorkTree, git.Runner(dir, proc.DefaultTimeout), argv, env, limit)
}

// carried runs the command of plan in the work folder work, and carries its test report back to the real folder of at.
func (g Sandbox) carried(ctx context.Context, enforcer sandbox.Enforcer, project config.Project, plan sandbox.Plan, developer []string, tmp string, at folder, work string,
	git gitexec.Runner, argv, env []string, limit time.Duration,
) (string, int) {
	settle, err := g.Policy.StartCarry(at.reports, work, at.path)
	if err != nil {
		return notStarted(err.Error() + ". The gate did not run.")
	}

	vars, err := g.commandEnv(ctx, project, env, tmp, git)
	if err != nil {
		return notStarted(fmt.Sprintf("write the git config of the sandbox: %v. The command did not run.", err))
	}

	command := sandbox.Command{Argv: argv, Dir: work, Env: append(vars, developer...), Scope: g.scope()}

	// The gate reads the test report in the real work folder, and the command wrote it in the copy that beehest throws away.
	return settle(g.collect(ctx, enforcer, plan, command, limit, g.linesOf(plan, enforcer.Name(), command.Env, g.unset(project))))
}

// collect runs the command and keeps the end of its output, of a size that the kind of the call gives. A command call whose output is longer
// has the code model.ExitOutputTooLong, so the workflow reads no cut value. A gate keeps its code, because the code is its verdict.
func (g Sandbox) collect(ctx context.Context, enforcer sandbox.Enforcer, plan sandbox.Plan, command sandbox.Command, limit time.Duration, added lines) (string, int) {
	out := proc.NewTail(cmp.Or(g.keep, model.OutputLimit))

	text, code := execute(ctx, enforcer, plan, command, limit, added, out)
	switch {
	case !g.call || !out.Cut() || errors.Is(ctx.Err(), context.Canceled):
		return text, code
	case code == model.ExitTimedOut:
		return text, model.ExitTooLongAtTimeLimit
	}

	return text, model.ExitOutputTooLong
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

// commandEnv returns the environment of the command: the one of envOf without the SSH agent, its temporary folder tmp under each name that a shell uses, and
// the git variables of the engine.
func (g Sandbox) commandEnv(ctx context.Context, project config.Project, env []string, tmp string, git gitexec.Runner) ([]string, error) {
	vars, err := gitVariables(tmp, g.Policy.GitIdentity(ctx, git))
	// zsh keeps a here-document in a file that TMPPREFIX names, in /tmp unless it is set.
	run := append(g.Policy.WithoutSocket(g.envOf(project, env)), "TMPDIR="+tmp, "TMPPREFIX="+filepath.Join(tmp, "zsh"))

	return append(run, vars...), err
}

// gitConfigName is the name of the git config file of a command, in its temporary folder.
const gitConfigName = "beehest-gitconfig"

// gitConfigMode lets the owner alone read and write the git config of a command.
const gitConfigMode = 0o600

// gitVariables writes the git config of a command to its temporary folder tmp, and returns the variables that make git read that file in place of the config
// files of the owner and of the machine. The plan closes the home folder, and git stops on a config file that it may not read.
func gitVariables(tmp string, identity agent.GitIdentity) ([]string, error) {
	path := filepath.Join(tmp, gitConfigName)
	err := os.WriteFile(path, []byte(gitConfig(identity)), gitConfigMode)

	return []string{"GIT_CONFIG_GLOBAL=" + path, "GIT_CONFIG_NOSYSTEM=1"}, err
}

// gitConfig is the git config file of a command. It names no ignore file and no attributes file, because git looks for both in the home folder, which the
// plan closes. It holds the identity of the engine, and leaves out a value that is empty. It is the global config, so the config of a repository wins over it.
func gitConfig(identity agent.GitIdentity) string {
	// A value stands between double quotes, where git reads these escapes.
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)

	var text strings.Builder

	text.WriteString("[core]\n\texcludesFile = /dev/null\n\tattributesFile = /dev/null\n[user]\n")

	for _, pair := range [][2]string{{"name", identity.Name}, {"email", identity.Email}} {
		if pair[1] != "" {
			text.WriteString("\t" + pair[0] + ` = "` + quoted.Replace(pair[1]) + "\"\n")
		}
	}

	return text.String()
}

// envOf returns env, or the short list of variables that a command step also gets when env is nil, and then each gate_env variable of the project that
// beehest has. The caller drops the SSH agent from it.
func (g Sandbox) envOf(project config.Project, env []string) []string {
	own := g.environ()
	if env == nil {
		env = agent.LoginEnv(own, agent.Profile{}, "")
	}

	env = slices.Clone(env)

	for _, name := range project.GateEnv {
		if value, found := own[name]; found && !slices.Contains(names(env), name) {
			env = append(env, name+"="+value)
		}
	}

	return env
}

// environ returns the environment of beehest by name.
func (g Sandbox) environ() map[string]string {
	own := make(map[string]string, len(g.Environ))

	for _, pair := range g.Environ {
		name, value, _ := strings.Cut(pair, "=")
		own[name] = value
	}

	return own
}

// unset returns the sorted gate_env variables of the project that beehest does not have, each once.
func (g Sandbox) unset(project config.Project) []string {
	own := g.environ()

	return names(slices.DeleteFunc(slices.Clone(project.GateEnv), func(name string) bool {
		_, found := own[name]

		return found
	}))
}

// names returns the sorted names of the variables in env, each once.
func names(env []string) []string {
	found := make([]string, 0, len(env))

	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		found = append(found, name)
	}

	slices.Sort(found)

	return slices.Compact(found)
}

// variablesOf names the variables of env, and the gate_env variables in unset. A value is never in the text, because a value can be a secret.
func variablesOf(env, unset []string) string {
	text := fmt.Sprintf("variables: %q", names(env))
	if len(unset) > 0 {
		text += fmt.Sprintf(", gate_env variables that beehest does not have: %q", unset)
	}

	return text
}

// lines are the texts that beehest adds to the output of a command: head comes first, and red comes last when the command ran and failed or reached its limit.
type lines struct{ head, red string }

// after returns red, or "" when the command printed the prefix of a refusal first: an enforcer prints it for a program that did not start.
func (l lines) after(printed string) string {
	if strings.HasPrefix(printed, refusalPrefix) {
		return ""
	}

	return l.red
}

// linesOf returns the lines of a command with the variables of env. The red line names them again, because a report keeps only the end of a long output. A
// command call has none, because it is no gate.
func (g Sandbox) linesOf(plan sandbox.Plan, enforcer string, env, unset []string) lines {
	vars := variablesOf(env, unset)
	added := lines{head: plan.Describe(enforcer) + ", " + vars + "\n"}

	if !g.call {
		added.red = "\nThe gate command got only these " + vars + ". If it needs another variable of beehest, add the name to gate_env in the project file.\n"
	}

	return added
}

// refusalPrefix starts the text of beehest for a command that the sandbox did not start.
const refusalPrefix = "beehest sandbox: "

// notStarted is the output and the code of a gate that the sandbox could not start.
func notStarted(reason string) (string, int) {
	return refusalPrefix + reason + "\n", model.SandboxFailed
}

// withLimit returns ctx with a deadline of limit, or ctx itself when limit is not set.
func withLimit(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit > 0 {
		return context.WithTimeout(ctx, limit)
	}

	return ctx, func() {}
}

// execute runs the command under the enforcer, with the limit when it is set, and adds the lines of beehest to the output. A command that the limit killed has the code model.ExitTimedOut.
// A command with a scope leaves no process behind: the scope stops when the command ends, however it ends. A command whose scope did not start is one that the sandbox did not start.
func execute(ctx context.Context, enforcer sandbox.Enforcer, plan sandbox.Plan, command sandbox.Command, limit time.Duration, added lines, out *proc.Tail) (text string, code int) {
	started, err := proc.ExpectStart(command.Scope)
	if err != nil {
		return notStarted(err.Error() + ". The command did not run.")
	}

	ctx, cancel := withLimit(ctx, limit)
	defer cancel()
	defer func() { text += stopScope(ctx, command.Scope) }()

	command.Stdout, command.Stderr = out, out

	code, err = sandbox.Execute(ctx, enforcer, plan, command)
	printed, ran := out.MarkedText(), started()

	// An enforcer prints the text of a refusal for a program that did not start, and systemd prints its own for a scope that did not. Neither is the command.
	if (ran || code != model.SandboxFailed) && !strings.HasPrefix(printed, refusalPrefix) {
		model.SetPrinted(ctx, printed)
	}

	return result(ctx, added, printed, code, err, ran)
}

// result is the output, with the lines of beehest, and the code of a command that ran, or that the sandbox did not start.
func result(ctx context.Context, added lines, printed string, code int, err error, ran bool) (string, int) {
	text := added.head + printed

	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return text + added.after(printed), model.ExitTimedOut
	case err != nil:
		return text + refusalPrefix + err.Error() + "\n", model.SandboxFailed
	// systemd-run exits with 1 when it cannot start the unit.
	case code == model.SandboxFailed && !ran:
		refusal, _ := notStarted("the systemd scope of the command did not start, so the command did not run. " + proc.ScopeAdvice())

		return added.head + refusal + printed, model.SandboxFailed
	case code != 0:
		return text + added.after(printed), code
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

	if note := g.Policy.ReadNote(g.Projects, project.Name, read, home, deny); note != "" {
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

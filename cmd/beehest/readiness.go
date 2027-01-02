package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/readiness"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// readinessLimit is the longest one script of a check may run on this machine.
const readinessLimit = 2 * time.Minute

// prober is a build host that can run a script with the PATH and the shell of its jobs.
type prober interface {
	Probe(ctx context.Context, script string) (string, error)
}

// readinessChecks finds what the projects need before an agent step, on this machine and on their build hosts.
type readinessChecks struct {
	table adapters
	box   gaterun.Sandbox
	// passed holds each run, project and runner whose checks need no second look in this process.
	passed *sync.Map
}

func newReadiness(table adapters, box gaterun.Sandbox) *readinessChecks {
	return &readinessChecks{table: table, box: box, passed: &sync.Map{}}
}

// doctorReadiness checks every project of the config: its programs on each host that it declares, and git in the sandbox of each kind of runner of the config.
func doctorReadiness(table adapters) func(context.Context, config.Config) []readiness.Finding {
	return func(ctx context.Context, cfg config.Config) []readiness.Finding {
		developer, err := table.developerFolder(cfg)

		return doctorFindings(ctx, cfg, table, developer, err)
	}
}

// doctorFindings makes the checks of doctorReadiness with the developer folder that the lookup returned. A folder that the lookup refused is the one finding, because no run starts.
func doctorFindings(ctx context.Context, cfg config.Config, table adapters, developer string, refused error) []readiness.Finding {
	if refused != nil {
		return []readiness.Finding{{Name: "developer folder of the Apple tools", Err: refused}}
	}

	box := newGateSandbox(cfg.Projects, worktree.CloneLock{}, &fstree.Folders{}, table.guard(cfg.Projects))
	box.Developer = developer

	return projectFindings(ctx, cfg, table, box)
}

// projectFindings checks the programs and the git of every project of the config with the gate sandbox box.
func projectFindings(ctx context.Context, cfg config.Config, table adapters, box gaterun.Sandbox) []readiness.Finding {
	checks := newReadiness(table, box)
	steps := table.stepsOf(cfg, config.ProcessEnv())
	steps.home, steps.enforcer, steps.developer = box.Home, box.Enforcer, box.Developer

	var found []readiness.Finding

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		found = append(found, checks.onEachHost(ctx, name, cfg.Projects[name].Project)...)

		if cfg.Projects[name].SandboxByDefault() {
			for _, runner := range oneOfEachAgent(cfg.Runners) {
				found = append(found, steps.doctorGit(ctx, name, runner))
				found = append(found, steps.doctorRead(name, runner)...)
			}
		}
	}

	return found
}

// onEachHost looks for the programs of the project on each host that it declares.
func (p *readinessChecks) onEachHost(ctx context.Context, name string, project model.Project) []readiness.Finding {
	if len(project.Needs.Programs) == 0 {
		return nil
	}

	var found []readiness.Finding

	for _, cluster := range project.DeclaredHosts() {
		found = append(found, p.programs(ctx, name, project, cluster))
	}

	return found
}

// oneOfEachAgent returns the first runner of each agent. Two runners of one agent start the same CLI with the same sandbox.
func oneOfEachAgent(runners []model.Runner) []model.Runner {
	var first []model.Runner

	for _, runner := range runners {
		if !slices.ContainsFunc(first, func(kept model.Runner) bool { return kept.Agent == runner.Agent }) {
			first = append(first, runner)
		}
	}

	return first
}

// doctorGit checks git for a step of the runner in an empty folder, with the read plan and the enforcer that a real step gets.
func (a agents) doctorGit(ctx context.Context, name string, runner model.Runner) readiness.Finding {
	finding := gitFinding(name, runner)
	finding.Err = inEmptyFolder(func(dir string) error { return a.gitIn(ctx, name, runner, dir) })

	return finding
}

// doctorRead returns one finding for each sandbox_read path that the agent of the runner cannot read. A home folder that is unknown and a path that stops the
// step are findings of doctorGit.
func (a agents) doctorRead(name string, runner model.Runner) []readiness.Finding {
	home, err := a.home()
	if err != nil || a.readRefusal(name, home, runner) != "" {
		return nil
	}

	var found []readiness.Finding

	for _, text := range a.unread(name, home, runner) {
		found = append(found, readiness.Finding{Name: fmt.Sprintf("sandbox_read of %s for the agent %s", name, runner.Agent), Err: fmt.Errorf("%w: %s", readiness.ErrUnread, text)})
	}

	return found
}

// gitIn checks git for a step of the runner in the folder dir.
func (a agents) gitIn(ctx context.Context, name string, runner model.Runner, dir string) error {
	home, err := a.home()
	if err != nil {
		return homeUnknown(err)
	}

	adapter := a.adapter(runner.Agent)
	folder, unknown := a.configFolder(runner, adapter)
	login := a.loginsOf(runner.Name, adapter, folder)
	box := a.readPlan(name, home, login, dir)
	enforcer, unconfined := a.enforcerOf(name, adapter, &box)

	if note := cmp.Or(unknown, login.readNote(a.projects, name, box.Read, home, box.Deny), folderNote(box, a.writePlaces()), unconfined); note != "" {
		return fmt.Errorf("%w: %s", readiness.ErrNotChecked, note)
	}

	return gitOf(ctx, home, agent.Spec{Adapter: adapter, Runner: runner, Dir: dir, Env: a.env, ConfigFolder: folder, Sandbox: &box, Enforcer: enforcer})
}

// note says why an agent step of the run does not start, or "". It checks the programs on the build host of the project, and git for the step of spec when
// the step has a sandbox. Only a fault that the check saw stops the step. Any other finding is one warning of the request, and a check that did not run is
// made again before the next step.
func (p *readinessChecks) note(ctx context.Context, request flow.AgentRequest, spec agent.Spec) string {
	key := strings.Join([]string{request.Run, request.Project, spec.Runner.Name, strconv.FormatBool(spec.Sandbox != nil)}, "\x00")
	if _, done := p.passed.Load(key); done {
		return ""
	}

	failed, again := sorted(p.ofStep(ctx, request.Project, spec), func(text string) { request.Warn(ctx, text) })
	if len(failed) > 0 {
		return "the checks before the step failed. " + strings.Join(failed, ". ") + ". The step did not start."
	}

	if !again {
		p.passed.Store(key, true)
	}

	return ""
}

// sorted returns the text of each finding that stops the step, and whether a check did not run. It gives each finding that stops nothing to warn.
func sorted(findings []readiness.Finding, warn func(text string)) ([]string, bool) {
	var failed []string

	again := false

	for _, finding := range findings {
		switch {
		case finding.Err == nil || errors.Is(finding.Err, readiness.ErrUnsupported):
		case finding.Stops():
			failed = append(failed, finding.Name+": "+finding.Err.Error())
		default:
			again = again || errors.Is(finding.Err, readiness.ErrNotChecked)

			warn(finding.Name + ": " + finding.Err.Error())
		}
	}

	return failed, again
}

// ofStep runs the checks that an agent step of the project needs.
func (p *readinessChecks) ofStep(ctx context.Context, name string, spec agent.Spec) []readiness.Finding {
	var found []readiness.Finding

	project := p.box.Projects[name].Project
	if len(project.Needs.Programs) > 0 {
		found = append(found, p.programs(ctx, name, project, project.BuildHost))
	}

	if spec.Sandbox != nil && spec.Adapter != nil {
		found = append(found, p.gitOfStep(ctx, name, spec))
	}

	return found
}

// gitOfStep checks git for the step of spec.
func (p *readinessChecks) gitOfStep(ctx context.Context, name string, spec agent.Spec) readiness.Finding {
	finding := gitFinding(name, spec.Runner)

	home, err := p.box.Home()
	if err != nil {
		finding.Err = homeUnknown(err)
	} else {
		finding.Err = gitOf(ctx, home, spec)
	}

	return finding
}

func homeUnknown(err error) error {
	return fmt.Errorf("%w: find the home folder: %w", readiness.ErrNotChecked, err)
}

// programs looks for the programs of the project on one of its hosts.
func (p *readinessChecks) programs(ctx context.Context, name string, project model.Project, cluster string) readiness.Finding {
	on := project.On(cluster)
	if on.Host == nil || on.Host.Local {
		return p.programsHere(ctx, name, on)
	}

	place := "the build host " + strconv.Quote(cluster)
	finding := readiness.Finding{Name: "programs of the gate of " + name + " on " + place}

	run, err := p.hostShell(on)
	if err != nil {
		finding.Err = err
	} else {
		finding.Err = readiness.Programs(ctx, on.Needs, place, run)
	}

	return finding
}

// hostShell runs a script on the build host of the project.
func (p *readinessChecks) hostShell(project model.Project) (readiness.Shell, error) {
	built, err := p.table.buildHost(project)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", readiness.ErrNotChecked, err)
	}

	remote, ok := built.(prober)
	if !ok {
		return nil, fmt.Errorf("%w: the host provider %q runs no script outside a job", readiness.ErrUnsupported, project.Host.Provider)
	}

	return remote.Probe, nil
}

// programsHere looks for the programs the way a gate on this machine runs: in the gate sandbox of the project when it applies, else in a plain shell.
func (p *readinessChecks) programsHere(ctx context.Context, name string, project model.Project) readiness.Finding {
	finding := readiness.Finding{Name: "programs of the gate of " + name + " on this machine"}
	finding.Err = inEmptyFolder(func(dir string) error {
		run := plainShell(dir, readinessLimit)
		if p.box.Applies(name, false) {
			run = p.gateShell(name, dir, readinessLimit)
		}

		return readiness.Programs(ctx, project.Needs, "this machine", run)
	})

	return finding
}

// gitFinding is the finding of the git check for a step of the project on the runner, with no result yet.
func gitFinding(name string, runner model.Runner) readiness.Finding {
	return readiness.Finding{Name: fmt.Sprintf("git in the sandbox of %s for the agent %s", name, runner.Agent)}
}

// gitOf looks at the first git on the PATH in the sandbox of the step of spec. For a CLI that beehest confines, it starts git under the plan, the enforcer and
// the environment of the step. A CLI with a sandbox of its own makes a part of its plan and the PATH of its shell itself, so there the check starts nothing.
func gitOf(ctx context.Context, home string, spec agent.Spec) error {
	profile := spec.Adapter.Profile()
	if !profile.Sandbox {
		return fmt.Errorf("%w: %s has no sandbox", readiness.ErrUnsupported, profile.Binary)
	}

	path, err := proc.LookPath(model.ToolGit, spec.Env["PATH"])
	if err != nil {
		return fmt.Errorf("%w: git is not on the PATH: %w", readiness.ErrGitDoubt, err)
	}

	if profile.Confine {
		return confinedGit(ctx, shell.RealPath(path), spec)
	}

	return homeGit(home, path, spec)
}

// confinedGit starts the git at path in the sandbox of the step of spec. The git of Apple in /usr/bin runs only with a developer folder: with none, the check
// names the fix and starts nothing.
func confinedGit(ctx context.Context, path string, spec agent.Spec) error {
	if spec.Enforcer.Name() == seatbelt.Name {
		if err := seatbelt.RefuseShim(path, sandbox.Plan{Developer: spec.Sandbox.Developer}); err != nil {
			return fmt.Errorf("%w: %w", readiness.ErrSandboxGit, err)
		}
	}

	return readiness.Git(ctx, path, stepShell(spec, readinessLimit))
}

// homeGit is in doubt about a git in the home folder that the plan of the step does not open, by the name on the PATH or by the file that the name links to.
// The CLI closes that folder: its shell can start another git, or none at the start of a pipe. The shell of the CLI can also have another PATH than beehest,
// so this is never known for certain.
func homeGit(home, path string, spec agent.Spec) error {
	for _, file := range []string{path, shell.RealPath(path)} {
		folder := filepath.Dir(file)
		opened := func(open string) bool { return open == file || within(open, folder) }

		if within(home, folder) && !slices.ContainsFunc(spec.Sandbox.Opened(), opened) {
			return fmt.Errorf("%w: the sandbox of %s closes %s, where the first git on the PATH is, so a step can start another git, or none at the start of a pipe. "+
				"Add %s to sandbox_read in the project file, or put another git first on the PATH", readiness.ErrGitDoubt, spec.Adapter.Profile().Binary, folder, folder)
		}
	}

	return nil
}

// stepShell runs a script the way the CLI of the step of spec starts a command.
func stepShell(spec agent.Spec, limit time.Duration) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		return printedBy(ctx, agent.AskShell(ctx, spec, script, limit), limit)
	}
}

// gateShell runs a script with sh in the folder dir under the gate sandbox of the project.
func (p *readinessChecks) gateShell(name, dir string, limit time.Duration) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		out, code := p.box.RunOwn(ctx, name, dir, []string{"sh", "-c", script}, nil, limit)
		done := model.CommandResult{Stdout: out, TimedOut: code == model.ExitTimedOut}

		if code == model.SandboxFailed && strings.Contains(out, "beehest sandbox: ") {
			done.SetupErr = errors.New(strings.TrimSpace(out))
		}

		return printedBy(ctx, done, limit)
	}
}

// plainShell runs a script with sh in dir. A script that fails prints no end line, so its exit code is not read.
func plainShell(dir string, limit time.Duration) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		runner := proc.NewExecRunner("sh", dir)
		runner.Timeout = limit

		return printedBy(ctx, runner.Run(ctx, []string{"-c", script}), limit)
	}
}

// printedBy returns what a script printed, each stream from the start of a line, or why the script did not run to its own end.
func printedBy(ctx context.Context, done model.CommandResult, limit time.Duration) (string, error) {
	out := done.Stdout + "\n" + done.Stderr

	switch {
	case ctx.Err() != nil:
		return out, fmt.Errorf("the check was stopped: %w", ctx.Err())
	case done.TimedOut:
		return out, fmt.Errorf("the time limit of %s ended the check: %w", limit, context.DeadlineExceeded)
	}

	return out, done.SetupErr
}

// inEmptyFolder calls check with a new folder that it removes after.
func inEmptyFolder(check func(dir string) error) error {
	dir, err := os.MkdirTemp("", "beehest-check-")
	if err != nil {
		return fmt.Errorf("%w: %w", readiness.ErrNotChecked, err)
	}

	defer func() { _ = os.RemoveAll(dir) }() // the folder is new and empty of anything the owner made

	return check(dir)
}

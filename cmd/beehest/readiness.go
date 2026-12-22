package main

import (
	"bytes"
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
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/readiness"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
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
	env   map[string]string
	// passed holds each run and project whose checks passed in this process.
	passed *sync.Map
}

func newReadiness(table adapters, box gaterun.Sandbox) *readinessChecks {
	return &readinessChecks{table: table, box: box, env: config.ProcessEnv(), passed: &sync.Map{}}
}

// doctorReadiness checks every project of the config, each on each host that it declares.
func doctorReadiness(table adapters) func(context.Context, map[string]config.Project) []readiness.Finding {
	return func(ctx context.Context, projects map[string]config.Project) []readiness.Finding {
		checks := newReadiness(table, newGateSandbox(projects, worktree.CloneLock{}, &fstree.Folders{}))

		var found []readiness.Finding

		for _, name := range slices.Sorted(maps.Keys(projects)) {
			project := projects[name].Project
			if len(project.Needs.Programs) > 0 {
				for _, cluster := range project.DeclaredHosts() {
					found = append(found, checks.programs(ctx, name, project, cluster))
				}
			}

			if project.SandboxByDefault() {
				found = append(found, checks.git(ctx, name, project))
			}
		}

		return found
	}
}

// note says why an agent step of the run does not start, or "". It checks the programs on the build host of the project, and the git of a step with a sandbox.
// A check that beehest cannot run here does not stop the step. A pass is kept for the run, and a failure is checked again.
func (p *readinessChecks) note(ctx context.Context, run, name string, sandboxed bool) string {
	key := run + "\x00" + name + "\x00" + strconv.FormatBool(sandboxed)
	if _, done := p.passed.Load(key); done {
		return ""
	}

	if failed := failedChecks(p.ofStep(ctx, name, sandboxed)); len(failed) > 0 {
		return "the checks before the step failed. " + strings.Join(failed, ". ") + ". The step did not start."
	}

	p.passed.Store(key, true)

	return ""
}

// ofStep runs the checks that an agent step of the project needs.
func (p *readinessChecks) ofStep(ctx context.Context, name string, sandboxed bool) []readiness.Finding {
	var found []readiness.Finding

	project := p.box.Projects[name].Project
	if len(project.Needs.Programs) > 0 {
		found = append(found, p.programs(ctx, name, project, project.BuildHost))
	}

	if sandboxed {
		found = append(found, p.git(ctx, name, project))
	}

	return found
}

// failedChecks names each check that did not pass. A check that beehest cannot run here is not one.
func failedChecks(found []readiness.Finding) []string {
	var failed []string

	for _, finding := range found {
		if finding.Err != nil && !errors.Is(finding.Err, readiness.ErrUnsupported) {
			failed = append(failed, finding.Name+": "+finding.Err.Error())
		}
	}

	return failed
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
		run := plainShell(dir)
		if p.box.Applies(name, false) {
			run = p.gateShell(name, dir)
		}

		return readiness.Programs(ctx, project.Needs, "this machine", run)
	})

	return finding
}

// git starts git in the sandbox of an agent step of the project, with the shell of the person who runs beehest.
func (p *readinessChecks) git(ctx context.Context, name string, project model.Project) readiness.Finding {
	finding := readiness.Finding{Name: "git in the sandbox of " + name}

	enforcer, err := p.box.Enforcer(project.SandboxEnforcer)
	if err != nil {
		finding.Err = fmt.Errorf("%w: %w", readiness.ErrUnsupported, err)

		return finding
	}

	path, err := proc.LookPath("git", p.env["PATH"])
	if err != nil {
		finding.Err = fmt.Errorf("%w: %w", readiness.ErrSandboxGit, err)

		return finding
	}

	finding.Err = p.startGit(ctx, enforcer, project, path)

	return finding
}

// startGit runs the calls of the check in an empty folder under the read rule of an agent step.
func (p *readinessChecks) startGit(ctx context.Context, enforcer sandbox.Enforcer, project model.Project, path string) error {
	return inEmptyFolder(func(dir string) error {
		plan, err := p.agentReads(project, dir, path)
		if err != nil {
			return fmt.Errorf("%w: %w", readiness.ErrNotChecked, err)
		}

		return readiness.Git(ctx, path, p.agentShell(enforcer, plan, dir))
	})
}

// agentReads is what the check lets git read: the system folders, each folder of the PATH and the folder above the git outside the home folder,
// sandbox_read and the folder dir of the step. Nothing else of the home folder is open, as in an agent step.
func (p *readinessChecks) agentReads(project model.Project, dir, git string) (sandbox.Plan, error) {
	home, err := p.box.Home()
	if err != nil {
		return sandbox.Plan{}, fmt.Errorf("find the home folder: %w", err)
	}

	folders := filepath.SplitList(p.env["PATH"])
	if real, err := filepath.EvalSymlinks(git); err == nil {
		folders = append(folders, filepath.Dir(filepath.Dir(real)))
	}

	read := slices.Concat(sandbox.SystemRead(), gitreads.DeveloperReads(p.box.Developer), readiness.OutsideHome(home, folders),
		[]string{dir}, p.box.Policy.ExpandAll(project.SandboxRead, home))

	return sandbox.Plan{Read: read, Write: append(sandbox.SystemWrite(), dir), Developer: p.box.Developer}, nil
}

// agentShell runs a script in the folder dir under plan, with the SHELL of the person who runs beehest and the environment of an agent step.
func (p *readinessChecks) agentShell(enforcer sandbox.Enforcer, plan sandbox.Plan, dir string) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, readinessLimit)
		defer cancel()

		var out bytes.Buffer

		command := sandbox.Command{Argv: []string{cmp.Or(p.env["SHELL"], "sh"), "-c", script}, Dir: dir, Env: p.agentEnv(dir), Stdout: &out, Stderr: &out}
		if _, err := sandbox.Execute(ctx, enforcer, plan, command); err != nil {
			return out.String(), fmt.Errorf("start the sandbox: %w", err)
		}

		return out.String(), nil
	}
}

// agentEnv is the environment of the check: that of the shell of an agent step, with its temporary folder at dir. git reads no config file of the owner.
func (p *readinessChecks) agentEnv(dir string) []string {
	shell := agent.ShellEnv(p.env, agent.SandboxPlan{})
	shell["TMPDIR"] = dir

	var env []string

	for _, name := range slices.Sorted(maps.Keys(shell)) {
		env = append(env, name+"="+shell[name])
	}

	return append(env, gitreads.DeveloperEnv(p.box.Developer, dir)...)
}

// gateShell runs a script with sh in the folder dir under the gate sandbox of the project.
func (p *readinessChecks) gateShell(name, dir string) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		out, code := p.box.RunOwn(ctx, name, dir, []string{"sh", "-c", script}, nil, readinessLimit)
		if code == model.SandboxFailed && strings.Contains(out, "beehest sandbox: ") {
			return out, errors.New(strings.TrimSpace(out))
		}

		return out, nil
	}
}

// plainShell runs a script with sh in dir. A script that fails prints no end line, so its exit code is not read.
func plainShell(dir string) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		runner := proc.NewExecRunner("sh", dir)
		runner.Timeout = readinessLimit
		done := runner.Run(ctx, []string{"-c", script})

		return done.Stdout + done.Stderr, nil
	}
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

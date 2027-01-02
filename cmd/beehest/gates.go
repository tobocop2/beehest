package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// Each host that runs a gate names the log of its job, for the record of a green gate.
var (
	_ gate.LogLocator = (*ssh.Host)(nil)
	_ gate.LogLocator = (*slurm.Host)(nil)
	_ gate.LogLocator = (*skypilot.Host)(nil)
)

var errGateSandbox = errors.New("the gate did not run")

var errNoGateFolder = errors.New("the item has no worktree for the gate of the project to judge. Make the worktree of the item first, or give the gate call a program")

// projectGate gives the gate step of the workflow to internal/gate, with the worktree of the item, the host of the project and the clone URL of its forge.
type projectGate struct {
	projects map[string]config.Project
	programs program.Programs
	// sandbox runs a gate under the sandbox of its project.
	sandbox gaterun.Sandbox
	forge   func(model.Project) (forge.Forge, error)
	// timeout is the time that a local gate command may run. Zero means the time of the project (see config.Project.LocalMaxRun).
	timeout time.Duration
	// tools are the programs that the job of a gate_program uses, resolved when the engine starts. toolsErr is the reason when one is missing:
	// a local gate_program job then does not start.
	tools    gate.Tools
	toolsErr error
	// tip reads the commit that a branch names at the address of a project. fetch brings a commit of that address into the clone by its id. Both
	// reach the address from the push repository of the project, never from the clone, whose config an agent can write.
	tip   func(ctx context.Context, project, remote, branch string) (string, error)
	fetch func(ctx context.Context, project, remote, sha string) error
	// at is the head of a fetched pull request that the gate judges in a checkout. It is empty for the worktree of the item.
	at string
	// tempFull is nil unless the temporary folder of this machine is too full for the result of a gate to count. A nil tempFull checks nothing.
	tempFull func(ctx context.Context, project string) error
}

// atCommit returns the gate that judges the commit in a checkout of its own.
func (g projectGate) atCommit(commit string) projectGate {
	g.at = commit

	return g
}

// folder returns the folder whose head the gate judges, and the function that discards it when it is a checkout: the worktree of the item, or a checkout of the commit of the gate.
// The key, the host job, the local run and the record all read the commit from this folder.
func (g projectGate) folder(ctx context.Context, project, item string) (string, func(), error) {
	dir, err := g.programs.Trees.Path(ctx, project, item)

	switch {
	case err != nil:
		return "", nil, fmt.Errorf("find the folder of item %s: %w", item, err)
	case dir == "":
		return "", nil, fmt.Errorf("%w: item %s of project %s", errNoGateFolder, item, project)
	case g.at != "":
		return g.sandbox.Checkout(ctx, project, item, dir, g.at)
	}

	return dir, func() {}, nil
}

// withTools returns the gate with the tools of the gate_program job found in the folders of path. The engine calls it at its start, before any agent step runs.
func (g projectGate) withTools(path string) projectGate {
	g.tools, g.toolsErr = resolveGateTools(path)

	return g
}

// resolveGateTools finds git and the tools of the final compare of a gate program in the folders of path. The digest tool is sha256sum, else shasum.
func resolveGateTools(path string) (gate.Tools, error) {
	var found []string

	for _, names := range [][]string{{model.ToolGit}, {"env"}, {"find"}, {"sort"}, {"readlink"}, {"cat"}, {"sha256sum", "shasum"}, {"tail"}, {"od"}, {"awk"}} {
		binary, err := proc.LookFirst(names, path)
		if err != nil {
			return gate.Tools{}, fmt.Errorf("find the tool %s for the gate program: %w", strings.Join(names, " or "), err)
		}

		found = append(found, binary)
	}

	return gate.Tools{Git: found[0], Env: found[1], Find: found[2], Sort: found[3], Readlink: found[4], Cat: found[5], Digest: found[6], Tail: found[7], Od: found[8], Awk: found[9]}, nil
}

// anchor reads, once, the commit that the base branch names at the source of the project, and makes sure that the clone of the item holds it.
// The source is the repository that the project names, which no agent has a worktree in, and not a ref of the clone, which an agent can move.
// A project with no repository has no base commit. A base branch that has no commit, or a commit that the clone cannot hold, is an error that names the base.
func (g projectGate) anchor(ctx context.Context, project model.Project, dir, branch string) (string, error) {
	if !project.HasRepository() {
		return "", nil
	}

	remote, err := worktree.CloneSource(project, g.forge)
	if err != nil {
		return "", fmt.Errorf("find the repository of project %s: %w", project.Name, err)
	}

	sha, err := g.tip(ctx, project.Name, remote, branch)
	if err != nil {
		return "", fmt.Errorf("read the base branch %q of project %s: %w", branch, project.Name, err)
	}

	if err := g.reads().Hold(ctx, project.Name, dir, remote, sha); err != nil {
		return "", fmt.Errorf("the base branch %q of project %s is at %s: %w", branch, project.Name, sha, err)
	}

	return sha, nil
}

// Run runs the gate of the project on the worktree of the item. internal/gate refuses a tree with uncommitted changes,
// has a host gate check out the head that it reports, and refuses a pass on a tree that changes during the run.
// A non-empty job is a host job that Submit started: the gate waits for it and submits none.
func (g projectGate) Run(ctx context.Context, project, item, cluster string, job flow.GateJob) (flow.GateResult, error) {
	request, discard, err := g.request(ctx, project, item, cluster)
	if err != nil {
		return flow.GateResult{}, err
	}

	defer discard()

	if err = g.takeJob(ctx, &request, job); err != nil {
		return flow.GateResult{}, fmt.Errorf("run the gate of item %s: %w", item, err)
	}

	result, err := g.gate(project).Run(ctx, request)
	if err != nil {
		return flow.GateResult{}, fmt.Errorf("run the gate of item %s: %w", item, err)
	}

	result = g.judgeReport(ctx, project, request.Project, result)

	return flow.GateResult{Passed: result.Passed, Report: result.Report, Printed: result.Printed, Head: result.Head, Tree: result.Tree, Steps: gateSteps(result.Steps), Host: result.Host, Log: result.Log}, nil
}

// takeJob gives the request the job to wait for and its plan.
// A plan that holds no pin check was made by no Submit, so the Run reads the pin file, and the base commit is read here for it. Any other plan holds the commit.
func (g projectGate) takeJob(ctx context.Context, request *gate.Request, job flow.GateJob) (err error) {
	request.Resume, request.ResumeHead, request.Plan, request.JobKey = model.JobID(job.ID), job.Head, job.Plan, host.JobKey(ctx)

	if job.Plan.Pins == nil {
		request.BaseSHA, err = g.anchor(ctx, request.Project, request.Dir, request.Project.BaseBranch)
	}

	return err
}

// Submit starts the host job of the gate of the project and returns at once, so the engine can record the job before it waits.
// A project that builds here has no host job, and its job is empty.
// A baseSHA that Key read is the base commit of the job: Submit reads no tip then, so the key and the job of one gate name the same commit.
func (g projectGate) Submit(ctx context.Context, project, item, cluster, base, pinBase, baseSHA string, slot model.Slot) (flow.GateJob, error) {
	request, discard, err := g.requestAt(ctx, project, item, cluster, base, pinBase, baseSHA)
	if err != nil {
		return flow.GateJob{}, err
	}

	defer discard()

	request.Slot, request.JobKey = slot, host.JobKey(ctx)

	job, err := g.gate(project).Submit(ctx, request)
	if err != nil {
		return flow.GateJob{}, fmt.Errorf("start the gate of item %s: %w", item, err)
	}

	return flow.GateJob{ID: string(job.ID), Head: job.Head, Plan: job.Plan}, nil
}

func (g projectGate) gate(project string) gate.Gate {
	hosts := func(chosen model.Project) (gate.Remote, error) { return g.programs.Hosts(project, chosen.BuildHost) }

	return gate.New(g.shellFor(project), g.treeOf(project), hosts).WithProgramShell(g.programShellFor(project)).WithTools(g.tools)
}

// programShellFor returns the function that runs the job of a gate_program in the new folder root: under the sandbox when the project has it on, else as before.
// Under the sandbox the job may also read the repository at from, its shared git folders and the source of the project, because it clones the head from there.
func (g projectGate) programShellFor(project string) gate.ProgramShell {
	return func(ctx context.Context, from, root, command string) (string, int) {
		if g.toolsErr != nil {
			return g.toolsErr.Error() + "\n", 1
		}

		if err := g.programs.CheckDisk(ctx, project); err != nil {
			return err.Error() + "\n", refusalCode(err)
		}

		if !g.sandbox.Applies(project, false) {
			out, code := g.programs.Shell(ctx, project, root, command, g.limit(project))

			return g.judge(ctx, project, out, code)
		}

		return g.judged(project).RunJob(ctx, project, from, root, []string{"sh", "-c", command}, nil, g.limit(project))
	}
}

// judged is the sandbox of a gate of the project, which judges the temporary folder before the sandbox deletes the folder of the gate.
func (g projectGate) judged(project string) gaterun.Sandbox {
	box := g.sandbox
	box.Judge = func(ctx context.Context, out string, code int) (string, int) { return g.judge(ctx, project, out, code) }

	return box
}

// judge makes a failed gate command one with no result when the temporary folder alone is under the disk floor.
func (g projectGate) judge(ctx context.Context, project, out string, code int) (string, int) {
	if code == 0 || g.tempFull == nil {
		return out, code
	}

	err := g.tempFull(ctx, project)
	if err == nil {
		return out, code
	}

	return out + "\nthe gate has no result, because this is a problem of the machine and not a failed gate: " + err.Error() + "\n", model.ExitDiskFull
}

// judgeReport gives no result to a gate of this machine with a failed step while the temporary folder is full. A command that exits 0 with a report
// that holds a failed test is such a gate: judge, which reads the exit code of the command, does not see it.
func (g projectGate) judgeReport(ctx context.Context, name string, project model.Project, result gate.Result) gate.Result {
	if result.Host != "" || !slices.ContainsFunc(result.Steps, func(step gate.Step) bool { return step.Status == gate.StatusFail }) {
		return result
	}

	reason, code := g.judge(ctx, name, "", 1)
	if code != model.ExitDiskFull {
		return result
	}

	return gate.NoResult(project, result, reason)
}

// refusalCode is the code of a gate that did not start on a machine under its disk floor. A low temporary folder alone gives no result, not a failed gate.
func refusalCode(err error) int {
	if errors.Is(err, host.ErrTempLow) {
		return model.ExitDiskFull
	}

	return 1
}

// limit is the time that a gate command of the project may run on this machine.
func (g projectGate) limit(project string) time.Duration {
	return cmp.Or(g.timeout, g.projects[project].LocalMaxRun())
}

// shellFor returns the function that runs the gate command of the project: under the sandbox when the project has it on and builds here, else as before.
// A sandboxed gate starts only when the disk holds the floor of the project (see localDisk), before the sandbox copies the tree.
func (g projectGate) shellFor(project string) func(context.Context, string, string) (string, int) {
	return func(ctx context.Context, dir, command string) (string, int) {
		if err := g.programs.CheckDisk(ctx, project); err != nil {
			return err.Error() + "\n", refusalCode(err)
		}

		if g.sandbox.Applies(project, false) {
			return g.judged(project).RunGate(ctx, project, dir, []string{"sh", "-c", command}, nil, g.limit(project))
		}

		out, code := g.programs.Shell(ctx, project, dir, command, g.limit(project))

		return g.judge(ctx, project, out, code)
	}
}

// gateRefusal gives the engine the refusal of a gate that would run on this machine under the sandbox when no enforcer can run here.
// The engine asks at the start of each gate step, so a refused gate reads no key, reuses no earlier pass and runs no program.
// program is true for a gate that names its own program. A project the config does not hold is not refused.
// refusal gives the reason for a project and a kind of gate, or "" when the gate runs.
func gateRefusal(projects map[string]config.Project, refusal cli.GateRefusal) func(string, bool) error {
	return func(project string, program bool) error {
		found, ok := projects[project]
		if !ok {
			return nil
		}

		if reason := refusal(found, program); reason != "" {
			return fmt.Errorf("%w: %s", errGateSandbox, reason)
		}

		return nil
	}
}

// Key reads the key of the gate that Run would start on the same folder.
func (g projectGate) Key(ctx context.Context, project, item, cluster, base, pinBase string) (flow.GateKey, error) {
	request, discard, err := g.requestAt(ctx, project, item, cluster, base, pinBase, "")
	if err != nil {
		return flow.GateKey{}, err
	}

	defer discard()

	key, err := gate.New(g.shellFor(project), g.treeOf(project), nil).Key(ctx, request)
	if err != nil {
		return flow.GateKey{}, fmt.Errorf("read the gate key of item %s: %w", item, err)
	}

	return flow.GateKey{ID: key.ID, Head: key.Head, Tree: key.Tree, BaseSHA: request.BaseSHA}, nil
}

// gateSteps gives the steps of a gate result to the engine.
func gateSteps(steps []gate.Step) []flow.GateStep {
	out := make([]flow.GateStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, flow.GateStep{Name: s.Name, Status: string(s.Status), RC: s.RC, Output: s.Output, Tests: s.Tests})
	}

	return out
}

// request names the project, the folder that the gate judges and, for a project with a build host, the URL that the host clones the repository from.
// The project in the request has the cluster that the run recorded as its build host, so the gate, its key and its host all use that cluster.
// An empty cluster is the default build host. A cluster that the project does not declare is refused.
// The caller calls the returned function when it is done with the folder. It is nil with an error.
func (g projectGate) request(ctx context.Context, project, item, cluster string) (gate.Request, func(), error) {
	found, err := g.onCluster(project, cluster)
	if err != nil {
		return gate.Request{}, nil, err
	}

	url, err := g.cloneURL(found)
	if err != nil {
		return gate.Request{}, nil, err
	}

	dir, discard, err := g.folder(ctx, project, item)
	if err != nil {
		return gate.Request{}, nil, err
	}

	return gate.Request{Project: found.Project, Dir: dir, CloneURL: url, Fetched: g.at != ""}, discard, nil
}

// requestAt is request for a gate of a head with a base. It reads the commit of the base branch here, and the request carries it: the gate never
// reads the base by its name. A known commit (the one that Key read for this gate) is used and no tip is read. The pin file is read from PinBase
// when it is set, else from Base, else from the base branch of the project.
func (g projectGate) requestAt(ctx context.Context, project, item, cluster, base, pinBase, known string) (gate.Request, func(), error) {
	request, discard, err := g.request(ctx, project, item, cluster)
	if err != nil {
		return gate.Request{}, nil, err
	}

	request.Base, request.PinBase, request.BaseSHA = base, pinBase, known
	if known != "" {
		return request, discard, nil
	}

	request.BaseSHA, err = g.anchor(ctx, request.Project, request.Dir, cmp.Or(pinBase, base, request.Project.BaseBranch))
	if err != nil {
		discard()

		return gate.Request{}, nil, err
	}

	return request, discard, nil
}

// onCluster returns the project with the cluster of the run as its build host, and the block of that cluster as its host block.
func (g projectGate) onCluster(project, cluster string) (config.Project, error) {
	found, ok := g.projects[project]
	if !ok {
		return config.Project{}, fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	chosen, err := found.HostFor(cluster)
	if err != nil {
		return config.Project{}, err
	}

	found.Project = found.On(chosen)

	return found, nil
}

// cloneURL returns the URL that a build host clones the repository of the project from: its source, else the URL of its forge. A project that builds here needs none, unless it has a gate_program: its gate reads the base commit from there.
func (g projectGate) cloneURL(project config.Project) (string, error) {
	if project.BuildHost == config.LocalHost && len(project.GateProgram) == 0 {
		return "", nil
	}

	url, err := worktree.CloneSource(project.Project, g.forge)
	if err != nil {
		return "", fmt.Errorf("find the repository of project %s: %w", project.Name, err)
	}

	return url, nil
}

// reads returns the git reads of the gate, over the git of the project programs and the clone that fetch fills.
func (g projectGate) reads() worktree.GateReads {
	return worktree.GateReads{Git: g.programs.Git, Fetch: g.fetch, Timeout: config.DefaultLocalMaxRun, Trees: g.programs.Trees}
}

// treeOf returns the reader of the worktree of an item of the project, which runs the git of the project.
func (g projectGate) treeOf(project string) func(context.Context, string) (gate.State, error) {
	return func(ctx context.Context, dir string) (gate.State, error) {
		state, err := g.reads().Tree(ctx, project, dir)

		return gate.State(state), err
	}
}

// gateWithState is the project gate with the read of the worktree state that the engine asks of its gate.
type gateWithState struct{ projectGate }

// State reads the folder that the gate judges with the reader of the project gate: the folder, the head, the tree of the head and whether it is clean.
func (g gateWithState) State(ctx context.Context, project, item string) (string, gate.State, error) {
	if g.at != "" {
		return g.stateAt(ctx, project, item)
	}

	dir, state, err := g.reads().State(ctx, project, item)

	return dir, gate.State(state), err
}

// stateAt is State for the gate of a commit: it reads a checkout of that commit and discards it.
func (g gateWithState) stateAt(ctx context.Context, project, item string) (string, gate.State, error) {
	dir, discard, err := g.folder(ctx, project, item)
	if err != nil {
		return "", gate.State{}, err
	}

	defer discard()

	state, err := g.treeOf(project)(ctx, dir)

	return dir, state, err
}

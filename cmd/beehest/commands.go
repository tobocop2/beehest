package main

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// engineCommands gives the engine the commands contract over the programs. It translates each request and each output at the engine boundary.
type engineCommands struct {
	run program.Programs
}

// Run runs the program of the request and returns what it printed and its exit code.
func (c engineCommands) Run(ctx context.Context, request flow.CommandRequest) (flow.CommandOutput, error) {
	out, err := c.run.Run(ctx, requestOf(request))

	return outputOf(out), err
}

// HostJobs gives the engine the two calls of a host job, or nil when the programs have no hosts.
func (c engineCommands) HostJobs() flow.HostJobRunner { //nolint:ireturn // the commands contract of the engine returns the interface
	jobs := c.run.HostJobs()
	if jobs == nil {
		return nil
	}

	return engineJobs{jobs: jobs}
}

// engineJobs is the host job runner of the engine over the host job runner of the programs.
type engineJobs struct {
	jobs program.HostJobRunner
}

// Submit starts the command of a request on its host and returns the id of the job.
func (j engineJobs) Submit(ctx context.Context, request flow.CommandRequest) (model.JobID, error) {
	return j.jobs.Submit(ctx, requestOf(request))
}

// Await waits for the job that Submit started and returns its end as the output of the command.
func (j engineJobs) Await(ctx context.Context, request flow.CommandRequest, id model.JobID) (flow.CommandOutput, error) {
	out, err := j.jobs.Await(ctx, requestOf(request), id)

	return outputOf(out), err
}

// requestOf translates the request of the engine to the request of the programs. The base branches of a gate call stay in the engine: no program reads them.
func requestOf(request flow.CommandRequest) program.Request {
	return program.Request{
		Project: request.Project, Item: request.Item, Run: request.Run, Host: request.Host, BuildHost: request.BuildHost,
		Timeout: request.Timeout, Gate: request.Gate, MaxNewProcesses: request.MaxNewProcesses,
		SlotClass: request.SlotClass, SlotCount: request.SlotCount, WholeHost: request.WholeHost, Place: request.Place, Stdin: request.Stdin, Env: request.Env,
		TreeStart: request.TreeStart, Sandbox: request.Sandbox, EmptyFolder: request.EmptyFolder, KeepEnd: request.KeepEnd, At: request.At,
	}
}

// outputOf translates the output of the programs to the output of the engine.
func outputOf(out program.Output) flow.CommandOutput {
	return flow.CommandOutput{Stdout: out.Stdout, Stderr: out.Stderr, RC: out.RC, Printed: out.Printed}
}

// sandboxOf gives the programs the runs of the gate sandbox.
func sandboxOf(box gaterun.Sandbox) program.Sandbox {
	return program.Sandbox{
		Applies: box.Applies,
		Asked: func(project string, asked *model.Sandbox) program.Box {
			boxed := box.Asked(project, asked)

			return program.Box{Run: boxed.Run, RunOwn: boxed.RunOwn}
		},
		Job: func(project string) program.Box {
			boxed := box.Asked(project, &model.Sandbox{Network: box.Projects[project].GateNetwork})

			return program.Box{Run: boxed.Run, RunOwn: boxed.RunOwn}
		},
	}
}

// cloneJobOf returns the job of a command that runs at a commit on a remote host: the clone of a host gate, from the same address, with the command in place of the gate.
func cloneJobOf(forges func(model.Project) (forge.Forge, error)) func(ctx context.Context, h host.Host, project model.Project, at, line string) (string, string, error) {
	return func(ctx context.Context, h host.Host, project model.Project, at, line string) (folder, command string, err error) {
		url, err := worktree.CloneSource(project, forges)
		if err != nil {
			return "", "", fmt.Errorf("find the repository of project %s: %w", project.Name, err)
		}

		return gate.CloneJob(ctx, h, project, url, at, host.JobKey(ctx), line)
	}
}

// wiringOf is what the programs need of the engine: the worktrees, the disk floor of the lanes, the gate sandbox and the hosts of the adapters.
func wiringOf(cfg config.Config, trees worktrees, box gaterun.Sandbox, table adapters) program.Wiring {
	return program.Wiring{
		Trees: treesOf(trees), Repos: trees.repos, Repository: repositoryOf(cfg.Projects), Git: trees.guard, Disk: trees.disk.check, Sandbox: sandboxOf(box), Checkout: box.Checkout, Clone: cloneJobOf(table.forge),
		JobEnv: agent.LoginEnv(config.ProcessEnv(), agent.Profile{}, ""), Host: table.host,
	}
}

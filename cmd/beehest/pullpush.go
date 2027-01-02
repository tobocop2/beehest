package main

import (
	"context"
	"os"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// pushing returns p with the pusher of its projects: it copies a head from the lane of an item under the enforcer of the project, and pushes from the push repository with the writer of the project when it has credentials, else as the owner (see writers.git).
func pushing(p pulls) pulls {
	clones := clonesOf(p.trees)
	clones.Project = p.projectOf
	clones.Forge = p.forge

	p.Pusher = worktree.Pusher{Clones: clones, Writer: pushWriterOf(p), Enforcer: pushEnforcerOf(p, gitreads.ChooseEnforcer), Program: pushProgramOf(os.Executable), Lane: worktree.LaneOf, Signers: pushSignersOf(p.trees)}

	return p
}

// pushSignersOf returns the identities that the commits of a run in the folder lane have: the one of the lane, and the one of the engine.
func pushSignersOf(trees worktrees) func(ctx context.Context, lane string) []agent.GitIdentity {
	return func(ctx context.Context, lane string) []agent.GitIdentity {
		return []agent.GitIdentity{trees.Identity(ctx, lane), {Name: flow.EngineName, Email: flow.EngineEmail}}
	}
}

// pushWriterOf returns the runner of p that pushes from the push repository dir to the address remote.
func pushWriterOf(p pulls) func(project, dir, remote string) proc.Runner {
	return func(project, dir, remote string) proc.Runner {
		return p.writers.git(p.projects, project, dir, remote, nil, worktree.PushEnv(dir), "GIT_DIR="+dir)
	}
}

// pushEnforcerOf returns the name of the enforcer that the sandbox_enforcer value of a project of p names.
func pushEnforcerOf(p pulls, choose func(name string) (sandbox.Enforcer, error)) func(project string) (string, error) {
	return func(project string) (string, error) {
		enforcer, err := choose(p.projects[project].SandboxEnforcer)
		if err != nil {
			return "", err
		}

		return enforcer.Name(), nil
	}
}

// pushProgramOf returns the upload-pack program that reads folder under the enforcer, run through the program that executable names.
func pushProgramOf(executable func() (string, error)) func(enforcer, folder string) (string, error) {
	return func(enforcer, folder string) (string, error) {
		self, err := executable()
		if err != nil {
			return "", err
		}

		return gitreads.UploadPackProgram(self, enforcer, folder), nil
	}
}

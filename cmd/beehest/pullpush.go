package main

import (
	"os"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// pushing returns p with the pusher of its projects: it copies a head from the lane of an item under the enforcer of the project, and pushes from the push
// repository with the writer of the project when it has credentials, else as the owner (see writers.git).
func pushing(p pulls) pulls {
	clones := clonesOf(p.trees)
	clones.Project = p.projectOf
	clones.Forge = p.forge

	p.Pusher = worktree.Pusher{Clones: clones, Writer: pushWriterOf(p), Enforcer: pushEnforcerOf(p), Program: pushProgramOf, Lane: laneOf}

	return p
}

// pushWriterOf returns the runner of p that pushes from the push repository dir to the address remote.
func pushWriterOf(p pulls) func(project, dir, remote string) proc.Runner {
	return func(project, dir, remote string) proc.Runner {
		return p.writers.git(p.projects, project, dir, remote, nil, worktree.PushEnv(dir), "GIT_DIR="+dir)
	}
}

// pushEnforcerOf returns the name of the enforcer that the sandbox_enforcer value of a project of p names.
func pushEnforcerOf(p pulls) func(project string) (string, error) {
	return func(project string) (string, error) {
		enforcer, err := chooseEnforcer(p.projects[project].SandboxEnforcer)
		if err != nil {
			return "", err
		}

		return enforcer.Name(), nil
	}
}

// pushProgramOf returns the upload-pack program that reads folder under the enforcer, run through the beehest program.
func pushProgramOf(enforcer, folder string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}

	return uploadPackProgram(self, enforcer, folder), nil
}

package main

import (
	"os"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

func newGateSandbox(projects map[string]config.Project, clones worktree.CloneLock, folders *fstree.Folders) gaterun.Sandbox {
	environ := model.EnvPairs(config.ProcessEnv())

	return gaterun.Sandbox{
		Projects: projects, Enforcer: gitreads.ChooseEnforcer, Home: os.UserHomeDir, Environ: environ, Clones: clones, Folders: folders, Developer: gitreads.DeveloperFolder(environ),
		Policy: gatePolicy(),
	}
}

// gatePolicy gives the gate sandbox the path rules and the git reads of the entry point.
func gatePolicy() gaterun.Policy {
	return gaterun.Policy{
		Source: sourceOf, RepositoryOf: repositoryOf, SharedGitDirs: sharedGitDirs, CredentialPaths: credentialPaths, WithSocket: withSocket, SocketOf: socketOf,
		ExpandAll: expandAll, ReadNote: readNote, WritablePaths: writablePaths, CommonOf: commonOf, ClosedPaths: worktree.ClosedPaths, WithoutSocket: withoutSocket,
		GitIdentity: worktree.GitIdentity, StartCarry: carryOf, TimedOut: gate.ExitTimedOut,
	}
}

// carryOf starts the carry of the test reports of a gate and returns the call that settles it.
func carryOf(pattern, from, to string) (gaterun.Settle, error) {
	carry, err := startCarry(pattern, from, to)

	return carry.settle, err
}

// sourceOf returns the clone that a disposable copy is made from, with its lock and the git of its project.
func sourceOf(hold worktree.UnderLock, git worktree.ProjectGit) worktree.Source {
	return worktree.Source{Hold: hold, Git: git, Paths: worktree.PathReader{RealPath: shell.RealPath, Inside: nameInside}}
}

// ownerOnly is the mode of the folders that beehest makes for gate copies.
const ownerOnly = 0o700

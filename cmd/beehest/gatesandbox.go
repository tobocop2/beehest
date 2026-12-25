package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// newGateSandbox builds the gate sandbox with no developer folder. The caller sets the one that developerFolder returns.
func newGateSandbox(projects map[string]config.Project, clones worktree.CloneLock, folders *fstree.Folders, git gitexec.Guard) gaterun.Sandbox {
	return gaterun.Sandbox{
		Projects: projects, Enforcer: gitreads.ChooseEnforcer, Home: os.UserHomeDir, Environ: model.EnvPairs(config.ProcessEnv()), Clones: clones, Folders: folders, Git: git,
		Policy: gatePolicy(),
	}
}

// errDeveloperFolder is the cause when the developer folder of Apple fails the rule of the sandbox_read paths. A run does not start.
var errDeveloperFolder = errors.New("no sandbox may read the developer folder of the Apple tools")

// developerFolder returns the developer folder that a gate and an agent step read, or "" when the machine has none. It looks the folder up once, with the
// environment of the process, and checks it against the credential paths of every project and runner of the config.
func (a adapters) developerFolder(cfg config.Config) (string, error) {
	env := config.ProcessEnv()

	return a.checkedFolder(gitreads.DeveloperFolder(model.EnvPairs(env)), cfg, os.UserHomeDir, env[model.SSHAgentVar])
}

// checkedFolder returns folder when a sandbox may read every path that a plan opens for it, by the rule of the sandbox_read paths. home finds the home folder, and
// socket is the one of the SSH agent.
func (a adapters) checkedFolder(folder string, cfg config.Config, home func() (string, error), socket string) (string, error) {
	if folder == "" {
		return "", nil
	}

	at, err := home()
	if err != nil {
		return "", fmt.Errorf("find the home folder to check the developer folder %s: %w", folder, err)
	}

	deny := withSocket(a.closedFolders(cfg, at), socket)
	plan, _ := sandbox.Plan{}.WithDeveloper(folder, "")

	for _, path := range plan.Read {
		if fault := readFault(path, at, deny); fault != "" {
			return "", fmt.Errorf("%w: for %s it reads %s, which %s. Unset DEVELOPER_DIR, or set it to the folder of Xcode or the Command Line Tools. "+
				"If it is not set, select that folder with xcode-select", errDeveloperFolder, folder, path, fault)
		}
	}

	return folder, nil
}

// closedFolders returns the credential paths that hold for any step or gate of the config: the engine list, sandbox_deny of each project and the config folder of each runner.
// A config folder that is or holds the home folder is left out: it would close each folder under the home folder, and the rule has the home folder already.
func (a adapters) closedFolders(cfg config.Config, home string) []string {
	var extra []string

	for _, project := range cfg.Projects {
		extra = append(extra, project.SandboxDeny...)
	}

	steps := agents{home: func() (string, error) { return home, nil }}

	for _, runner := range cfg.Runners {
		folder, _ := steps.configFolder(runner, a.agent(runner.Agent))
		if folder != "" && !within(model.ExpandHome(folder, home), home) {
			extra = append(extra, folder)
		}
	}

	return credentialPaths(home, "", extra)
}

// gatePolicy gives the gate sandbox the path rules and the git reads of the entry point.
func gatePolicy() gaterun.Policy {
	return gaterun.Policy{
		Source: sourceOf, RepositoryOf: repositoryOf, SharedGitDirs: sharedGitDirs, CredentialPaths: credentialPaths, WithSocket: withSocket, SocketOf: socketOf,
		ExpandAll: expandAll, ReadNote: loginPlaces{}.readNote, WritablePaths: writablePaths, CommonOf: commonOf, ClosedPaths: worktree.ClosedPaths, WithoutSocket: withoutSocket,
		GitIdentity: worktree.GitIdentity, StartCarry: carryOf,
	}
}

// carryOf starts the carry of the test reports of a gate and returns the call that settles it.
func carryOf(patterns []string, from, to string) (gaterun.Settle, error) {
	carry, err := startCarry(patterns, from, to)

	return carry.settle, err
}

// sourceOf returns the clone that a disposable copy is made from, with its lock and the git of its project.
func sourceOf(hold worktree.UnderLock, git worktree.ProjectGit) worktree.Source {
	return worktree.Source{Hold: hold, Git: git, Paths: worktree.PathReader{RealPath: shell.RealPath, Inside: nameInside}}
}

// ownerOnly is the mode of the folders that beehest makes for gate copies.
const ownerOnly = 0o700

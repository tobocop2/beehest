// Package cli builds the beehest command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ci"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
)

const (
	exitOK    = 0
	exitError = 1

	commandName = "beehest"
	shortHelp   = "Take a backlog of issues to reviewed, gated pull requests with any coding agent"
)

// BuildInfo describes the running binary.
type BuildInfo struct {
	Version string
	// Modules are the step modules of the binary. The check of a workflow file reads the builtins that they declare, and the engine runs them.
	Modules []step.Module
	// Adapters builds the tracker, the forge and the claim store of a project and returns why it cannot. A nil value skips the check.
	Adapters func(context.Context, model.Project) error
	// Registry is the names, blocks and tools of the adapters that the build registered. The config validates a project against it.
	Registry config.Adapters
	// Hooks reads the hook input of each agent CLI, by agent name, for the command guard.
	Hooks map[model.Agent]agent.HookDecoder
	// Items opens the item list of a project, by the tracker that owns the list. A nil value leaves the item commands out.
	Items map[model.TrackerName]ItemOpener
	// Doctor reads what the doctor command checks outside the process: the Keychain, the tools and the logins.
	Doctor Doctor
	// Flow opens the engine and the client of the run, status, answer, resume and cancel commands.
	Flow Flow
	// GateRefusal says why a gate does not run here. A nil value reads as: no sandbox enforcer can run here.
	GateRefusal GateRefusal
	// OwnProgram builds the effects of the gate command, which judges a pull request with its own gate program. A nil value leaves the command out.
	OwnProgram OwnProgram
	// Console gives the input of the gate command and says whether the input and the output are a terminal. A nil value reads the process.
	Console Console
	// GateList derives the gate steps of the CI workflow files of the project's CI system. A nil value leaves the check gate-list command out.
	GateList ci.Reader
}

// newRootCommand builds the command tree. ctx is the context of the commands that call out. env is the process environment, read once by the caller.
func newRootCommand(ctx context.Context, info BuildInfo, env map[string]string, stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           commandName,
		Short:         shortHelp,
		Version:       info.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetVersionTemplate("{{.Name}} {{.Version}}\n")
	root.PersistentPreRunE = checkOldNames(env, stderr)

	root.AddCommand(newCheckCommand(ctx, env, info.Modules, info.Adapters, info.Registry, info.GateRefusal, info.GateList, info.Hooks), newDoctorCommand(ctx, env, info.Doctor, info.Registry), newInitCommand(ctx, env), newWorkflowCommand(info.Modules))
	commands := flowCommands{ctx: ctx, env: env, modules: info.Modules, version: info.Version, factory: info.Flow, items: info.Items, registry: info.Registry, ownProgram: info.OwnProgram, console: info.Console}
	commands.add(root)
	commands.addItems(root)

	return root
}

// readsNoFolder is the annotation of a command that reads no config folder and no state folder.
const readsNoFolder = "beehest/reads-no-folder"

// checkOldNames is the hook that every command passes before it reads a config folder or a state folder, so one check says what the rename to beehest left behind.
// A command with no --config flag chose no config folder.
// A command that reads no folder passes without the check: the help command, the shell completion commands, and the hook command of an agent, which must end with exit code 2 on every refusal and never with exit code 1.
func checkOldNames(env map[string]string, stderr io.Writer) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, _ []string) error {
		if readsNoFolderCommand(command) {
			return nil
		}

		chosen := ""
		if flag := command.Flags().Lookup(configFlag); flag != nil {
			chosen = flag.Value.String()
		}

		return config.CheckOldNames(env, chosen, stderr)
	}
}

// readsNoFolderCommand reports whether the command, or the command that it belongs to, reads no folder: help, the completion commands that cobra adds, or a command with the annotation.
func readsNoFolderCommand(command *cobra.Command) bool {
	for current := command; current != nil; current = current.Parent() {
		switch current.Name() {
		case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
			return true
		}

		if current.Annotations[readsNoFolder] != "" {
			return true
		}
	}

	return false
}

// Execute runs the command line and returns the process exit code.
func Execute(ctx context.Context, args []string, info BuildInfo, env map[string]string, stdout, stderr io.Writer) int {
	if err := config.RefuseDBOSVariables(env); err != nil {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", commandName, err)

		return exitError
	}

	root := newRootCommand(ctx, info, env, stdout, stderr)
	root.SetArgs(args)

	if err := root.ExecuteContext(ctx); err != nil {
		var exit *ExitError
		if !errors.As(err, &exit) {
			// A failed write to stderr has no recovery.
			_, _ = fmt.Fprintf(stderr, "%s: %v\n", commandName, err)
		}

		return exitCode(err)
	}

	return exitOK
}

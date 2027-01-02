// Package cli builds the beehest command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/ci"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
)

const (
	exitOK    = 0
	exitError = 1

	commandName = "beehest"
	shortHelp   = "Run your agents through a process you write as a Starlark workflow"
)

// BuildInfo describes the running binary.
type BuildInfo struct {
	Version string
	// Modules are the step modules of the binary. The check of a workflow file reads the builtins that they declare, and the engine runs them.
	Modules []step.Module
	// Adapters builds the tracker, the forge and the claim store of a project and returns why it cannot. A nil value skips the check.
	Adapters func(context.Context, model.Project) error
	// RunnerSkills reads the skill folder of a runner for the dry run of a workflow. A nil value skips the check.
	RunnerSkills RunnerSkills
	// RunnerSandbox says why a step does not start on a runner for its sandbox, for the dry run of a workflow. A nil value skips the check.
	RunnerSandbox RunnerSandbox
	// SandboxRead judges the sandbox_read paths of the projects for the check of the config folder. A nil value skips the check.
	SandboxRead SandboxRead
	// Registry is the names, blocks and tools of the adapters that the build registered. The config validates a project against it.
	Registry config.Adapters
	// Items opens the item list of a project, by the tracker that owns the list. A nil value leaves the item commands out.
	Items map[model.TrackerName]ItemOpener
	// Hosts drains and resumes the build hosts. A nil value leaves the host commands out.
	Hosts HostDrains
	// Doctor reads what the doctor command checks outside the process: the Keychain, the tools and the logins.
	Doctor Doctor
	// Flow opens the engine and the client of the run, status, answer, resume and cancel commands.
	Flow Flow
	// GateRefusal says why a gate does not run here. A nil value reads as: no sandbox enforcer can run here.
	GateRefusal GateRefusal
	// OwnProgram builds the effects of the gate command, which judges a pull request with its own gate program. A nil value leaves the command out.
	OwnProgram OwnProgram
	// Console gives the input of the gate command and of the follow view, and says whether the input and the output are a terminal. A nil value reads the process.
	Console Console
	// GateList derives the gate steps of the CI workflow files of the project's CI system. A nil value leaves the check gate-list command out.
	GateList ci.Reader
	// Agents are the agents that init can set up.
	Agents InitAgents
	// InterruptIgnored says that SIGINT was ignored when the process started, so it does not stop run or serve.
	InterruptIgnored bool
	// HangupStops says that SIGHUP was not ignored when the process started, so it stops run and serve.
	HangupStops bool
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

	root.AddCommand(newCheckCommand(ctx, env, info.Modules, info.Adapters, info.RunnerSkills, info.RunnerSandbox, info.SandboxRead, info.Registry, info.GateRefusal, info.GateList), newDoctorCommand(ctx, env, info.Doctor, info.Registry), newInitCommand(ctx, env, info), newWorkflowCommand(info.Modules), newVersionCommand(info.Version))
	commands := flowCommands{ctx: ctx, env: env, modules: info.Modules, version: info.Version, factory: info.Flow, items: info.Items, registry: info.Registry, ownProgram: info.OwnProgram, console: info.Console.orProcess(), interruptIgnored: info.InterruptIgnored, hangupStops: info.HangupStops}
	commands.add(root) //nolint:contextcheck // the commands hold the context of the program, and a command that sends takes its limited context from it
	commands.addItems(root)
	hostCommands{ctx: ctx, env: env, registry: info.Registry, drains: info.Hosts}.add(root)

	return root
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

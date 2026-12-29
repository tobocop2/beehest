// Command beehest is the composition root: it wires the packages together and runs the CLI.
package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/ci/githubactions"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox/enforcers"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// version is set by -ldflags at release build; gochecknoglobals allows this name.
var version = "dev"

// privateUmask makes every file and folder beehest creates private to the user.
const privateUmask = 0o077

func main() {
	// A copy of beehest that git starts as upload-pack runs it under the sandbox enforcer and exits.
	std := gitreads.HelperIO{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if code, helper := gitreads.RunUploadPack(context.Background(), os.Args, config.ProcessEnv(), gitreads.MachineTools(), std); helper {
		os.Exit(code)
	}

	// A copy of beehest started by the Landlock enforcer applies its rules and replaces itself with the command. It comes back here only when the command did not start.
	if code, helper := landlock.RunHelper(os.Args, os.Stderr); helper {
		os.Exit(code)
	}

	syscall.Umask(privateUmask)

	ctx, stop := stopContext()
	env := config.ProcessEnv()
	code := cli.Execute(ctx, os.Args[1:], buildInfo(env, resolveVersion(version, debug.ReadBuildInfo), flowFactory()), env, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// stopContext returns a context that ends at a stop signal. It takes SIGINT also when beehest was started with it ignored, as a script does for a program in
// the background: a program that beehest starts then gets the default SIGINT, on which an agent at a limit writes its cost.
func stopContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// buildInfo wires the adapters, the doctor and the item list to the command line, with the flow given.
func buildInfo(env map[string]string, version string, flow cli.Flow) cli.BuildInfo {
	table := newAdapters(proc.NewExecRunner("bd", ""), func() (string, error) { return config.StateDir(env) }, env)

	return cli.BuildInfo{
		Version:  version,
		Modules:  stepModules(),
		Adapters: table.check,

		RunnerSkills:  runnerSkills(table, os.UserHomeDir),
		RunnerSandbox: runnerSandbox(table, env),
		Registry:      table.registry(),
		Items:         table.itemOpener(),
		Hosts:         hostDrains{table: table, by: person, now: time.Now},
		Doctor:        newDoctor(table, newSecurityRunner()),
		Flow:          flow,
		Agents:        initAgents(agentEntries(nil)),

		GateRefusal: enforcers.Refusal,
		OwnProgram:  ownProgramFor,
		GateList:    githubactions.Derive,
	}
}

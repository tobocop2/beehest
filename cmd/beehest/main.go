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

	// Read before stopContext takes the signal: a signal that the process takes no longer reads as ignored.
	hangupStops := !signal.Ignored(syscall.SIGHUP)
	ctx, stop, interruptIgnored := stopContext()
	env := config.ProcessEnv()
	info := buildInfo(env, resolveVersion(version, debug.ReadBuildInfo), flowFactory())
	info.InterruptIgnored, info.HangupStops = interruptIgnored, hangupStops
	code := cli.Execute(ctx, os.Args[1:], info, env, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// stopContext returns a context that ends at a stop signal, and reports whether SIGINT was ignored at the start. SIGINT or SIGHUP that was ignored at the
// start, as under nohup, ends nothing. beehest still takes it and drops it, so a program that beehest starts gets the default handling.
func stopContext() (context.Context, context.CancelFunc, bool) {
	interruptIgnored := signal.Ignored(os.Interrupt)
	stops, dropped := []os.Signal{syscall.SIGTERM}, make(chan os.Signal, 1)

	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGHUP} {
		if signal.Ignored(sig) {
			signal.Notify(dropped, sig)
		} else {
			stops = append(stops, sig)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), stops...)

	return ctx, stop, interruptIgnored
}

// buildInfo wires the adapters, the doctor and the item list to the command line, with the flow given.
func buildInfo(env map[string]string, version string, flow cli.Flow) cli.BuildInfo {
	table := newAdapters(proc.NewExecRunner("bd", ""), func() (string, error) { return config.StateDir(env) }, env)

	return cli.BuildInfo{
		Version:  version,
		Modules:  stepModules(),
		Adapters: projectCheck(env),

		RunnerSkills:  runnerSkills(table, os.UserHomeDir),
		RunnerSandbox: runnerSandbox(table, env),
		SandboxRead:   sandboxRead(table, env),
		Registry:      table.registry(),
		Items:         table.itemOpener(),
		Hosts:         hostDrains{table: table, by: person, now: time.Now},
		Doctor:        newDoctor(table, newSecurityRunner()),
		Flow:          flow,
		Agents:        initAgents(agentEntries(nil)),
		GateRefusal:   enforcers.Refusal,
		OwnProgram:    ownProgramFor,
		GateList:      githubactions.Derive,
	}
}

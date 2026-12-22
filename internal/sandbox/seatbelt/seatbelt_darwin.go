//go:build darwin

package seatbelt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// sandboxExec is the program that applies a profile to a command. It is at this path on every macOS.
const sandboxExec = "/usr/bin/sandbox-exec"

// signalBase is added to the signal number for the exit code of a command that a signal ended.
const signalBase = 128

// notFound is the exit code of a shell for a program that is not found.
const notFound = 127

// probeLimit is the time that a probe child may run.
const probeLimit = 30 * time.Second

// Enforcer runs a command under sandbox-exec. The field is the path of sandbox-exec, which a test replaces.
type Enforcer struct {
	program string
}

// New returns the Seatbelt enforcer.
func New() Enforcer { return Enforcer{program: sandboxExec} }

// Name returns Name.
func (Enforcer) Name() string { return Name }

// Check says whether sandbox-exec is here and applies a profile, and proves the confinement in two throw-away children: one runs a program that the plan
// lets it run, and one tries to write a file outside the plan and must fail. A system that refuses the profile, or a profile that does not confine,
// makes Check fail, so the gate is refused and never runs unconfined.
func (e Enforcer) Check() error {
	if _, err := os.Stat(e.program); err != nil {
		return fmt.Errorf("%w: %s is missing (Apple deprecated it, and a macOS without it cannot run this enforcer): %w", sandbox.ErrUnavailable, e.program, err)
	}

	if err := e.probe(); err != nil {
		return fmt.Errorf("%w: %w", sandbox.ErrUnavailable, err)
	}

	return nil
}

// probe runs a program that does nothing, and then a write outside the plan, under a plan that reads the system folders only.
func (e Enforcer) probe() error {
	ctx, cancel := context.WithTimeout(context.Background(), probeLimit)
	defer cancel()

	folder, err := os.MkdirTemp("", "beehest-seatbelt-probe-")
	if err != nil {
		return fmt.Errorf("make the folder of the probe: %w", err)
	}
	defer os.RemoveAll(folder)

	return e.confines(ctx, folder)
}

// confines runs a program that the plan lets it run, and then a write to a file in folder, which the plan does not list.
func (e Enforcer) confines(ctx context.Context, folder string) error {
	code, out, err := e.try(ctx, "true")
	if err != nil {
		return fmt.Errorf("sandbox-exec cannot start a program under the profile: %w", err)
	}

	if code != 0 {
		return fmt.Errorf("sandbox-exec cannot run a program under the profile (exit %d): %s", code, out)
	}

	target := filepath.Join(folder, "outside")

	code, _, err = e.try(ctx, "sh", "-c", "echo x > "+target)
	if _, statErr := os.Stat(target); err != nil || code == 0 || statErr == nil {
		return errors.Join(fmt.Errorf("sandbox-exec does not refuse a write outside the plan, or cannot start a program under the profile (exit %d)", code), err)
	}

	return nil
}

// try runs a program of the system under a plan that reads the system folders only, and returns its exit code and what it printed.
func (e Enforcer) try(ctx context.Context, argv ...string) (code int, out string, err error) {
	var printed strings.Builder

	code, err = e.Run(ctx, sandbox.Plan{Read: sandbox.SystemRead()}, 0, sandbox.Command{
		Argv: argv, Dir: "/", Env: []string{"PATH=/usr/bin:/bin"}, Stdout: &printed, Stderr: &printed,
	})

	return code, strings.TrimSpace(printed.String()), err
}

// Run starts the command under sandbox-exec in its own process group and waits for it. sandbox-exec becomes the command, so the exit code is the one of
// the command. A program that is not found gives 127 and runs no code.
func (e Enforcer) Run(ctx context.Context, plan sandbox.Plan, proxyPort int, cmd sandbox.Command) (int, error) {
	child, err := e.Start(ctx, plan, proxyPort, cmd)

	var missing missingProgram
	if errors.As(err, &missing) {
		fmt.Fprintf(sandbox.OrDiscard(cmd.Stderr), "beehest sandbox: %v. The command did not start.\n", missing.err)

		return notFound, nil
	}

	if err != nil {
		return 0, err
	}

	proc.NoteStarted(ctx, child, "")

	return codeOf(child.Wait())
}

// Start starts the command under sandbox-exec in its own process group and returns it without waiting. sandbox-exec becomes the command, so Wait gives the
// exit code of the command. A program that is not found is a missingProgram error.
func (e Enforcer) Start(ctx context.Context, plan sandbox.Plan, proxyPort int, cmd sandbox.Command) (*exec.Cmd, error) {
	program, err := admit(plan, cmd)
	if err != nil {
		return nil, err
	}

	child := e.process(ctx, arguments(plan, proxyPort, program, cmd.Argv[1:]), cmd)
	if err := child.Start(); err != nil {
		return nil, fmt.Errorf("start sandbox-exec: %w", err)
	}

	return child, nil
}

// process makes the sandbox-exec process with args, in its own process group, with the environment, the working folder and the streams of cmd.
func (e Enforcer) process(ctx context.Context, args []string, cmd sandbox.Command) *exec.Cmd {
	child := proc.GroupCommand(ctx, e.program, args, cmd.Dir)
	child.Env = append([]string{}, cmd.Env...)
	child.Stdin, child.Stdout, child.Stderr = cmd.Stdin, sandbox.OrDiscard(cmd.Stdout), sandbox.OrDiscard(cmd.Stderr)

	return child
}

// arguments returns the arguments of sandbox-exec: the profile, one -D for each parameter, then the program and its arguments.
func arguments(plan sandbox.Plan, proxyPort int, program string, rest []string) []string {
	text, defines := Profile(plan, proxyPort)
	args := []string{"-p", text}

	for _, define := range defines {
		args = append(args, "-D", define)
	}

	return append(append(args, program), rest...)
}

// codeOf turns the result of waiting for the child into an exit code: 0 for success, the code of the command, or 128 plus the signal number for a command
// that a signal ended. The error is not nil when sandbox-exec itself did not start.
func codeOf(err error) (int, error) {
	if err == nil {
		return 0, nil
	}

	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		return 0, fmt.Errorf("start sandbox-exec: %w", err)
	}

	if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return signalBase + int(status.Signal()), nil
	}

	return exited.ExitCode(), nil
}

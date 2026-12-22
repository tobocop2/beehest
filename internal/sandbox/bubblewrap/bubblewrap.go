// Package bubblewrap runs a command under one bubblewrap that closes every write outside the write paths of a plan. It is the outer layer of a CLI whose
// own sandbox closes the reads and the network, so it leaves both open, and the table of sandbox_enforcer does not hold it.
package bubblewrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Name is the name of this enforcer. It is not a value of sandbox_enforcer.
const Name = "bubblewrap"

// Program is the bubblewrap program that the enforcer looks up on the search path.
const Program = "bwrap"

// privateTmp is the folder that the command gets as a new, empty tmpfs, so a write there never reaches the folder of the host.
const privateTmp = "/tmp"

// probeLimit is the time that the probe of Check may run.
const probeLimit = 30 * time.Second

// signalBase is added to the signal number for the exit code of a command that a signal ended.
const signalBase = 128

// freshMounts are the folders that bubblewrap mounts new, with their own device files and process files, so a write path in them needs no bind.
func freshMounts() []string { return []string{"/dev", "/proc"} }

// Enforcer runs a command under bubblewrap. path is the search path in which it finds Program.
type Enforcer struct {
	path string
}

// New returns the enforcer that finds Program in the colon-separated folders of path.
func New(path string) Enforcer { return Enforcer{path: path} }

// Name returns Name.
func (Enforcer) Name() string { return Name }

// argsFor returns the options of bubblewrap for a plan: the whole root read only, a new /dev and /proc, a new empty /tmp, each read path in /tmp read only, and
// each write path writable. A path inside another one is bound after it. A read path in a write path gets no bind, so it is writable. A path that does not
// exist is skipped. A plan with CloseNetwork gets a new network space, which holds a loopback device and no address, so the command reaches no listener of the host.
func argsFor(plan sandbox.Plan) []string {
	args := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", privateTmp}
	if plan.CloseNetwork {
		args = append(args, "--unshare-net")
	}

	writable := binds(plan)
	for _, path := range slices.Sorted(maps.Keys(writable)) {
		option := "--ro-bind-try"
		if writable[path] {
			option = "--bind-try"
		}

		args = append(args, option, path, path)
	}

	return args
}

// binds maps each path that the command needs bound to true when it may write it: each write path outside the fresh mounts, and each read path in /tmp that
// is in none of those write paths.
// A path that is not absolute names no folder of the plan, and bubblewrap would take it from its own folder, so it gets no bind.
func binds(plan sandbox.Plan) map[string]bool {
	writable := map[string]bool{}

	for _, path := range plan.Write {
		if path = filepath.Clean(path); filepath.IsAbs(path) && !slices.ContainsFunc(freshMounts(), func(dir string) bool { return within(path, dir) }) {
			writable[path] = true
		}
	}

	writes := slices.Collect(maps.Keys(writable))

	for _, path := range plan.Read {
		path = filepath.Clean(path)
		if filepath.IsAbs(path) && within(path, privateTmp) && !slices.ContainsFunc(writes, func(dir string) bool { return within(path, dir) }) {
			writable[path] = false
		}
	}

	return writable
}

// within reports whether path is dir or lies inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// Check says whether bubblewrap runs here: it starts a command that does nothing under the options of an empty plan.
func (e Enforcer) Check() error {
	ctx, cancel := context.WithTimeout(context.Background(), probeLimit)
	defer cancel()

	var out bytes.Buffer

	child, err := e.Start(ctx, sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: []string{"PATH=/usr/bin:/bin"}, Stdout: &out, Stderr: &out})
	if err == nil {
		err = child.Wait()
	}

	if err != nil {
		return fmt.Errorf("%w: %s cannot start a sandbox (%w): %s", sandbox.ErrUnavailable, Program, err, strings.TrimSpace(out.String()))
	}

	return nil
}

// Run starts the command as Start does and waits for it. It returns the exit code of the command, or 128 plus the signal number when a signal ended it.
func (e Enforcer) Run(ctx context.Context, plan sandbox.Plan, proxyPort int, cmd sandbox.Command) (int, error) {
	child, err := e.Start(ctx, plan, proxyPort, cmd)
	if err != nil {
		return 0, err
	}

	proc.NoteStarted(ctx, child, cmd.Scope)

	err = child.Wait()
	if err == nil {
		return 0, nil
	}

	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		return 0, fmt.Errorf("wait for %s: %w", Program, err)
	}

	return codeOf(exited), nil
}

// codeOf returns the exit code of a process that ended, or 128 plus the signal number when a signal ended it.
func codeOf(exited *exec.ExitError) int {
	if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() { // Sys holds the wait status of the platform
		return signalBase + int(status.Signal())
	}

	return exited.ExitCode()
}

// Start starts the command under bubblewrap in its own process group, with the environment, folder, input and output of the command, and does not wait.
// The proxy port is not used: the network stays open unless the plan sets CloseNetwork. A plan with DenyRead patterns is refused, because bubblewrap cannot close a file that may not exist yet.
func (e Enforcer) Start(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	if len(plan.DenyRead) > 0 {
		return nil, fmt.Errorf("%s cannot close a file that matches a deny pattern, so the step did not start. Run the step under another enforcer", Program)
	}

	program, err := proc.LookPath(Program, e.path)
	if err != nil {
		return nil, fmt.Errorf("%s is not installed: %w", Program, err)
	}

	child := proc.GroupCommand(ctx, program, slices.Concat(argsFor(plan), cmd.Argv), cmd.Dir)
	child.Env, child.Stdin = cmd.Env, cmd.Stdin
	child.Stdout, child.Stderr = sandbox.OrDiscard(cmd.Stdout), sandbox.OrDiscard(cmd.Stderr)

	if err := startInScope(ctx, child, cmd.Scope); err != nil {
		return nil, err
	}

	return child, nil
}

// startInScope starts child, inside the scope when scope names one.
func startInScope(ctx context.Context, child *exec.Cmd, scope string) error {
	if err := proc.Scope(ctx, child, scope); err != nil {
		return err
	}

	if err := child.Start(); err != nil {
		return fmt.Errorf("start %s: %w", Program, err)
	}

	return nil
}

//go:build linux

package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CapMeaning says in words what max_new_processes limits on this system. It is a format with the cap as its one number.
const CapMeaning = "at most %d tasks, threads included, in the tree of the command besides the command itself"

// scopeStopTimeout is the longest wait for the kill of a scope.
const scopeStopTimeout = 10 * time.Second

// scopeDescription is the description of a scope. Without it, systemd-run takes the words of the command, which hold the environment of the command, so the status of the unit would show every variable.
const scopeDescription = "a step of beehest"

// envBinary starts a program with exactly the environment it is given.
const envBinary = "/usr/bin/env"

// platformHooks holds the programs that a capped command needs. A zero value means the system programs; tests supply others.
type platformHooks struct {
	systemdRun string
	systemctl  string
	unitPrefix string
	cgroupRoot string
}

func (h platformHooks) run() string { return orDefault(h.systemdRun, "systemd-run") }

func (h platformHooks) ctl() string { return orDefault(h.systemctl, "systemctl") }

func (h platformHooks) prefix() string { return orDefault(h.unitPrefix, unitPrefix) }

// cgroupDir is the folder of the cgroup of the user manager, which holds the cgroups of the user scopes.
func (h platformHooks) cgroupDir() string {
	uid := os.Getuid()

	return orDefault(h.cgroupRoot, fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service", uid, uid))
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}

	return value
}

// Tree describes the limits of the tree of processes that one started command makes.
// MaxNewProcesses is the count of tasks (threads count) that the tree may hold besides the command itself.
// Env is the whole environment of the command. Nil means the environment of this process.
type Tree struct {
	MaxNewProcesses int
	Env             []string
	// mark is the file that the scope removes before it starts the command, or "" (see ExpectStart).
	mark string
}

// markScript removes the file that the shell has as its name, and then becomes the command.
const markScript = `/bin/rm -f -- "$0" && exec "$@"`

// markMode lets the owner alone read and write a mark file.
const markMode = 0o600

// markOf is the mark file of the scope unit.
func markOf(unit string) string { return filepath.Join(os.TempDir(), unit+".not-started") }

// ExpectStart marks the command of the scope unit as not started. Scope removes the mark inside the scope, just before the command starts. So started, which
// the caller calls once after the command ended, says whether the command ran, whatever it printed. An empty unit is no scope, and its command counts as run.
func ExpectStart(unit string) (started func() bool, err error) {
	if unit == "" {
		return func() bool { return true }, nil
	}

	mark := markOf(unit)
	if err := os.WriteFile(mark, nil, markMode); err != nil {
		return nil, fmt.Errorf("mark the start of the systemd scope %s: %w", unit, err)
	}

	return func() bool { return errors.Is(os.Remove(mark), fs.ErrNotExist) }, nil
}

// ScopeAdvice names the likely cause and the fix when the scope of one command does not start after the check of the run was good.
func ScopeAdvice() string { return probeAdvice(busEnv(), "set agents.reap_leftovers = False") }

// scopedCommand returns a command for binary that runs in its own process group, inside a new systemd user scope named unit. A cap of tree above zero sets TasksMax to the cap plus one.
// The kernel counts the tasks of that control group alone, so other programs of the user do not use the cap. A canceled context kills the process group and then stops the scope, which
// kills every process in it, also one that left the process group with setsid. If the scope cannot start, the call fails and the command does not run: a cap that counts the wrong thing is refused.
// The runner uses it for a step that sets a cap or asks to reap. An agent run and the enforcers of the sandbox use Scope, and a job on another host takes no scope.
func (h platformHooks) scopedCommand(ctx context.Context, binary string, args []string, dir string, tree Tree, unit string) (*exec.Cmd, error) {
	expands, err := h.probe(ctx, tree.MaxNewProcesses > 0)
	if err != nil {
		return nil, err
	}

	cmd := GroupCommand(ctx, h.run(), scopeArgs(expands, unit, binary, args, tree), dir)
	if tree.Env != nil {
		cmd.Env = busEnv()
	}

	cmd.Cancel = h.cancelScope(ctx, cmd, unit)

	return cmd, nil
}

// Scope rewrites cmd, which is built and not started, so that it runs in the systemd user scope unit. The program becomes systemd-run, the command gets its whole
// environment through env, and systemd-run gets the two variables of the user bus. The process group, the folder, the cancel and the streams of cmd stay.
// It starts a test scope first and returns the error of that probe, which names the fix. A command that has no program, and an empty unit, stay as they are.
func Scope(ctx context.Context, cmd *exec.Cmd, unit string) error {
	return platformHooks{}.scope(ctx, cmd, unit)
}

// StopScope kills every process of the scope unit with a hard kill as the fallback. A scope that is not loaded is no failure.
func StopScope(ctx context.Context, unit string) error {
	return platformHooks{}.stopScope(ctx, unit)
}

// scope is Scope with the programs of h.
func (h platformHooks) scope(ctx context.Context, cmd *exec.Cmd, unit string) error {
	if unit == "" || cmd.Err != nil {
		return nil
	}

	expands, err := h.probe(ctx, false)
	if err != nil {
		return err
	}

	tree := Tree{Env: append([]string{}, cmd.Environ()...)}
	if _, err := os.Stat(markOf(unit)); err == nil {
		tree.mark = markOf(unit)
	}

	wrapped := exec.CommandContext(ctx, h.run(), scopeArgs(expands, unit, cmd.Path, cmd.Args[1:], tree)...) //nolint:gosec // the program name comes from the test hooks only; the words are those of cmd
	cmd.Path, cmd.Args, cmd.Err = wrapped.Path, wrapped.Args, wrapped.Err
	cmd.Env = busEnv()

	return nil
}

// cancelScope returns the cancel of a command in a scope: it kills the process group, then the scope. The group goes first, because systemctl can hang.
func (h platformHooks) cancelScope(ctx context.Context, cmd *exec.Cmd, unit string) func() error {
	return func() error {
		killErr := KillGroupNoted(ctx, cmd)
		stopErr := h.stopScope(ctx, unit)

		if stopErr == nil {
			return killErr
		}

		return errors.Join(stopErr, killErr)
	}
}

// scopeArgs returns the arguments of systemd-run: the scope with its cap when the tree has one, then the command. A command with its own environment starts through env, so that no variable
// of this process reaches it, also none that systemd-run itself needs. A command with the environment of this process inherits it, so that no value of it shows in an argument list, except the invocation ID of systemd. expands is true for a systemd-run that expands the words of the command.
func scopeArgs(expands bool, unit, binary string, args []string, tree Tree) []string {
	inner := inEnvironment(tree.Env, append([]string{binary}, args...))

	if tree.mark != "" {
		inner = append([]string{"/bin/sh", "-c", markScript, tree.mark}, inner...)
	}

	head := []string{userFlag, "--scope", "--collect", "--quiet", "--unit=" + unit, "--description=" + scopeDescription}
	if tree.MaxNewProcesses > 0 {
		head = append(head, "-p", "TasksMax="+strconv.Itoa(tree.MaxNewProcesses+1))
	}

	if expands {
		inner = literalWords(inner)
	}

	return append(append(head, "--"), inner...)
}

// inEnvironment returns the words of a command with its environment env. A nil env is the environment of this process, which the scope inherits.
func inEnvironment(env, command []string) []string {
	if env == nil {
		return append(ownInvocation(), command...)
	}

	return append(append([]string{envBinary, "-i"}, env...), command...)
}

// invocationVar is the one variable that systemd-run replaces in the environment of a scope.
const invocationVar = "INVOCATION_ID"

// ownInvocation returns the words that give the command of a scope the invocation ID of this process, or none when this process has none.
func ownInvocation() []string {
	for _, pair := range (&exec.Cmd{}).Environ() {
		if strings.HasPrefix(pair, invocationVar+"=") {
			return []string{envBinary, pair}
		}
	}

	return []string{envBinary, "-u", invocationVar}
}

// busEnv is the environment that systemd-run needs to reach the user manager.
func busEnv() []string {
	var env []string

	for _, pair := range (&exec.Cmd{}).Environ() {
		if name, _, _ := strings.Cut(pair, "="); name == "XDG_RUNTIME_DIR" || name == "DBUS_SESSION_BUS_ADDRESS" {
			env = append(env, pair)
		}
	}

	return env
}

// probe starts a scope around a program that ends at once, with a cap of one task when the step has a cap. It fails with the fix when the scope cannot start.
// The program prints $$, so expands is true when this systemd-run turns that into one $: systemd 258 and later expand the words of a scope.
func (h platformHooks) probe(ctx context.Context, capped bool) (expands bool, err error) {
	args := []string{userFlag, "--scope", "--collect", "--quiet"}
	if capped {
		args = append(args, "-p", "TasksMax=1")
	}

	cmd := exec.CommandContext(ctx, h.run(), append(args, "--", "printf", "%s", "$$")...) //nolint:gosec // fixed arguments; the program name comes from the test hooks only
	cmd.Env = busEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var out, problem bytes.Buffer

	cmd.Stdout, cmd.Stderr = &out, &problem

	if err := cmd.Run(); err != nil {
		return false, probeFailure(ctx, err, append(out.Bytes(), problem.Bytes()...), cmd.Env, capped)
	}

	return out.String() == "$", nil
}

// literalWords returns words that a systemd-run which expands them gives to the command as written: it turns each $$ back into one $.
func literalWords(words []string) []string {
	literal := make([]string, len(words))
	for i, word := range words {
		literal[i] = strings.ReplaceAll(word, "$", "$$")
	}

	return literal
}

// ProbeScope starts a scope around a program that ends at once. It returns nil when a step can run in a systemd user scope, and otherwise the cause with the fix.
func ProbeScope() error {
	ctx, cancel := context.WithTimeout(context.Background(), scopeStopTimeout)
	defer cancel()

	_, err := platformHooks{}.probe(ctx, false)

	return err
}

// probeFailure turns a failed probe into the error of the step: the call that ended, or the cause with the fix for a step with a cap or without one.
func probeFailure(ctx context.Context, err error, out []byte, env []string, capped bool) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("the check of the systemd user scope ended before it finished: %w", ctxErr)
	}

	if capped {
		return fmt.Errorf("max_new_processes needs a systemd user manager with the pids controller, and a test scope did not start (%w: %s). %s",
			err, strings.TrimSpace(string(out)), probeAdvice(env, "remove max_new_processes from the step"))
	}

	return fmt.Errorf("the step needs a systemd user scope to stop the processes that it leaves behind, and a test scope did not start (%w: %s). %s",
		err, strings.TrimSpace(string(out)), probeAdvice(env, "set agents.reap_leftovers = False"))
}

// probeAdvice names the cause that the environment shows and the fix for it. Without XDG_RUNTIME_DIR, systemd-run cannot find the user bus: this is the case under cron,
// under a system service with User=, and after sudo -u. With it, the user manager itself is not running for this user. The way out names the step change that avoids the scope.
func probeAdvice(env []string, wayOut string) string {
	for _, pair := range env {
		if value, found := strings.CutPrefix(pair, "XDG_RUNTIME_DIR="); found && value != "" {
			return "XDG_RUNTIME_DIR is set to " + value + ", so the user manager is not running or cannot make a scope. " +
				"Run `loginctl enable-linger` for this user and log in again, or " + wayOut
		}
	}

	return fmt.Sprintf("XDG_RUNTIME_DIR is not set, so systemd-run cannot find the user bus. Set XDG_RUNTIME_DIR=/run/user/%d for beehest, or %s", os.Getuid(), wayOut)
}

// stopScope kills every process of the scope and waits at most scopeStopTimeout for the kill. A scope that does not exist has no process left, so that is no failure.
// If the kill fails or does not end in time, the cgroup of the scope gets a hard kill, and the error says what failed and what the hard kill did.
func (h platformHooks) stopScope(ctx context.Context, unit string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scopeStopTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, h.ctl(), KillArgs(unit+".scope")...) //nolint:gosec // fixed arguments; the unit name is made by this package
	cmd.Env = busEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second

	out, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(out), "not loaded") {
		return nil
	}

	if ctx.Err() != nil {
		err = fmt.Errorf("no answer after %s: %w", scopeStopTimeout, ctx.Err())
	}

	return h.stopFailed(unit, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out))))
}

// stopFailed gives the scope of a failed stop a hard kill and returns the error of the stop. A scope that is not there any more holds no process, so it is no failure.
func (h platformHooks) stopFailed(unit string, cause error) error {
	folder, lost := h.scopeFolder(unit)
	if folder == "" && lost == nil {
		return nil
	}

	return fmt.Errorf("could not stop the systemd scope %s (%w); %s", unit, cause, hardKill(folder, lost))
}

// scopeFolder returns the folder of the cgroup of the scope of unit, in any slice below the user manager, or "" when the scope has none: the kernel removes
// a cgroup only once it holds no process. It fails when it cannot prove that, as for a folder of the user manager that is not a cgroup.
func (h platformHooks) scopeFolder(unit string) (string, error) {
	root := h.cgroupDir()

	found, unread := findFolder(root, unit+".scope")
	if found != "" {
		return found, nil
	}

	_, err := os.Stat(filepath.Join(root, "cgroup.procs"))

	return "", errors.Join(err, unread)
}

// findFolder returns the folder named name in the tree of root, or "" when it sees none, and the error of a folder that it cannot read. A folder that ends
// during the walk is no error.
func findFolder(root, name string) (found string, unread error) {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error { //nolint:errcheck // the function keeps each error
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unread = err
		}

		if entry != nil && entry.IsDir() && entry.Name() == name {
			found = path

			return fs.SkipAll
		}

		return nil
	})

	return found, unread
}

// hardKill writes to cgroup.kill in the folder of a scope, which kills every process of the cgroup without the help of systemd. It returns what happened, in
// words. lost says why the folder was not found.
func hardKill(folder string, lost error) string {
	err := lost
	if err == nil {
		err = writeKill(filepath.Join(folder, "cgroup.kill"))
	}

	if err != nil {
		return "the hard kill of the cgroup failed too: " + err.Error()
	}

	return "the cgroup got a hard kill"
}

// writeKill writes 1 to a cgroup.kill file that exists.
func writeKill(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // the unit name is made by this package
	if err != nil {
		return err
	}

	_, err = file.WriteString("1")

	return errors.Join(err, file.Close())
}

// Package proc runs outside commands.
package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// Exit codes a shell reports for a command that cannot start, one that ran too long and one that was canceled.
const (
	exitNotFound  = 127
	exitTimeout   = 124
	exitCancelled = 130
)

// DefaultTimeout is the longest one call of a bd or gh command may run.
const DefaultTimeout = 120 * time.Second

// Runner runs one outside command with the arguments and returns what it printed.
type Runner interface {
	Run(ctx context.Context, args []string) model.CommandResult
}

// ExecRunner runs a binary found on PATH. A zero Timeout means no limit. Env holds NAME=value pairs that the command gets on top of its base environment.
// The base environment is that of the process, unless Only is not nil: then it is Only, and no variable of the process reaches the command.
// Stdin is the text that the command reads. An empty Stdin is an empty input.
// With KeepBytes and KeepEnd zero the result holds each stream whole up to Limit bytes, and Limit zero means model.OutputLimit. A longer stderr keeps its end as with KeepEnd.
// A longer stdout does too, and the call then has the code model.ExitOutputTooLong, so no caller reads a cut output as the whole one.
// KeepBytes is the most that the result holds of each output stream, from its start. Zero means no such cut.
// KeepEnd is the most that the result holds of each output stream, from its end and in whole lines (see Tail.WholeLines). The rest is dropped while the command runs. KeepBytes does nothing beside it.
// MaxNewProcesses caps the tasks of the command and everything it starts at MaxNewProcesses besides the command itself. Zero means no cap. Threads count as tasks.
// On Linux the command runs in its own systemd user scope, so the kernel counts that tree alone, and a cancel kills the whole tree. If no scope can start, the call fails and the command does not run.
// Elsewhere the cap is the per-user limit: the count of the user at the start plus MaxNewProcesses, shared with the other programs of the user, and a cancel kills the process group only.
// Reap makes the command run in a scope on Linux with or without a cap, and stops the scope when the command ends, so no process that the command left behind lives on, also one that called setsid.
// With Reap false a capped command keeps its scope for the cap and no stop at the end. Reap does nothing elsewhere.
type ExecRunner struct {
	Binary          string
	Dir             string
	Timeout         time.Duration
	Env             []string
	Only            []string
	Stdin           string
	KeepBytes       int
	KeepEnd         int
	Limit           int
	MaxNewProcesses int
	Reap            bool
	// Job is true for the program of a job, whose start is given to the function that WithStarted put in the context of the call.
	Job bool
	// Starter starts the command that the runner built, with its folder, environment, input and output, and returns the process that runs it. The runner
	// waits for that process. Nil starts the command as it is.
	Starter func(ctx context.Context, cmd *exec.Cmd) (*exec.Cmd, error)

	// abs makes a path absolute. Nil means filepath.Abs. Tests set it with WithAbs.
	abs func(string) (string, error)

	// hooks holds the system reads that tests replace.
	hooks platformHooks

	// unit is the scope of the running call, or empty when the call has none. The call sets it on its own copy of the runner.
	unit string
}

// ExitCapFailed is the exit code of a call whose process cap could not be set. The command did not start.
// The result holds the cause in SetupErr. On Linux, a call whose context ended during the setup reads as 130 or 124, not 125. Off Linux, a failure text from the cap helper reads as 125 also then. The exit code alone does not tell this failure from a command that exits with 125.
const ExitCapFailed = 125

// NewExecRunner returns a runner for the binary in dir that stops a call after DefaultTimeout.
func NewExecRunner(binary, dir string) ExecRunner {
	return ExecRunner{Binary: binary, Dir: dir, Timeout: DefaultTimeout}
}

// Run starts the binary in its own process group. A canceled call reads as exit code 130, a timeout as 124 and a binary that cannot start as 127.
func (r ExecRunner) Run(ctx context.Context, args []string) model.CommandResult {
	if code, note := interrupted(ctx); note != "" {
		return r.interruptedResult(code, note)
	}

	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	return r.execute(ctx, args)
}

// GroupCommand returns a command for a binary found on PATH that runs in its own process group. A canceled context kills the whole group, after the soft stop of WithInterrupt when the context has one. A binary that is not found is in cmd.Err.
func GroupCommand(ctx context.Context, binary string, args []string, dir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...) //nolint:gosec // fixed binary name and argument list, no shell
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = cancelOf(ctx, cmd)

	return cmd
}

// LookPath returns the executable that binary names in the colon-separated folders of path.
// An empty path means the process PATH. A folder that is not an absolute path is skipped: the command would run from its own working folder.
func LookPath(binary, path string) (string, error) {
	if path == "" {
		return exec.LookPath(binary)
	}

	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}

		// The test of the run itself: a path with a separator is only checked, for this user.
		if found, err := exec.LookPath(filepath.Join(dir, binary)); err == nil {
			return found, nil
		}
	}

	return "", exec.ErrNotFound
}

// lookExecutable returns the executable that binary names on the PATH of this process.
// Unlike exec.LookPath, it goes past a relative folder to a later one, as LookPath does, so a doctor check and a run start the same program.
func lookExecutable(binary string) (string, error) {
	found, err := exec.LookPath(binary)
	if errors.Is(err, exec.ErrDot) {
		return LookPath(binary, os.Getenv("PATH"))
	}

	return found, err
}

// KillGroup ends the process group of a started command and the groups below it, as KillGroupID does. It fails with ESRCH when no member is left.
func KillGroup(cmd *exec.Cmd) error {
	return KillGroupID(cmd.Process.Pid)
}

func (r ExecRunner) execute(ctx context.Context, args []string) (done model.CommandResult) {
	r.unit = r.unitOfCall()

	cmd, stop, err := r.command(ctx, args)
	if err != nil {
		if code, note := interrupted(ctx); note != "" {
			return r.interruptedSetup(code, note, err)
		}

		return model.CommandResult{ExitCode: ExitCapFailed, SetupErr: err}
	}

	defer func() { done.SetupErr = errors.Join(done.SetupErr, stop()) }()

	return r.runCommand(ctx, cmd)
}

// runCommand runs a command that was set up. A binary that is not found reads as exit code 127.
func (r ExecRunner) runCommand(ctx context.Context, cmd *exec.Cmd) model.CommandResult {
	if cmd.Err != nil {
		return model.CommandResult{ExitCode: exitNotFound, Stderr: r.Binary + ": command not found"}
	}

	if r.Stdin != "" {
		cmd.Stdin = strings.NewReader(r.Stdin)
	}

	stdout, stderr := r.keeping(ctx), r.keeping(ctx)
	cmd.Stdout, cmd.Stderr = stdout.to, stderr.to

	return r.run(ctx, cmd, stdout, stderr)
}

// result turns the end of a run of cmd, with the text it wrote, into a result.
func (r ExecRunner) result(ctx context.Context, err error, stdout, stderr stream) model.CommandResult {
	code, note := exitCodeOf(ctx, err)
	open := code == exitNotFound && errors.Is(err, exec.ErrWaitDelay)

	// A canceled call keeps its code: the caller reads the cancel, and no caller reads the output of a canceled call.
	if stdout.tooLong() && !errors.Is(ctx.Err(), context.Canceled) {
		ended := code
		// Only a program that ended with exit code 0 reads as open: the code 127 says that a process of it kept the output.
		if open {
			ended = 0
		}

		code, note = model.ExitOutputTooLong, r.tooLongNote(ended, note)
	}

	return model.CommandResult{
		ExitCode: code, Stdout: stdout.text(), Stderr: withNote(stderr.text(), r.Binary, note),
		TimedOut:   err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded),
		OutputOpen: open,
	}
}

// withNote ends stderr with a line that names the binary and the note, when there is a note.
func withNote(stderr, binary, note string) string {
	if note == "" {
		return stderr
	}

	if stderr != "" && !strings.HasSuffix(stderr, "\n") {
		stderr += "\n"
	}

	return stderr + binary + ": " + note
}

// command returns the command to start with its whole environment.
// With a cap or a scope, the command runs under the wrapper of the platform (see cappedCommand). A binary that is not found keeps its name, so the call reads as not found and not as a cap failure.
// The returned stop runs after the command ends, also when the run panics, and returns the error of a stop that failed. It does nothing for a command that needs no stop.
func (r ExecRunner) command(ctx context.Context, args []string) (*exec.Cmd, func() error, error) {
	env := r.environment()

	if r.scoped() {
		cmd, stop, err := r.cappedCommand(ctx, args, env)
		if cmd != nil || err != nil {
			return cmd, stop, err
		}
	}

	cmd := GroupCommand(ctx, r.Binary, args, r.Dir)
	cmd.Env = env

	// The library stops at a relative PATH entry that holds the binary. The run then goes on to a later entry, as LookPath does.
	if errors.Is(cmd.Err, exec.ErrDot) {
		if found, err := lookExecutable(r.Binary); err == nil {
			cmd.Path, cmd.Err = found, nil
		}
	}

	return cmd, func() error { return nil }, nil
}

// environment returns the environment of the command: Only, or the environment of this process, and then Env.
func (r ExecRunner) environment() []string {
	base := r.Only
	if base == nil {
		base = (&exec.Cmd{Dir: r.Dir}).Environ()
	}

	return append(slices.Clone(base), r.Env...)
}

// resolved returns the binary to look up. A program path with a separator is relative to Dir, because the program runs there, so the lookup joins it to Dir and makes it absolute.
// If the path cannot be made absolute, the call fails: a capped call must not run without its cap.
func (r ExecRunner) resolved() (string, error) {
	if r.Dir == "" || filepath.IsAbs(r.Binary) || filepath.Base(r.Binary) == r.Binary {
		return r.Binary, nil
	}

	abs := r.abs
	if abs == nil {
		abs = filepath.Abs
	}

	path, err := abs(filepath.Join(r.Dir, r.Binary))
	if err != nil {
		return "", fmt.Errorf("could not resolve %s in %s: %w", r.Binary, r.Dir, err)
	}

	return path, nil
}

// interruptedResult returns the result of a call whose context is over, from the code and the note of interrupted. A timeout sets TimedOut.
func (r ExecRunner) interruptedResult(code int, note string) model.CommandResult {
	return model.CommandResult{ExitCode: code, Stderr: r.Binary + ": " + note, TimedOut: code == exitTimeout}
}

// interruptedSetup returns the interrupted result of a call whose setup failed with err. SetupErr holds err.
func (r ExecRunner) interruptedSetup(code int, note string, err error) model.CommandResult {
	over := r.interruptedResult(code, note)
	over.SetupErr = err

	return over
}

// interrupted reports a context that is over: exit code 124 with the note "timed out" or 130 with the note for a canceled call.
func interrupted(ctx context.Context) (int, string) {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return exitTimeout, "timed out"
	case ctx.Err() != nil:
		return exitCancelled, "cancelled" //nolint:misspell // the note text is part of the contract with the coordinator
	}

	return 0, ""
}

func exitCodeOf(ctx context.Context, err error) (int, string) {
	if err == nil {
		return 0, ""
	}

	if code, note := interrupted(ctx); note != "" {
		return code, note
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), ""
	}

	return exitNotFound, err.Error()
}

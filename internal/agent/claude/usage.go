package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

const (
	// UsageTimeout is the longest a usage read takes unless a UsageReader says otherwise.
	UsageTimeout = 30 * time.Second

	// exitGrace is how long a CLI that closed its output has to exit before it is killed.
	exitGrace = 500 * time.Millisecond

	streamJSON     = "stream-json"
	usageRequestID = "beehest-usage"
	answerMark     = "control_response"
	noAnswer       = "the CLI ended without answering get_usage"
	noPlanLimits   = "the reply has no Claude plan limits (rate_limits_available is false)"
	maxPercent     = 100.0
	// defaultFiveHourMax and defaultSevenDayMax are the default caps of the two windows.
	defaultFiveHourMax = 90.0
	defaultSevenDayMax = 95.0
	maxOutputBytes     = 4 << 20
	readChunk          = 64 << 10
	maxStderrBytes     = 64 << 10
	maxFloatBits       = 64
	bytesPerMiB        = 1 << 20
	resetLayout        = "2006-01-02T15:04:05"
)

var errReadTimeout = errors.New("read timeout")

func usageArgs() []string {
	return []string{"--output-format", streamJSON, "--verbose", "--input-format", streamJSON}
}

// UsageReader asks the Claude Code CLI for the usage of a runner. Base is the environment of the caller: the CLI gets the allowlisted names of it and the login of the runner.
// A zero Timeout means UsageTimeout.
// Outer is the layer of this system that confines the CLI of a read, or nil on a system that has none. The CLI starts under it, and it may write the login folder of the
// runner, the system devices and a temporary folder of its own (CLAUDE_CODE_TMPDIR) that the read makes and removes: the read has no step and no work folder, so it needs no more.
// An Outer that cannot run here ends the read with an unknown reading, and the CLI never starts outside it. A nil Outer ends the read the same way.
// Under Seatbelt, which has no open network, the CLI keeps its login in the Keychain: the plan then gives the CLI the allow-list proxy with the hosts of the usage, the
// Keychain service and a read of the login keychain file. Under bubblewrap, the plan keeps the network of the CLI open.
// Temp is the folder that holds the temporary folder of a read; the zero value is /tmp.
type UsageReader struct {
	Base    map[string]string
	Timeout time.Duration
	Outer   sandbox.Enforcer
	Temp    string
}

// Read returns the usage of the runner. Any failure is an unknown reading with the reason.
func (u UsageReader) Read(ctx context.Context, runner model.Runner) model.Reading {
	found, reason := u.locate(runner)
	if reason != "" {
		return model.Unknown(reason)
	}

	box, refused, ok := u.boxOf(found, runner)
	if !ok {
		return refused
	}

	box, temp, remove, err := u.withTemp(box)
	if err != nil {
		return model.Unknown(err.Error())
	}

	defer remove()

	return u.readIn(ctx, found, box, runner, temp)
}

// withTemp makes the temporary folder of one read and returns the box with that folder as one more write path, the folder, and the function that removes it.
// The folder is in a root of its own, apart from the root of the runs, whose set of folders would remove it.
func (u UsageReader) withTemp(box usageBox) (usageBox, string, func(), error) {
	root := agent.UsageTempRoot(u.Temp)

	temp, remove, err := agent.MakeTemp(root, nil)
	if err != nil {
		return box, "", nil, fmt.Errorf("cannot make the temporary folder for claude in %s: %w", root, err)
	}

	box.plan.Write = append(box.plan.Write, temp)

	return box, temp, remove, nil
}

// readIn starts the CLI in the box, with temp as its temporary folder, and returns its reading. A reading with no plan limits says how to log in.
func (u UsageReader) readIn(ctx context.Context, found string, box usageBox, runner model.Runner, temp string) model.Reading {
	timeout := cmp.Or(u.Timeout, UsageTimeout)

	ctx, cancel := context.WithTimeoutCause(ctx, timeout, errReadTimeout)
	defer cancel()

	env := append(agent.LoginEnv(u.Base, New(u.Base).Profile(), runner.ConfigDir), tempVar+"="+temp)
	reading := ask(ctx, found, env, timeout, box)
	if reading.NeedsLogin() {
		return model.UnknownLogin(fmt.Sprintf("runner %s has no Claude plan limits, so it is not logged in or it uses an API key. Log in with `CLAUDE_CONFIG_DIR=%s claude` and run /login",
			runner.Name, runner.ConfigDir))
	}

	return reading
}

// locate returns the path of the CLI, or the reason the runner cannot be read.
func (u UsageReader) locate(runner model.Runner) (string, string) {
	if runner.Agent != Name {
		return "", fmt.Sprintf("usage is read for claude runners only, not %s", runner.Agent)
	}

	if runner.ConfigDir == "" {
		return "", "the runner has no config_dir, so its login is not known"
	}

	// The CLI makes an empty profile in a missing folder, so it is never started for one.
	if info, err := os.Stat(runner.ConfigDir); err != nil || !info.IsDir() {
		return "", fmt.Sprintf("the config_dir %s does not exist, so claude is not started", runner.ConfigDir)
	}

	found, err := proc.LookPath("claude", u.Base["PATH"])
	if err != nil {
		return "", "claude is not installed"
	}

	return found, ""
}

// usageBox is the enforcer and the plan under which the CLI of one read starts.
type usageBox struct {
	enforcer sandbox.Enforcer
	plan     sandbox.Plan
}

// usageHosts returns the hosts that the CLI calls for the usage and for the refresh of its token.
func usageHosts() []string { return []string{"api.anthropic.com", "platform.claude.com"} }

// boxOf returns the box of the read of the runner. When the read cannot start, it returns the unknown reading that says why, and false: the layer is missing or cannot run here.
// A system with no layer is a permanent refusal, so its reading carries the flag that tells the pool that waiting does not help.
// The CLI at program may read the system folders and its own folders, and write the system devices and the login folder of the runner.
func (u UsageReader) boxOf(program string, runner model.Runner) (usageBox, model.Reading, bool) {
	if u.Outer == nil {
		return usageBox{}, model.UnknownLogin(fmt.Sprintf("usage is not read on %s: no sandbox layer confines the CLI, so claude is not started", runtime.GOOS)), false
	}

	if err := u.Outer.Check(); err != nil {
		return usageBox{}, model.Unknown(fmt.Sprintf("claude is not started for the usage, because the layer that confines it cannot run here: %v. %s. The setting sandbox = \"off\" does not skip this check", err, u.remedy())), false
	}

	plan := sandbox.Plan{Read: slices.Concat(sandbox.SystemRead(), agent.ProgramFolders(program)), Write: slices.Concat(sandbox.SystemWrite(), []string{sandbox.RealPath(runner.ConfigDir)})}
	if u.seatbelted() {
		plan.Network, plan.Domains, plan.Keychain = true, usageHosts(), true
	}

	return usageBox{enforcer: u.Outer, plan: plan}, model.Reading{}, true
}

// seatbelted reports whether the layer of the read is Seatbelt, which closes the network of a plan with none and holds the login of the CLI in the Keychain.
func (u UsageReader) seatbelted() bool { return u.Outer.Name() == seatbelt.Name }

// remedy returns what a person does when the layer of the read cannot run.
func (u UsageReader) remedy() string {
	if u.seatbelted() {
		return "Check that /usr/bin/sandbox-exec exists and runs"
	}

	return "Install bubblewrap and allow unprivileged user namespaces"
}

// start starts cmd under the enforcer of the box. It returns the process that runs and the function to call after the wait.
// A command that the enforcer starts never starts itself, so its own ends of the pipes close here, after the child holds its copies.
func (b usageBox) start(ctx context.Context, cmd *exec.Cmd) (*exec.Cmd, func(), error) {
	child, stop, err := agent.StartConfined(ctx, b.enforcer, b.plan, cmd)

	for _, end := range []any{cmd.Stdin, cmd.Stdout} {
		if closer, ok := end.(io.Closer); ok {
			_ = closer.Close()
		}
	}

	return child, stop, err
}

// started is the CLI of one read after its start: the process that runs, the two ends of its pipes that the reader keeps, and the function to call after the wait.
type started struct {
	child  *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stop   func()
}

// begin opens the pipes of cmd and starts it as start does. The result is safe to end when the start failed.
func (b usageBox) begin(ctx context.Context, cmd *exec.Cmd) (started, error) {
	stdin, _ := cmd.StdinPipe()   //nolint:errcheck // a fresh command always has a stdin to open
	stdout, _ := cmd.StdoutPipe() //nolint:errcheck // a fresh command always has a stdout to open

	child, stop, err := b.start(ctx, cmd)

	return started{child: child, stdin: stdin, stdout: stdout, stop: stop}, err
}

// end stops what the start made and closes the ends of the pipes. A started command closed its ends in its wait already, so a second close is no error to report.
func (s started) end() {
	s.stop()
	_ = s.stdin.Close()
	_ = s.stdout.Close()
}

// ask runs the CLI and reads its answer. stdin stays open until the read ends: some CLIs stop reading requests when it closes.
func ask(ctx context.Context, binary string, env []string, timeout time.Duration, box usageBox) model.Reading {
	cmd := proc.GroupCommand(ctx, binary, usageArgs(), "/")
	cmd.Env = env
	stderr := proc.NewTail(maxStderrBytes)
	cmd.Stderr = stderr

	run, err := box.begin(ctx, cmd)
	defer run.end()

	if err != nil {
		return model.Unknown("cannot start claude: " + err.Error())
	}

	reading, found, waitErr := run.exchange(ctx)
	if found {
		return reading
	}

	return unanswered(ctx, waitErr, stderr.Text(), timeout)
}

// exchange sends the request, reads the answer and waits for the CLI. It returns the reading, whether the CLI answered, and the error of the wait.
func (s started) exchange(ctx context.Context) (model.Reading, bool, error) {
	// A CLI that quit without reading the request breaks this write. Its exit code says why, so the error is not the answer.
	_, _ = io.WriteString(s.stdin, usageRequest()) //nolint:errcheck // see above

	reading, found := converse(s.stdout)

	return reading, found, reap(ctx, s.child, !found)
}

// unanswered returns the reason a CLI gave no answer.
func unanswered(ctx context.Context, waitErr error, stderr string, timeout time.Duration) model.Reading {
	switch {
	case errors.Is(context.Cause(ctx), errReadTimeout):
		return model.Unknown(fmt.Sprintf("no answer within %s seconds", strconv.FormatFloat(timeout.Seconds(), 'g', -1, maxFloatBits)))
	case ctx.Err() != nil:
		return model.Unknown("the read was canceled")
	}

	// A CLI that we killed has no exit code of its own, so only a plain nonzero exit is a reason.
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) && exit.ExitCode() > 0 {
		return model.Unknown(strings.TrimRight(fmt.Sprintf("claude exited %d: %s", exit.ExitCode(), lastLine(stderr)), ": "))
	}

	return model.Unknown(noAnswer)
}

// reap ends the read: it kills the group of the CLI and waits for it. A child that holds no pipe must not outlive the read. What the kill leaves goes to the
// function of proc.WithLeft in ctx.
// With grace, a CLI that closed its output gets a moment to exit on its own first, so that its exit code is its own.
func reap(ctx context.Context, cmd *exec.Cmd, grace bool) error {
	done := make(chan error, 1)

	go func() { done <- cmd.Wait() }()

	if grace {
		select {
		case err := <-done:
			_ = proc.KillGroupNoted(ctx, cmd) //nolint:errcheck // ESRCH means nothing was left to kill

			return err
		case <-time.After(exitGrace):
		}
	}

	_ = proc.KillGroupNoted(ctx, cmd) //nolint:errcheck // ESRCH means nothing was left to kill

	return <-done
}

func usageRequest() string {
	request, _ := json.Marshal(map[string]any{ //nolint:errcheck // a fixed map of strings and a bool always encodes
		"type":       "control_request",
		"request_id": usageRequestID,
		"request":    map[string]any{"subtype": "get_usage", "skip_behaviors": true},
	})

	return string(request) + "\n"
}

// converse reads stdout until the answer, the size cap or the end of output. found is false when the output ended without an answer.
func converse(stdout io.Reader) (model.Reading, bool) {
	var pending []byte

	total := 0
	chunk := make([]byte, readChunk)

	for {
		n, err := stdout.Read(chunk)
		total += n

		reading, found, rest := scan(append(pending, chunk[:n]...), total)
		pending = rest

		if found {
			return reading, true
		}

		if err != nil {
			return answerIn(pending)
		}
	}
}

// scan looks for the answer in the complete lines of data. It returns the incomplete line after them. Output past the size cap is an answer too: unknown.
func scan(data []byte, total int) (model.Reading, bool, []byte) {
	lines, rest := outputLines(data)
	for _, line := range lines {
		if reading, ok := answerIn(line); ok {
			return reading, true, rest
		}
	}

	if total > maxOutputBytes {
		return model.Unknown(fmt.Sprintf("the CLI printed more than %d MB", maxOutputBytes/bytesPerMiB)), true, rest
	}

	return model.Reading{}, false, rest
}

// outputLines returns the complete lines of data and the incomplete line after them.
func outputLines(data []byte) ([][]byte, []byte) {
	parts := bytes.Split(data, []byte("\n"))

	return parts[:len(parts)-1], parts[len(parts)-1]
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")

	return strings.TrimSpace(lines[len(lines)-1])
}

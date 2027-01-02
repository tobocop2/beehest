// Package program runs the program of a command step on this machine, in the folder of its item or in a new empty folder, or as one job on the host of its project.
package program

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var (
	// ErrEmptyCommand is the error of a request with no program to run.
	ErrEmptyCommand = errors.New("the command step has no program to run")
	// ErrNoHost is the error of a request that names a host in a project with no host block.
	ErrNoHost = errors.New("the step names a host, and the project has no host block")
	// ErrHostJob is the error of a host job that ended in a state other than succeeded or failed.
	ErrHostJob = errors.New("the host job did not succeed")
	// ErrOutputTooLong is the error of a command step whose program printed more than model.OutputLimit.
	ErrOutputTooLong = errors.New("the program printed too much")
)

// Request is one program that a command step or a gate step runs. Host is empty for a program that is no host job.
type Request struct {
	Project string
	Item    string
	Run     []string
	Host    string
	// BuildHost is the build host that the run recorded in host_up. The gate and a request with Host run there. Empty means the default of the project.
	BuildHost string
	Timeout   time.Duration
	// Gate is true for the program of a gate step with run. A gate on this machine runs under the sandbox of its project.
	Gate bool
	// MaxNewProcesses is the number of tasks that the tree of the command may hold besides the command. It is zero for a request that sets no cap.
	MaxNewProcesses int
	// SlotClass names the slot class of a request with Host. SlotCount is the count of that class on the host.
	SlotClass string
	SlotCount int
	// WholeHost is true for a request whose job runs with nothing beside it on the host.
	WholeHost bool
	// Place is the place of the request in the queue of the engine, which the wait for the host job carries to the disk guard. Zero means the place is not known.
	Place uint
	// Stdin is the text that the program reads. It is empty when the request sets none.
	Stdin string
	// Env is the whole environment of the program as NAME=value pairs. It is nil for a request that keeps the environment of the process.
	Env []string
	// TreeStart is the commit that the worktree of a round item was made at. A worktree that someone removed is made again there. It is empty for any other item.
	TreeStart string
	// Sandbox is the sandbox keyword of a command step. A program on this machine with a Sandbox runs under the enforcer of its project, with the network list of the Sandbox. It is nil for a step with no sandbox.
	Sandbox *model.Sandbox
	// EmptyFolder is true for a request that runs in a new empty folder, whatever worktree the item has. The folder is removed when the program ends.
	EmptyFolder bool
	// KeepEnd is the most bytes that the output holds of the end of each stream, for a program on this machine with no sandbox. Zero means the whole output.
	KeepEnd int
	// At is the commit that the program runs at: in a checkout made from the worktree of the item, or in a clone that the job on a remote host makes.
	// It is empty for the worktree itself, and for a job that gets no code.
	At string
}

// Output is what a program printed and its exit code. A non-zero RC is data, not an error.
type Output struct {
	Stdout string
	Stderr string
	RC     int
	// TimedOut says that the time limit of the request ended the program.
	TimedOut bool
	// Printed is the end of what the program of a gate printed, with no line that beehest adds.
	Printed string
}

// Trees finds the tree of an item, and makes the tree of a round item again at its start commit when it is gone.
type Trees interface {
	Path(ctx context.Context, project, item string) (string, error)
	Ensure(ctx context.Context, project, item, start, base string) (string, error)
}

// SandboxRun is one run of a program under the sandbox of a project: it returns what the program printed and its exit code.
type SandboxRun func(ctx context.Context, project, dir string, argv, env []string, limit time.Duration) (out string, code int)

// Box is the runs of a sandbox. RunOwn is for a folder that beehest made for the command alone.
type Box struct {
	Run    SandboxRun
	RunOwn SandboxRun
}

// Sandbox is what a command step needs of the sandbox of its project. The zero value applies to no gate and starts no command that has the sandbox keyword.
type Sandbox struct {
	// Applies says whether a gate of the project runs under the sandbox on this machine. A nil Applies means no.
	Applies func(project string, program bool) bool
	// Asked returns the box for a command step whose keyword is box. A nil box is a gate, which keeps the lists of the project.
	Asked func(project string, box *model.Sandbox) Box
	// Job returns the box for a command step that runs as a host job on this machine. It keeps the lists of the project, as a gate does.
	Job func(project string) Box
}

// applies says whether a gate of the project runs under the sandbox.
func (s Sandbox) applies(project string, program bool) bool {
	return s.Applies != nil && s.Applies(project, program)
}

// boxOf returns the box for a request that runs under the sandbox. A build that wires no sandbox gets a box that starts nothing and says so.
func (s Sandbox) boxOf(request Request) Box {
	switch {
	case s.Asked == nil:
		refuse := func(context.Context, string, string, []string, []string, time.Duration) (string, int) {
			return "beehest sandbox: this build has no sandbox for the command\n", model.SandboxFailed
		}

		return Box{Run: refuse, RunOwn: refuse}
	case request.Host != "" && !request.Gate:
		return s.Job(request.Project)
	}

	return s.Asked(request.Project, request.Sandbox)
}

// Programs runs the programs of command steps. A step with no host runs in the worktree of the item, or in a new empty folder that beehest removes afterwards when the item has none.
// A step with a host runs as one job on the host of the project, or as a program here when that host is this machine (see onThisMachine).
// A job on a remote host that succeeds or fails has the end of its log as stdout, and the code of a failed job is 1.
type Programs struct {
	Trees Trees
	// Local runs a program of a project with the environment of the process. The gate uses it.
	Local func(project, binary, dir string, timeout time.Duration) proc.Runner
	// Exec runs the program of a command step. Its spec holds the whole environment of the program (Only) and its stdin.
	Exec func(spec proc.ExecRunner) proc.Runner
	// Hosts builds the host of a cluster of the project. An empty cluster is the build host of the project.
	Hosts func(project, cluster string) (host.Host, error)
	// Declared resolves the cluster a run chose to a cluster the project declares: an empty choice gives the build host, an undeclared one is refused.
	// A nil Declared passes the choice through.
	Declared func(project, cluster string) (string, error)
	// Here says whether the cluster that a run chose is this machine, and gives the time that a host job may run here. A nil Here means that no cluster is.
	Here func(project, cluster string) (limit time.Duration, here bool, err error)
	// JobEnv is the whole environment of a command or a program gate that runs as a host job on this machine, and of a gate of a fetched pull request.
	JobEnv []string
	// Sandbox runs a gate under the sandbox of its project.
	Sandbox Sandbox
	// Disk is the disk floor that a program on this machine meets before it starts. A program on a host meets the floor of the host. A nil Disk is no floor.
	Disk func(ctx context.Context, project string) error
	// Checkout makes a checkout of the commit at from the worktree dir of the item, and returns it with the function that discards it. A nil Checkout refuses a request with At.
	Checkout func(ctx context.Context, project, item, dir, at string) (string, func(), error)
	// Clone returns the folder and the command line of a job on the host h that runs line at the commit at, in a clone of the project that the job makes itself.
	// A nil Clone refuses a request with At on a remote host.
	Clone func(ctx context.Context, h host.Host, project, cluster, at, line string) (folder, command string, err error)
}

// CheckDisk refuses a start on this machine when the disk is under the floor of the project. It checks nothing when p has no Disk.
func (p Programs) CheckDisk(ctx context.Context, project string) error {
	if p.Disk == nil {
		return nil
	}

	return p.Disk(ctx, project)
}

// Git runs git of the project with args in dir for at most timeout and returns what it printed, without the space at both ends.
// When git fails, the error starts with failure and ends with what git printed on stderr.
func (p Programs) Git(ctx context.Context, project, dir string, timeout time.Duration, failure string, args ...string) (string, error) {
	out := p.Local(project, "git", dir, timeout).Run(ctx, args)
	if out.ExitCode != 0 {
		return "", fmt.Errorf("%s in %s: %s", failure, dir, strings.TrimSpace(out.Stderr))
	}

	return strings.TrimSpace(out.Stdout), nil
}

// Shell runs a command with sh in dir on this machine and returns its output and exit code. The limit ends it, and the code is then model.ExitTimedOut.
// It starts nothing when the disk is under the floor of the project.
func (p Programs) Shell(ctx context.Context, project, dir, command string, limit time.Duration) (string, int) {
	if err := p.CheckDisk(ctx, project); err != nil {
		return err.Error() + "\n", 1
	}

	// A gate is judged by its exit code, and its report is the end of what it printed.
	result := p.Local(project, "sh", dir, limit).Run(proc.WithKeptEnd(ctx, model.ReportLimit), []string{"-c", command})
	model.SetPrinted(ctx, result.Stdout+result.Stderr)

	if result.TimedOut {
		return shellOutput(result), model.ExitTimedOut
	}

	return shellOutput(result), result.ExitCode
}

// shellOutput is what a shell command printed, and then the setup failure of its run, such as a systemd user scope that did not start or did not stop.
// Each line of the failure is a comment line, so that a caller that parses the output skips it, as the read of a pin file does.
func shellOutput(result model.CommandResult) string {
	text := result.Stdout + result.Stderr
	if result.SetupErr == nil {
		return text
	}

	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}

	return text + "# beehest: " + strings.ReplaceAll(result.SetupErr.Error(), "\n", "\n# ") + "\n"
}

// Resolve gives the declared cluster for the choice of a run. Without a Declared function the choice stands as it is.
func (p Programs) Resolve(project, cluster string) (string, error) {
	if p.Declared == nil {
		return cluster, nil
	}

	return p.Declared(project, cluster)
}

// Run runs the program of the request and returns what it printed and its exit code.
func (p Programs) Run(ctx context.Context, request Request) (Output, error) {
	if len(request.Run) == 0 {
		return Output{}, ErrEmptyCommand
	}

	return keptOutput(ctx, request, func(ctx context.Context) (Output, error) {
		if request.Host != "" {
			return p.hostJob(ctx, request)
		}

		return p.locally(ctx, request)
	})
}

// keptOutput runs the program of a request, and keeps on the output of a gate the end of what the program printed, with no line that beehest adds.
func keptOutput(ctx context.Context, request Request, run func(context.Context) (Output, error)) (Output, error) {
	if !request.Gate {
		return run(ctx)
	}

	ctx, printed := model.KeepPrinted(ctx)
	out, err := run(ctx)
	out.Printed = model.KeptEnd(printed.Text(), model.ReportLimit)

	return out, err
}

// locally runs the program of the request on this machine, under the sandbox for a gate and a host job of a project that has it on, and for a call with the sandbox keyword.
func (p Programs) locally(ctx context.Context, request Request) (Output, error) {
	dir, err := p.folder(ctx, request)
	if err != nil {
		return Output{}, fmt.Errorf("find the folder of item %s: %w", request.Item, err)
	}

	run := p.start
	if request.At != "" {
		run = p.atCommit
	}

	out, err := run(ctx, request, dir)

	return keptRed(ctx, request, out, err)
}

// keptRed keeps the result of a gate whose program ended red before err, and err ends its report: a refusal would drop the red result, and a later run could hide it.
// For any other output, and for a run that was stopped, it gives err alone.
func keptRed(ctx context.Context, request Request, out Output, err error) (Output, error) {
	if err == nil {
		return out, nil
	}

	if !request.Gate || out.RC == 0 || ctx.Err() != nil {
		return Output{}, err
	}

	out.Stdout = joined(out.Stdout, "beehest: the gate failed, and after it: "+err.Error()+"\n")

	return out, nil
}

// errNoCheckout is the error of a request with a commit in a build that makes no checkout, or for an item with no worktree.
var errNoCheckout = errors.New("beehest cannot make a checkout of the commit")

// errCheckoutChanged is the error of a gate whose program changed the checkout that it judges.
var errCheckoutChanged = errors.New("the program changed the commit or the files of its checkout")

// atCommit runs the program of the request in a checkout of its commit, made from the worktree dir, and discards the checkout.
func (p Programs) atCommit(ctx context.Context, request Request, dir string) (Output, error) {
	if p.Checkout == nil || dir == "" {
		return Output{}, fmt.Errorf("%w: item %s, commit %s", errNoCheckout, request.Item, request.At)
	}

	work, discard, err := p.Checkout(ctx, request.Project, request.Item, dir, request.At)
	if err != nil {
		return Output{}, err
	}

	defer discard()

	out, err := p.start(ctx, p.withEnvironment(request), work)
	if err != nil || !request.Gate {
		return out, err
	}

	return out, p.unchanged(ctx, request, work)
}

// withEnvironment gives the request of a gate the environment of a host job on this machine. A gate request holds none, and with no sandbox a nil one is the environment of the engine, which can hold a token.
func (p Programs) withEnvironment(request Request) Request {
	if request.Gate {
		request.Env = append([]string{}, p.JobEnv...)
	}

	return request
}

// unchanged refuses the checkout work after the program of a gate when it is at another commit or has a change that is not committed, as the engine does for the worktree.
func (p Programs) unchanged(ctx context.Context, request Request, work string) error {
	state, err := worktree.GateReads{Git: p.Git, Timeout: config.DefaultLocalMaxRun}.Tree(ctx, request.Project, work)
	if err != nil {
		return err
	}

	if state.Head != request.At || !state.Clean {
		return fmt.Errorf("%w: item %s, commit %s. A gate must leave its checkout as it is", errCheckoutChanged, request.Item, request.At)
	}

	return nil
}

// start runs the program of the request in dir, or in a new empty folder when dir is empty.
func (p Programs) start(ctx context.Context, request Request, dir string) (Output, error) {
	if request.Sandbox != nil || ((request.Gate || request.Host != "") && p.Sandbox.applies(request.Project, true)) {
		return p.sandboxed(ctx, request, dir)
	}

	return p.inFolder(ctx, request, dir)
}

// folder returns the worktree of the item of the request, or "" for a request that asks for an empty folder. A request with a tree start is of a round item, whose worktree someone may have removed:
// it is made again at that commit. Any other item may have no worktree. The folder is found only when the disk of this machine holds the floor of the project.
func (p Programs) folder(ctx context.Context, request Request) (string, error) {
	if request.EmptyFolder {
		return "", nil
	}

	if err := p.CheckDisk(ctx, request.Project); err != nil {
		return "", err
	}

	if request.TreeStart != "" {
		return p.Trees.Ensure(ctx, request.Project, request.Item, request.TreeStart, "")
	}

	return p.Trees.Path(ctx, request.Project, request.Item)
}

// sandboxed runs the program of a gate, of a host job, or of a command call with the sandbox keyword, under the sandbox of its project. A command call with the keyword
// reaches the domains of its own network list in place of gate_network. Stdin and the process cap of the request do not apply to a sandboxed program.
// The output is the plan, then what the program printed, with stdout and stderr in one stream.
func (p Programs) sandboxed(ctx context.Context, request Request, dir string) (Output, error) {
	own := dir == ""

	dir, cleanup, err := commandFolder(dir, request.Item)
	if err != nil {
		return Output{}, err
	}

	defer cleanup()

	box := p.Sandbox.boxOf(request)

	run := box.Run
	if own {
		run = box.RunOwn
	}

	return boxedOutput(run(ctx, request.Project, dir, request.Run, request.Env, request.Timeout))
}

// boxedOutput is the result of a sandboxed program from what it printed and its code.
func boxedOutput(out string, code int) (Output, error) {
	if code == model.ExitOutputTooLong || code == model.ExitTooLongAtTimeLimit {
		return Output{}, tooLong(code == model.ExitTooLongAtTimeLimit)
	}

	return Output{Stdout: out, RC: code, TimedOut: code == model.ExitTimedOut}, nil
}

// tooLong is the error of a command step whose output is longer than beehest holds, so the workflow would read a cut value.
func tooLong(timedOut bool) error {
	ran := ""
	if timedOut {
		ran = "it timed out, and "
	}

	return fmt.Errorf("%w: %sit printed more than %d MiB. Write the output to a file, and print only what the workflow reads", ErrOutputTooLong, ran, model.OutputLimit/model.MiB)
}

// inFolder runs the program of the request in dir, or in a new empty folder when dir is empty.
func (p Programs) inFolder(ctx context.Context, request Request, dir string) (Output, error) {
	dir, cleanup, err := commandFolder(dir, request.Item)
	if err != nil {
		return Output{}, err
	}

	defer cleanup()

	spec := proc.ExecRunner{Binary: request.Run[0], Dir: dir, Timeout: request.Timeout, Only: request.Env, Stdin: request.Stdin, MaxNewProcesses: request.MaxNewProcesses, KeepEnd: request.KeepEnd, Job: true}

	result := p.Exec(spec).Run(gateEnd(ctx, request.Gate), request.Run[1:])

	// The program of a gate ran when only its scope could not be stopped, so its exit code goes with the error.
	if result.SetupErr != nil && (!request.Gate || !errors.Is(result.SetupErr, proc.ErrScopeNotStopped)) {
		return Output{}, result.SetupErr
	}

	if result.ExitCode == model.ExitOutputTooLong {
		return Output{}, tooLong(result.TimedOut)
	}

	return commandOutput(ctx, request, result), result.SetupErr
}

// commandOutput is the output of a program that ran. It gives ctx what the program printed: the one stream of a host job, else stdout, which is the report of a gate.
func commandOutput(ctx context.Context, request Request, result model.CommandResult) Output {
	printed := result.Stdout
	if request.Host != "" {
		printed = joined(result.Stdout, result.Stderr)
	}

	model.SetPrinted(ctx, printed)

	return Output{Stdout: result.Stdout + capNote(request.MaxNewProcesses, result), Stderr: result.Stderr, RC: result.ExitCode, TimedOut: result.TimedOut}
}

// gateEnd is the context of the program of a step. A gate step is judged by its exit code, so a long report keeps its end in place of a stop.
func gateEnd(ctx context.Context, gate bool) context.Context {
	if gate {
		return proc.WithKeptEnd(ctx, model.OutputLimit)
	}

	return ctx
}

// showsForkFailure reports whether text holds a sign of a failed process start. The texts are the system error for EAGAIN ("Resource temporarily unavailable"), the message of dash ("Cannot fork") and the message of bash ("fork: retry:").
// A program can print the same words by itself, so the note says only that a start failed under a cap, and it is added only to a failed command.
func showsForkFailure(text string) bool {
	return strings.Contains(text, "Resource temporarily unavailable") || strings.Contains(text, "Cannot fork") || strings.Contains(text, "fork: retry:")
}

// capNote is the line that ends the output of a failed command when the output shows a failed process start under a process cap, so the record names the cap.
// It is empty for a command with no cap, with exit code 0, or whose failure shows no fork failure text in its output.
func capNote(limit int, result model.CommandResult) string {
	if limit == 0 || result.ExitCode == 0 {
		return ""
	}

	if !showsForkFailure(result.Stdout + "\n" + result.Stderr) {
		return ""
	}

	return fmt.Sprintf("\nbeehest: a process start failed. The command ran with max_new_processes = %d: %s.\n", limit, fmt.Sprintf(proc.CapMeaning, limit))
}

// commandFolder returns dir, or a new empty folder when dir is empty because the item has no worktree. The program then never touches the folder where beehest started.
// The returned function removes a new folder, and does nothing for dir.
func commandFolder(dir, item string) (string, func(), error) {
	if dir != "" {
		return dir, func() {}, nil
	}

	scratch, err := os.MkdirTemp("", "beehest-command-")
	if err != nil {
		return "", nil, fmt.Errorf("make an empty folder for the command of item %s: %w", item, err)
	}

	return scratch, func() { _ = os.RemoveAll(scratch) }, nil
}

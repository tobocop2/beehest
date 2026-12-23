package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// queryDirPrefix starts the name of the folder that one confined question gets as its run folder.
const queryDirPrefix = "beehest-query-"

// Question is one call of the CLI that is not a step: the program, the folder, the whole environment, the arguments and the longest time the call takes.
// A zero Timeout means no limit.
type Question struct {
	Program string
	Dir     string
	Env     []string
	Args    []string
	Timeout time.Duration
}

// Asker runs one Question and returns what the CLI printed.
type Asker func(ctx context.Context, q Question) model.CommandResult

// PlainAsker runs the question as it is, with no enforcer.
func PlainAsker(ctx context.Context, q Question) model.CommandResult {
	return proc.ExecRunner{Binary: q.Program, Dir: q.Dir, Timeout: q.Timeout, Only: q.Env}.Run(ctx, q.Args)
}

// Runner returns the runner that asks base with the arguments of each call.
func (a Asker) Runner(base Question) proc.Runner { //nolint:ireturn // the callers take each runner by the interface
	return questionRunner{ask: a, base: base}
}

// questionRunner is the Runner of one Question.
type questionRunner struct {
	ask  Asker
	base Question
}

// Run asks the question with args.
func (r questionRunner) Run(ctx context.Context, args []string) model.CommandResult {
	q := r.base
	q.Args = args

	return r.ask(ctx, q)
}

// AskerOf returns the Asker for the CLI of a step. A step whose CLI runs under an enforcer (confinedBy) asks each question under that enforcer, with the
// read paths and the deny list of the plan of the step, no network, and the system write paths and a run folder of its own as the only write paths.
// A step with no enforcer asks as it is. The enforcer is the one that the step and its version call use, so no call of the CLI runs outside it.
func AskerOf(spec Spec, p Profile) Asker {
	return func(ctx context.Context, q Question) model.CommandResult { return askUnder(ctx, spec, p, q) }
}

// askUnder asks the question under the confinement of the step, or as it is when the step has none. The call gets a run folder of its own, which it may write and which is gone after it.
func askUnder(ctx context.Context, spec Spec, p Profile, q Question) model.CommandResult {
	runDir, err := os.MkdirTemp("", queryDirPrefix) // mode 0700
	if err != nil {
		return model.CommandResult{ExitCode: proc.ExitCapFailed, SetupErr: err}
	}

	defer os.RemoveAll(runDir)

	c, confined := confinedBy(spec, p, q.Program, runDir)
	if !confined {
		return PlainAsker(ctx, q)
	}

	return askConfined(ctx, c, runDir, q)
}

// askConfined asks the question under the confinement c with a closed plan, whose one write path besides the system ones is runDir.
func askConfined(ctx context.Context, c confinement, runDir string, q Question) model.CommandResult {
	c.plan = closedPlan(c.plan, runDir)

	ctx, cancel := limited(ctx, q.Timeout)
	defer cancel()

	stdout, stderr, err := runConfined(ctx, c, q.Dir, append([]string{q.Program}, q.Args...), q.Env)

	return resultOf(ctx, stdout, stderr, err)
}

// limited returns ctx with the limit as its deadline. A zero limit means no deadline.
func limited(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit > 0 {
		return context.WithTimeout(ctx, limit)
	}

	return context.WithCancel(ctx)
}

// resultOf returns the result of a confined call from its output and the error of its wait. A call that the limit of ctx ended is TimedOut, a call that
// exited with a code has that code, and a call that could not start has the code of a setup that failed and the error.
func resultOf(ctx context.Context, stdout, stderr string, err error) model.CommandResult {
	result := model.CommandResult{Stdout: stdout, Stderr: stderr}

	var exited *exec.ExitError

	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.ExitCode, result.TimedOut = model.ExitTimedOut, true
	case errors.As(err, &exited):
		result.ExitCode = exited.ExitCode()
	default:
		result.ExitCode, result.SetupErr = proc.ExitCapFailed, err
	}

	return result
}

// StartConfined starts cmd under the enforcer with the plan, with the folder, environment, input and output of cmd, and does not wait. It returns the process
// that runs, which is the process of the enforcer, and the function to call after the wait. A start that fails returns the error and a function that does nothing.
// The caller closes its own copy of each pipe end that cmd holds, because cmd itself never starts.
func StartConfined(ctx context.Context, e sandbox.Enforcer, plan sandbox.Plan, cmd *exec.Cmd) (*exec.Cmd, func(), error) {
	child, stop, err := confinement{enforcer: e, plan: plan}.start(ctx, cmd, cmd.Stdout, cmd.Stderr)

	return child, func() { stop() }, err
}

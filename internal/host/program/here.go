package program

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// ErrNoSandbox is the error of a host job on this machine that the sandbox did not start.
var ErrNoSandbox = errors.New("the sandbox did not start the host job on this machine")

// sandboxRefusal starts the text that a sandbox gives in place of the plan when it started no command.
const sandboxRefusal = "beehest sandbox: "

// hostJob runs the program of a request that names a host: here when the host is this machine, else as a job on the host.
func (p Programs) hostJob(ctx context.Context, request Request) (Output, error) {
	if p.Here == nil {
		return p.onHost(ctx, request)
	}

	limit, here, err := p.Here(request.Project, request.BuildHost)
	if err != nil {
		return Output{}, err
	}

	if !here {
		return p.onHost(ctx, request)
	}

	capped := request.Timeout == 0 || request.Timeout > limit
	if capped {
		request.Timeout = limit
	}

	return p.onThisMachine(ctx, request, capped)
}

// onThisMachine runs a host job as a program on this machine, on the path of a gate that runs here. The output is one stream, as the log of a host job is,
// and the code is the exit code of the program. The program gets JobEnv, a gate too: a request that names a host never gets the environment of the engine.
// capped says that the time limit of the request is max_run: a program that it ended gave no result, as on a remote host.
func (p Programs) onThisMachine(ctx context.Context, request Request, capped bool) (Output, error) {
	// A nil environment would give the program the environment of the engine.
	request.Env = append([]string{}, p.JobEnv...)

	out, err := p.locally(ctx, request)

	switch {
	case err != nil:
		return Output{}, err
	case capped && out.TimedOut:
		return Output{}, fmt.Errorf("%w: %s", ErrHostJob, hostAdvice(model.JobTimedOut))
	case out.RC == model.SandboxFailed && refusedBySandbox(out.Stdout):
		return Output{}, fmt.Errorf("%w: %s", ErrNoSandbox, strings.TrimSpace(out.Stdout))
	}

	return Output{Stdout: joined(out.Stdout, out.Stderr), RC: out.RC, TimedOut: out.TimedOut}, nil
}

// refusedBySandbox says whether out is the text of a sandbox that started no command: the refusal alone, or the refusal right after the line of the plan.
func refusedBySandbox(out string) bool {
	_, afterPlan, _ := strings.Cut(out, "\n")

	return strings.HasPrefix(out, sandboxRefusal) || strings.HasPrefix(afterPlan, sandboxRefusal)
}

// joined is stdout and then stderr, each one on its own lines.
func joined(stdout, stderr string) string {
	if stdout != "" && stderr != "" && !strings.HasSuffix(stdout, "\n") {
		stdout += "\n"
	}

	return stdout + stderr
}

package proc

import (
	"context"
	"os/exec"
)

// startedContext is the context key of the function that WithStarted stores.
type startedContext struct{}

// WithStarted returns a context that carries note. A runner of a job calls note with the process id of each job right after the job started and before it
// waits for the job. The id is also the id of the process group of the job. The scope is the systemd user scope that holds the job, or empty when none does.
func WithStarted(ctx context.Context, note func(pid int, scope string)) context.Context {
	return context.WithValue(ctx, startedContext{}, note)
}

// NoteStarted gives the process id and the scope of the started job cmd to the function that WithStarted put in ctx. It does nothing when ctx holds none.
func NoteStarted(ctx context.Context, cmd *exec.Cmd, scope string) {
	// A context value is untyped, and a context with no function gives nil.
	if note, found := ctx.Value(startedContext{}).(func(pid int, scope string)); found {
		note(cmd.Process.Pid, scope)
	}
}

// started starts cmd with the Starter of the runner, or as it is when the runner has none, and returns the process that runs.
func (r ExecRunner) started(ctx context.Context, cmd *exec.Cmd) (*exec.Cmd, error) {
	if r.Starter != nil {
		return r.Starter(ctx, cmd)
	}

	return cmd, cmd.Start()
}

// runNoted starts cmd and waits for its end. The start of a job is given to NoteStarted.
func (r ExecRunner) runNoted(ctx context.Context, cmd *exec.Cmd) error {
	cmd, err := r.started(ctx, cmd)
	if err != nil {
		return err
	}

	if r.Job {
		NoteStarted(ctx, cmd, r.unit)
	}

	return cmd.Wait()
}

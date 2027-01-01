//go:build linux

package proc

import (
	"context"
	"os/exec"

	"github.com/tobocop2/beehest/internal/model"
)

// scoped reports whether the command runs in a systemd user scope: a step with a cap, or a step whose leftovers are stopped.
func (r ExecRunner) scoped() bool { return r.MaxNewProcesses > 0 || r.Reap }

// unitOfCall returns the name of a new scope for a call that runs in one, or an empty name.
func (r ExecRunner) unitOfCall() string {
	if !r.scoped() {
		return ""
	}

	return newUnit(r.hooks.prefix())
}

// cappedCommand returns a command that runs the binary in a scope, with the cap of the runner when it has one, and the function that stops the scope after the command ends.
// It returns no command and no error for a binary that is not found, so that the plain command reports it.
func (r ExecRunner) cappedCommand(ctx context.Context, args, env []string) (*exec.Cmd, func() error, error) {
	target, err := r.resolved()
	if err != nil {
		return nil, nil, err
	}

	found, err := exec.LookPath(target)
	if err != nil {
		return nil, nil, nil //nolint:nilerr // a binary that is not found is reported by the plain command
	}

	// A call with no environment of its own inherits the one of this process (see Tree).
	if r.Only == nil && len(r.Env) == 0 {
		env = nil
	}

	cmd, err := r.hooks.scopedCommand(ctx, found, args, r.Dir, Tree{MaxNewProcesses: r.MaxNewProcesses, Env: env}, r.unit)
	if err != nil {
		return nil, nil, err
	}

	return cmd, r.stopAfterRun(ctx), nil
}

// stopAfterRun returns the function that stops the scope after the command ends. A runner with Reap false gets one that does nothing.
func (r ExecRunner) stopAfterRun(ctx context.Context) func() error {
	if !r.Reap {
		return func() error { return nil }
	}

	return func() error { return r.hooks.stopScope(ctx, r.unit) }
}

// run runs cmd to its end and returns its result. The scope fails before the start, so a run has no setup failure to read after it.
func (r ExecRunner) run(ctx context.Context, cmd *exec.Cmd, stdout, stderr stream) model.CommandResult {
	return r.result(ctx, r.runNoted(ctx, cmd), stdout, stderr)
}

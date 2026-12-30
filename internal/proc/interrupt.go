package proc

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// interruptPoll is the time between two looks at a process group that got SIGINT.
const interruptPoll = 20 * time.Millisecond

// interruptKey is the context key of the soft stop.
type interruptKey struct{}

// softStop says when a group command gets SIGINT before the hard kill, and how long it then has to end.
type softStop struct {
	asks  func() bool
	grace time.Duration
}

// WithInterrupt returns a context whose group commands stop softly: when the context ends and asks says true, the group gets SIGINT, and what is left of it after grace is killed. When asks says false, the group is killed at once, also during the grace.
func WithInterrupt(ctx context.Context, asks func() bool, grace time.Duration) context.Context {
	return context.WithValue(ctx, interruptKey{}, softStop{asks: asks, grace: grace})
}

// cancelOf returns the cancel of the group command cmd that was built under ctx.
func cancelOf(ctx context.Context, cmd *exec.Cmd) func() error {
	soft, ok := ctx.Value(interruptKey{}).(softStop) // the value of a private key: only WithInterrupt sets it
	if !ok {
		return func() error { return KillGroupNoted(ctx, cmd) }
	}

	return func() error {
		if !soft.asks() {
			return KillGroupNoted(ctx, cmd)
		}

		return interruptGroup(ctx, cmd, soft)
	}
}

// interruptGroup sends SIGINT to the process group of cmd and returns when the group has no member left, or kills it after the grace. It waits for the whole group and not for the leader: a sandbox program can end on the signal before the command inside it.
func interruptGroup(ctx context.Context, cmd *exec.Cmd, soft softStop) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		return err
	}

	for end := time.Now().Add(soft.grace); time.Now().Before(end) && soft.asks(); time.Sleep(interruptPoll) {
		if errors.Is(syscall.Kill(-cmd.Process.Pid, 0), syscall.ESRCH) {
			return nil
		}
	}

	return KillGroupNoted(ctx, cmd)
}

package flow

import (
	"context"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/proc"
)

// sleep records the end of a wait as dbos.Sleep does, waits until it, and returns the time that this execution set out to wait.
func (e *Engine) sleep(ctx dbos.Context, length time.Duration) (time.Duration, error) {
	end, err := runStep(e, ctx, sleepStep, func(context.Context) (int64, error) {
		// The record holds whole milliseconds. The end is rounded up, so a wait never ends early.
		return e.deps.Clock.reading().Add(length + time.Millisecond - 1).UnixMilli(), nil
	})
	if err != nil {
		return 0, err
	}

	until := time.UnixMilli(end)
	left := max(0, until.Sub(e.deps.Clock.reading()))

	return left, e.waitUntil(ctx, until, left)
}

// waitUntil waits in parts of one poll until the clock reaches until or left passes on the monotonic clock: a sleep of the machine stops only the latter.
func (e *Engine) waitUntil(ctx context.Context, until time.Time, left time.Duration) error {
	began := time.Now()

	for {
		rest := min(until.Sub(e.deps.Clock.reading()), left-time.Since(began))
		if rest <= 0 {
			return nil
		}

		if proc.Sleep(ctx, min(rest, e.inboxPoll())) != nil {
			return ctx.Err()
		}
	}
}

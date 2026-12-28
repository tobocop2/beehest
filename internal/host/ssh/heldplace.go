package ssh

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/model"
)

// slotWords is the count of words of a marker that waits for a slot: the word itself, the class and the count.
const slotWords = 3

// refuseHeld ends a job that waits when only canceled jobs keep it from its place, and returns ErrPlaceHeld with the name of one of them.
// The locks of the host say who holds the place, so no engine keeps a record of it. A read of the holders that fails says nothing, and the next poll reads again.
func (s scheduler) refuseHeld(ctx context.Context, job jobwait.Job, r reading) error {
	if !r.waiting || !r.running() || len(r.waitsFor) == 0 {
		return nil
	}

	load, err := s.h.ReadLoad(ctx)
	if err != nil {
		return nil //nolint:nilerr // the job goes on waiting, and the poll itself reports a host that does not answer
	}

	holder := heldBy(r.waitsFor, load, cmp.Or(s.h.config.StopLimit, config.DefaultStopLimit))
	if holder == "" {
		return nil
	}

	if err := s.leave(ctx, job); err != nil {
		return err
	}

	return fmt.Errorf("%w: job %s was canceled and its program did not end. Free the place with `systemctl --user stop %s` on the host, then run `beehest resume <item>`", host.ErrPlaceHeld, holder, holder)
}

// leave stops the job that waits, so it never starts with no one that waits for it.
func (s scheduler) leave(ctx context.Context, job jobwait.Job) error {
	if err := s.Stop(ctx, job); err != nil {
		return err
	}

	return s.h.release(ctx, job)
}

// heldBy returns the unit of a job that was canceled at least limit ago and keeps the place that waitsFor names, or empty when a live job or a drain can still give way.
func heldBy(waitsFor []string, load model.HostLoad, limit time.Duration) string {
	switch waitsFor[0] {
	case host.WaitsForWhole:
		if load.Whole.CanceledFor >= limit {
			return load.Whole.Unit
		}
	case host.WaitsForJobs:
		return firstUnit(stuck(load.Held, limit))
	case host.WaitsForSlot:
		return heldClass(waitsFor, load, limit)
	}

	return ""
}

// heldClass returns the unit of one canceled job when canceled jobs hold every slot of the class.
func heldClass(waitsFor []string, load model.HostLoad, limit time.Duration) string {
	if len(waitsFor) != slotWords {
		return ""
	}

	count, err := strconv.Atoi(waitsFor[2])
	if err != nil {
		return ""
	}

	holders := slices.DeleteFunc(stuck(load.Held, limit), func(holder model.SlotHolder) bool {
		return holder.Class != waitsFor[1] || holder.Lock > count
	})
	if len(holders) < count {
		return ""
	}

	return firstUnit(holders)
}

// stuck returns the holders that were canceled at least limit ago.
func stuck(held []model.SlotHolder, limit time.Duration) []model.SlotHolder {
	var out []model.SlotHolder

	for _, holder := range held {
		if holder.CanceledFor >= limit {
			out = append(out, holder)
		}
	}

	return out
}

// firstUnit returns the unit of the first holder, or empty for none.
func firstUnit(holders []model.SlotHolder) string {
	if len(holders) == 0 {
		return ""
	}

	return holders[0].Unit
}

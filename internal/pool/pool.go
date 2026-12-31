// Package pool picks the runner of an agent that has room under the usage caps. It reads no usage itself: the caller gives a Reader.
package pool

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	resetLayout         = "2006-01-02T15:04:05-07:00"
	resetLayoutFraction = "2006-01-02T15:04:05.000000-07:00"
)

// formatReset writes a reset time with its offset spelled out, as +00:00 for UTC. The seconds carry six digits of fraction, or none when it is zero.
func formatReset(when time.Time) string {
	if when.Nanosecond()/int(time.Microsecond) == 0 {
		return when.Format(resetLayout)
	}

	return when.Format(resetLayoutFraction)
}

// ErrNoRunner is returned when the config has no runner of the agent.
var ErrNoRunner = errors.New("no runner of that agent")

// NoneQualifiesError is returned when runners exist and none has room under both caps. The message says why and when to retry.
// Reset is the earliest time a runner gets room, or the zero time when the pool knows none.
type NoneQualifiesError struct {
	Message string
	Reset   time.Time
	// Wait names the login and the window that the wait until Reset depends on. It is the zero value when no reset time is known.
	Wait model.UsageWait
}

func (e *NoneQualifiesError) Error() string { return e.Message }

// ResetAt returns the earliest time a runner gets room, and false when the pool knows no reset time.
func (e *NoneQualifiesError) ResetAt() (time.Time, bool) { return e.Reset, !e.Reset.IsZero() }

// UsageWait returns what the wait until Reset depends on, and false when the pool knows no reset time.
func (e *NoneQualifiesError) UsageWait() (model.UsageWait, bool) { return e.Wait, e.Wait.Login != "" }

// Reader reads the usage of one runner. A failure is a reading with a reason, never a panic.
type Reader func(ctx context.Context, runner model.Runner) model.Reading

// OverCap returns the windows at or over their cap. A window with no cap, and a cap with no window in the usage, do nothing.
func OverCap(usage model.Usage, caps config.Pool) []model.Window {
	var over []model.Window

	for _, window := range usage.Windows {
		if limit, capped := caps[window.Name]; capped && window.Percent >= limit {
			over = append(over, window)
		}
	}

	return over
}

// Choose returns the runner with room: the lowest use of the last window, then of the one before it, and so on to the first, then the first in config order.
// A runner with unknown usage is never chosen. A runner that busy names is chosen only when no other runner has room.
func Choose(runners []model.Runner, readings map[string]model.Reading, caps config.Pool, busy ...string) (model.Runner, bool) {
	free := make([]model.Runner, 0, len(runners))

	for _, runner := range runners {
		if !slices.Contains(busy, runner.Name) {
			free = append(free, runner)
		}
	}

	if chosen, found := lowest(free, readings, caps); found {
		return chosen, true
	}

	return lowest(runners, readings, caps)
}

// lowest returns the runner under both caps with the lowest use.
func lowest(runners []model.Runner, readings map[string]model.Reading, caps config.Pool) (model.Runner, bool) {
	var (
		chosen model.Runner
		found  bool
		best   model.Usage
	)

	for _, runner := range runners {
		usage, known := readings[runner.Name].Usage()
		if !known || len(OverCap(usage, caps)) > 0 {
			continue
		}

		if !found || lessUsed(usage, best) {
			chosen, best, found = runner, usage, true
		}
	}

	return chosen, found
}

// lessUsed reports whether a uses less than b, comparing the last window first and the first window last.
func lessUsed(a, b model.Usage) bool {
	for index := min(len(a.Windows), len(b.Windows)) - 1; index >= 0; index-- {
		if a.Windows[index].Percent != b.Windows[index].Percent {
			return a.Windows[index].Percent < b.Windows[index].Percent
		}
	}

	return false
}

// EarliestReset returns the first time a runner over a cap gets room: when its last over-cap window resets.
// A runner with an over-cap window that has no reset time is skipped.
func EarliestReset(readings map[string]model.Reading, caps config.Pool) (time.Time, bool) {
	var earliest time.Time

	for _, reading := range readings {
		usage, known := reading.Usage()
		if !known {
			continue
		}

		free, ok := freeAt(OverCap(usage, caps))
		if ok && (earliest.IsZero() || free.Before(earliest)) {
			earliest = free
		}
	}

	return earliest, !earliest.IsZero()
}

// Holding returns what a wait for a runner with room depends on: the runner that gets room first, and its over-cap window that resets last.
// Of two runners that get room at one time it takes the first of runners. It returns false when EarliestReset knows no time.
func Holding(runners []model.Runner, readings map[string]model.Reading, caps config.Pool) (model.UsageWait, bool) {
	var first model.UsageWait

	for _, runner := range runners {
		usage, known := readings[runner.Name].Usage()
		if !known {
			continue
		}

		over := OverCap(usage, caps)

		free, ok := freeAt(over)
		if !ok || first.Login != "" && !free.Before(first.ResetsAt) {
			continue
		}

		last := slices.IndexFunc(over, func(window model.Window) bool { return window.ResetsAt.Equal(free) })
		first = usageWait(runner.Name, over[last], caps)
	}

	return first, first.Login != ""
}

// usageWait is the wait of a login on one window over its cap.
func usageWait(login string, window model.Window, caps config.Pool) model.UsageWait {
	return model.UsageWait{Login: login, Window: window.Name, Use: window.Percent, Limit: caps[window.Name], ResetsAt: window.ResetsAt}
}

// freeAt returns the latest reset of the windows, and false when there is no window or one has no reset time.
func freeAt(windows []model.Window) (time.Time, bool) {
	var latest time.Time

	for _, window := range windows {
		if window.ResetsAt.IsZero() {
			return time.Time{}, false
		}

		if window.ResetsAt.After(latest) {
			latest = window.ResetsAt
		}
	}

	return latest, len(windows) > 0
}

// Describe returns the usage of one runner as text: each window with its reset time, or the reason.
func Describe(reading model.Reading) string {
	usage, known := reading.Usage()
	if !known {
		return "unknown: " + reading.Reason()
	}

	parts := make([]string, 0, len(usage.Windows))
	for _, window := range usage.Windows {
		parts = append(parts, describeWindow(window))
	}

	return strings.Join(parts, ", ")
}

func describeWindow(window model.Window) string {
	reset := "no reset time"
	if !window.ResetsAt.IsZero() {
		reset = formatReset(window.ResetsAt)
	}

	return fmt.Sprintf("%s %g%% (resets %s)", label(window.Name), window.Percent, reset)
}

// label writes a window name for people: five_hour becomes five-hour.
func label(name string) string { return strings.ReplaceAll(name, "_", "-") }

// capsText lists the caps in sorted name order, such as "five-hour 90%, seven-day 95%".
func capsText(caps config.Pool) string {
	names := slices.Sorted(maps.Keys(caps))
	parts := make([]string, 0, len(names))

	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s %g%%", label(name), caps[name]))
	}

	return strings.Join(parts, ", ")
}

// ReadAll returns one reading for each runner, by name. The runners are read at the same time, so the whole read takes one timeout, not one for each runner.
// A reader that panics gives an unknown reading and leaves the others.
func ReadAll(ctx context.Context, runners []model.Runner, read Reader) map[string]model.Reading {
	results := make([]model.Reading, len(runners))

	var group sync.WaitGroup

	for index, runner := range runners {
		group.Go(func() { results[index] = guarded(ctx, runner, read) })
	}

	group.Wait()

	readings := make(map[string]model.Reading, len(runners))
	for index, runner := range runners {
		readings[runner.Name] = results[index]
	}

	return readings
}

// guarded returns the reading of read, or an unknown reading when read panics.
func guarded(ctx context.Context, runner model.Runner, read Reader) (reading model.Reading) {
	defer func() {
		if failure := recover(); failure != nil {
			reading = model.Unknown(fmt.Sprintf("the read failed: %v", failure))
		}
	}()

	return read(ctx, runner)
}

// Refusal says why no runner qualifies, with the earliest reset time when one is known. The runners give the order of the unknown readings.
func Refusal(runners []model.Runner, readings map[string]model.Reading, caps config.Pool, agent model.Agent) string {
	when := " No reset time is known."
	reset, resetKnown := EarliestReset(readings, caps)

	if resetKnown {
		when = " The earliest reset is " + formatReset(reset) + "."
	}

	unknown, needsLogin := unknownUsage(runners, readings)

	// A wait helps only when a reset is known or no runner lacks a login. A runner with no login stays unusable until someone logs in.
	wait := " Wait for it."
	if needsLogin && !resetKnown {
		when, wait = "", ""
	}

	head := fmt.Sprintf("no %s runner is under both caps (%s)", agent, capsText(caps))
	if len(caps) == 0 {
		head = fmt.Sprintf("no %s runner can be picked: the agent has no usage caps", agent)
	}

	return head + "." + when + unknown + wait
}

// unknownUsage returns one sentence for each runner with unknown usage, and whether one of them needs a login.
func unknownUsage(runners []model.Runner, readings map[string]model.Reading) (string, bool) {
	var (
		text       strings.Builder
		needsLogin bool
	)

	for _, runner := range runners {
		reading := readings[runner.Name]
		if _, known := reading.Usage(); !known {
			fmt.Fprintf(&text, " Unknown usage: %s: %s.", runner.Name, reading.Reason())

			needsLogin = needsLogin || reading.NeedsLogin()
		}
	}

	return text.String(), needsLogin
}

// Select returns the runner of the agent to use. It returns ErrNoRunner when the config has none of that agent.
// When runners exist and none has room, it returns a NoneQualifiesError: the run stops and never moves to another agent.
// busy names the runners that have work now. Select prefers a runner that is not in it, as Choose does.
func Select(ctx context.Context, runners []model.Runner, caps config.Pool, agent model.Agent, read Reader, busy ...string) (model.Runner, error) {
	mine := ofAgent(runners, agent)
	if len(mine) == 0 {
		return model.Runner{}, ErrNoRunner
	}

	readings := ReadAll(ctx, mine, read)

	picked, ok := Choose(mine, readings, caps, busy...)
	if !ok {
		return model.Runner{}, none(mine, readings, caps, agent)
	}

	return picked, nil
}

// SelectOverCap returns the runner of the agent with the lowest use, whatever the caps say. It is the pick of a run that the owner lets go over a cap.
// A runner with unknown usage is never picked, so it returns a NoneQualifiesError when no runner of the agent has a known usage.
func SelectOverCap(ctx context.Context, runners []model.Runner, caps config.Pool, agent model.Agent, read Reader, busy ...string) (model.Runner, error) {
	mine := ofAgent(runners, agent)
	if len(mine) == 0 {
		return model.Runner{}, ErrNoRunner
	}

	readings := ReadAll(ctx, mine, read)

	picked, ok := Choose(mine, readings, config.Pool{}, busy...)
	if !ok {
		return model.Runner{}, none(mine, readings, caps, agent)
	}

	return picked, nil
}

// FirstFree returns the first runner of the agent that busy does not name, else its first runner, and false when the config has none. It reads no usage.
func FirstFree(runners []model.Runner, agent model.Agent, busy ...string) (model.Runner, bool) {
	mine := ofAgent(runners, agent)
	for _, runner := range mine {
		if !slices.Contains(busy, runner.Name) {
			return runner, true
		}
	}

	if len(mine) == 0 {
		return model.Runner{}, false
	}

	return mine[0], true
}

// HasRoom reports whether the readings are not empty, every one of them is known, and no window of any is at or over its cap.
// A login with an unknown reading is no room: the engine adds no agent while it cannot see the usage.
func HasRoom(readings map[string]model.Reading, caps config.Pool) bool {
	if len(readings) == 0 {
		return false
	}

	for _, reading := range readings {
		usage, known := reading.Usage()
		if !known || len(OverCap(usage, caps)) > 0 {
			return false
		}
	}

	return true
}

// Headroom reads the usage of every runner of the agent and reports whether HasRoom holds. It uses the reader that Select uses, so no second read path exists.
func Headroom(ctx context.Context, runners []model.Runner, caps config.Pool, agent model.Agent, read Reader) bool {
	return HasRoom(ReadAll(ctx, ofAgent(runners, agent), read), caps)
}

// none builds the error of a pick that finds no runner with room.
func none(runners []model.Runner, readings map[string]model.Reading, caps config.Pool, agent model.Agent) *NoneQualifiesError {
	reset, _ := EarliestReset(readings, caps)
	wait, _ := Holding(runners, readings, caps)

	return &NoneQualifiesError{Message: Refusal(runners, readings, caps, agent), Reset: reset, Wait: wait}
}

// Command returns one line for each runner of the agent, then the pick. When none qualifies, the last line is "pick: none" and the error is a NoneQualifiesError.
func Command(ctx context.Context, runners []model.Runner, caps config.Pool, agent model.Agent, read Reader) ([]string, error) {
	mine := ofAgent(runners, agent)
	readings := ReadAll(ctx, mine, read)

	lines := make([]string, 0, len(mine)+1)
	for _, runner := range mine {
		lines = append(lines, runner.Name+": "+Describe(readings[runner.Name]))
	}

	picked, ok := Choose(mine, readings, caps)
	if !ok {
		return append(lines, "pick: none"), none(mine, readings, caps, agent)
	}

	return append(lines, "pick: "+picked.Name), nil
}

func ofAgent(runners []model.Runner, agent model.Agent) []model.Runner {
	var mine []model.Runner

	for _, runner := range runners {
		if runner.Agent == agent {
			mine = append(mine, runner)
		}
	}

	return mine
}

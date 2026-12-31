package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
)

var errNoLedger = errors.New("the ledger of the engine is not open yet")

// usesOf lists the recorded calls of a login that started at since or later.
type usesOf func(ctx context.Context, login string, since time.Time) ([]pool.Use, error)

// engineUses reads the recorded calls from the ledger of the engine. The engine opens its ledger when it is built, after the logins that read it, so it is bound once built.
type engineUses struct{ bound atomic.Pointer[usesOf] }

func (u *engineUses) read(ctx context.Context, login string, since time.Time) ([]pool.Use, error) {
	bound := u.bound.Load()
	if bound == nil {
		return nil, errNoLedger
	}

	return (*bound)(ctx, login, since)
}

// bind gives the logins the ledger of the engine that was built. The engine and its error pass through.
func (l logins) bind(engine *flow.Engine, err error) (*flow.Engine, error) {
	if err == nil {
		read := usesOf(engine.UsesOf)
		l.uses.bound.Store(&read)
	}

	return engine, err
}

// countedReader returns the usage of a runner as read gives it. A runner whose usage is unknown and whose agent has a usage window in the config gets
// the reading that the engine counts from its own record of the calls of that runner. A reading that read knows is never replaced.
func countedReader(cfg config.Config, read pool.Reader, uses usesOf, now func() time.Time) pool.Reader {
	return func(ctx context.Context, runner model.Runner) model.Reading {
		reading := read(ctx, runner)
		if _, known := reading.Usage(); known {
			return reading
		}

		windows := countedOf(cfg.Counted, runner.Agent)
		if len(windows) == 0 {
			return reading
		}

		at := now()

		calls, err := uses(ctx, runner.Name, pool.Since(windows, at))
		if err != nil {
			return model.Unknown(fmt.Sprintf("read the calls of the runner %s: %v", runner.Name, err))
		}

		return pool.Counted(windows, calls, at)
	}
}

// countedOf returns the counted windows of one agent, shortest first.
func countedOf(windows []config.CountedWindow, agent model.Agent) []config.CountedWindow {
	var mine []config.CountedWindow

	for _, window := range windows {
		if window.Agent == agent {
			mine = append(mine, window)
		}
	}

	return mine
}

// poolStanding returns the function that reads the usage of one runner and says whether it has room under the usage caps of its agent, is spent, or is unknown.
func poolStanding(cfg config.Config, read pool.Reader) func(ctx context.Context, login string) (flow.Standing, error) {
	return func(ctx context.Context, login string) (flow.Standing, error) {
		index := slices.IndexFunc(cfg.Runners, func(runner model.Runner) bool { return runner.Name == login })
		if index < 0 {
			return flow.Standing{}, fmt.Errorf("%w: %q", errUnknownRunner, login)
		}

		runner := cfg.Runners[index]

		return standingOf(login, read(ctx, runner), cfg.Pools[runner.Agent]), nil
	}
}

// standingOf says how a reading stands against the caps: unknown when the reading is, spent when a window is at or over its cap, and room otherwise.
func standingOf(login string, reading model.Reading, caps config.Pool) flow.Standing {
	usage, known := reading.Usage()
	if !known {
		return flow.Standing{State: flow.StandingUnknown, Reason: reading.Reason()}
	}

	if len(pool.OverCap(usage, caps)) == 0 {
		return flow.Standing{State: flow.StandingRoom}
	}

	alone := map[string]model.Reading{login: reading}
	reset, _ := pool.EarliestReset(alone, caps)
	wait, _ := pool.Holding([]model.Runner{{Name: login}}, alone, caps)

	return flow.Standing{State: flow.StandingSpent, Reset: reset, Wait: wait}
}

// Standing says how the login stands against the usage caps of its agent. A project that the config lacks is an error: no guess.
func (l logins) Standing(ctx context.Context, project, login string) (flow.Standing, error) {
	if _, ok := l.projects[project]; !ok {
		return flow.Standing{}, fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	return l.standing(ctx, login)
}

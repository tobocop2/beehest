package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
	"github.com/tobocop2/beehest/internal/proc"
)

// warned is the warning of a check with the text, and nil for no text.
func warned(text string) error {
	if text == "" {
		return nil
	}

	return warning(text)
}

// countsUsage reports whether the config counts the usage of an agent against a cap, from the ledger of the engine.
func countsUsage(cfg config.Config, agent model.Agent) bool {
	return slices.ContainsFunc(cfg.Counted, func(window config.CountedWindow) bool {
		_, capped := cfg.Pools[agent][window.Name]

		return window.Agent == agent && capped
	})
}

// countedWarning is what a command with no engine says about a login whose usage the engine counts.
func countedWarning(login string) string {
	return "cannot read the usage of login " + login + " here, so beehest cannot say whether it is under its limits: the engine counts it from its ledger"
}

// sayRoundLimits is sayLimits for a command that starts the items, when one of them is a round item.
func (f flowCommands) sayRoundLimits(stderr io.Writer, cfg config.Config, opts flow.Options, items ...string) {
	if slices.ContainsFunc(items, model.IsRoundItem) {
		f.sayStartLimits(f.ctx, stderr, cfg, opts)
	}
}

// sayStartLimits is sayLimits with the usage reads of the factory. A factory with none says nothing.
func (f flowCommands) sayStartLimits(ctx context.Context, stderr io.Writer, cfg config.Config, opts flow.Options) {
	if f.factory.Logins != nil {
		sayLimits(ctx, stderr, cfg, f.factory.Logins(opts))
	}
}

// sayLimits writes one warning for each login of the config that is at or over a limit now, or whose usage cannot be read. It stops nothing.
// A context that ended during the reads writes none.
// reads holds the usage read of each agent that reports one.
func sayLimits(ctx context.Context, stderr io.Writer, cfg config.Config, reads map[model.Agent]func(context.Context, model.Runner) model.Reading) {
	limited := limitedRunners(cfg, reads)
	readings := readRunners(notingLeft(ctx, stderr, "warning: "), limited, reads)

	if ctx.Err() != nil {
		return
	}

	for _, runner := range limited {
		text := countedWarning(runner.Name)
		if reads[runner.Agent] != nil {
			text = pool.Warning(runner.Name, readings[runner.Name], cfg.Pools[runner.Agent])
		}

		if text != "" {
			// A failed write to stderr has no recovery.
			_, _ = fmt.Fprintf(stderr, "warning: %s\n", text)
		}
	}
}

// notingLeft returns a context for usage reads. It writes one line to out, after the prefix, for the processes that the kill at the end of a read could not end.
func notingLeft(ctx context.Context, out io.Writer, prefix string) context.Context {
	var mu sync.Mutex // the reads run side by side

	return proc.WithLeft(ctx, func(err error) {
		mu.Lock()
		defer mu.Unlock()

		// A failed write to the terminal has no recovery.
		_, _ = fmt.Fprintf(out, "%sprocesses may still run after a usage read: %s\n", prefix, err)
	})
}

// readRunners reads the usage of each runner. A runner whose agent reports none reads empty.
func readRunners(ctx context.Context, runners []model.Runner, reads map[model.Agent]func(context.Context, model.Runner) model.Reading) map[string]model.Reading {
	return pool.ReadAll(ctx, runners, func(ctx context.Context, runner model.Runner) model.Reading {
		if read := reads[runner.Agent]; read != nil {
			return read(ctx, runner)
		}

		return model.Reading{}
	})
}

// limitedRunners are the runners of the config that have a limit: a cap on a usage that the agent reports, or on one that the engine counts.
func limitedRunners(cfg config.Config, reads map[model.Agent]func(context.Context, model.Runner) model.Reading) []model.Runner {
	var limited []model.Runner

	for _, runner := range cfg.Runners {
		if reads[runner.Agent] != nil && len(cfg.Pools[runner.Agent]) > 0 || countsUsage(cfg, runner.Agent) {
			limited = append(limited, runner)
		}
	}

	return limited
}

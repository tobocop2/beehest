package cli

import (
	"path/filepath"

	"github.com/tobocop2/beehest/internal/config"
)

// uncappedRound says why no new run of a round starts under cfg, and what to do. It is empty when a round may start:
// the config caps the spend of the week, or it allows a round with no cap.
func uncappedRound(cfg config.Config) string {
	if cfg.Agents.MaxWeekBudgetUSD > 0 || cfg.Agents.AllowUncappedRounds {
		return ""
	}

	file := filepath.Join(cfg.Dir, config.RunnersFileName)

	return "A round starts many runs, so it needs a cap for the week. Add max_week_budget_usd = 300 to agents() in " + file + ", or set BEEHEST_AGENTS_MAX_WEEK_BUDGET_USD=300. " +
		"For a local model or a subscription, you can run with no cap: add allow_uncapped_rounds = True to agents() in the same file, or set BEEHEST_AGENTS_ALLOW_UNCAPPED_ROUNDS=true. " +
		"max_budget_usd, max_run_budget_usd and max_tree_budget_usd do not limit a round, because each step, item and pass starts its own sum."
}

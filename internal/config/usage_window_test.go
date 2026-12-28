package config_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// loadUsageWindows loads a runners file against the registry of the tests, with the agent codex added: it reports no usage and no cost.
func loadUsageWindows(t *testing.T, text string) (config.Config, config.Problems) {
	t.Helper()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "runners.star"), text)

	adapters := registry()
	adapters.Agents["codex"] = &config.Entry{NoCost: true}

	return config.LoadFolder(dir, nil, adapters)
}

const goodWindow = `usage_window(agent = "opencode", name = "go_five_hour", hours = 5, budget = 12.0, unit = "usd", max = 90)` + "\n"

func TestUsageWindow_ALoadedWindowDeclaresACapForTheAgentAndPoolSetsIt(t *testing.T) {
	t.Parallel()

	cfg, problems := loadUsageWindows(t, goodWindow)

	require.Empty(t, problems)
	require.InDelta(t, 90.0, cfg.Pools["opencode"]["go_five_hour"], 0)
	require.Equal(t, []config.CountedWindow{{
		Agent: "opencode", Name: "go_five_hour", Length: 5 * time.Hour, Anchor: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Budget: 12, Unit: config.UnitUSD, Max: 90,
	}}, cfg.Counted)

	capped, problems := loadUsageWindows(t, goodWindow+"pool(go_five_hour = 80)\n")

	require.Empty(t, problems)
	require.InDelta(t, 80.0, capped.Pools["opencode"]["go_five_hour"], 0)
}

func TestUsageWindow_ACallThatNamesAUnitAndAnAnchorKeepsThem(t *testing.T) {
	t.Parallel()

	cfg, problems := loadUsageWindows(t, `usage_window(agent = "codex", name = "cx_day", hours = 24, budget = 40, unit = "calls", anchor = "2026-03-02T07:30:00+02:00", max = 85)`+"\n")

	require.Empty(t, problems)
	require.Len(t, cfg.Counted, 1)
	require.Equal(t, config.UnitCalls, cfg.Counted[0].Unit)
	require.True(t, cfg.Counted[0].Anchor.Equal(time.Date(2026, 3, 2, 5, 30, 0, 0, time.UTC)))
	require.InDelta(t, 85.0, cfg.Pools["codex"]["cx_day"], 0)
}

func TestUsageWindow_TwoWindowsOfOneAgentAreOrderedShortestFirst(t *testing.T) {
	t.Parallel()

	week := `usage_window(agent = "opencode", name = "go_week", hours = 168, budget = 30.0, max = 95)` + "\n"
	cfg, problems := loadUsageWindows(t, week+goodWindow)

	require.Empty(t, problems)
	require.Len(t, cfg.Counted, 2)
	require.Equal(t, "go_five_hour", cfg.Counted[0].Name)
	require.Equal(t, "go_week", cfg.Counted[1].Name)
	require.Equal(t, config.Pool{"go_five_hour": 90, "go_week": 95}, cfg.Pools["opencode"])
}

func TestUsageWindow_TwoAgentsMayShareANameWithOneDefaultCap(t *testing.T) {
	t.Parallel()

	shared := `usage_window(agent = "codex", name = "go_five_hour", hours = 5, budget = 40, unit = "calls", max = 90)` + "\n"
	cfg, problems := loadUsageWindows(t, goodWindow+shared+"pool(go_five_hour = 70)\n")

	require.Empty(t, problems)
	require.InDelta(t, 70.0, cfg.Pools["opencode"]["go_five_hour"], 0)
	require.InDelta(t, 70.0, cfg.Pools["codex"]["go_five_hour"], 0)
}

func TestUsageWindow_AnAgentThatReportsUsageIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadUsageWindows(t, `usage_window(agent = "claude", name = "cl_hour", hours = 5, budget = 12.0, max = 90)`+"\n")

	require.NotEmpty(t, problems)
	require.Contains(t, problems.Error(), "reports usage")
}

func TestUsageWindow_EachBadValueIsRefusedAndNamesItsKey(t *testing.T) {
	t.Parallel()

	const (
		five = `usage_window(agent = "opencode", name = "go_five_hour", hours = 5, budget = 12.0, max = 90)` + "\n"
		head = `agent = "opencode", name = "w", `
	)

	tests := []struct{ name, text, want string }{
		{"hours_zero", `usage_window(` + head + `hours = 0, budget = 12.0, max = 90)`, "hours"},
		{"hours_negative", `usage_window(` + head + `hours = -1, budget = 12.0, max = 90)`, "hours"},
		{"hours_too_short", `usage_window(` + head + `hours = 0.0000000000001, budget = 12.0, max = 90)`, "hours"},
		{"hours_too_long", `usage_window(` + head + `hours = 721, budget = 12.0, max = 90)`, "hours"},
		{"hours_missing", `usage_window(` + head + `budget = 12.0, max = 90)`, "hours"},
		{"budget_zero", `usage_window(` + head + `hours = 5, budget = 0, max = 90)`, "budget"},
		{"budget_nan", `usage_window(` + head + `hours = 5, budget = float("nan"), max = 90)`, "budget"},
		{"budget_infinite", `usage_window(` + head + `hours = 5, budget = float("inf"), max = 90)`, "budget"},
		{"unit_bad", `usage_window(` + head + `hours = 5, budget = 12.0, unit = "tokens", max = 90)`, "unit"},
		{"anchor_bad", `usage_window(` + head + `hours = 5, budget = 12.0, anchor = "yesterday", max = 90)`, "anchor"},
		{"max_zero", `usage_window(` + head + `hours = 5, budget = 12.0, max = 0)`, "max"},
		{"max_over", `usage_window(` + head + `hours = 5, budget = 12.0, max = 101)`, "max"},
		{"name_blank", `usage_window(agent = "opencode", name = " ", hours = 5, budget = 12.0, max = 90)`, "name"},
		{"agent_unknown", `usage_window(agent = "nosuch", name = "w", hours = 5, budget = 12.0, max = 90)`, "agent"},
		{"name_twice", five + `usage_window(agent = "opencode", name = "go_five_hour", hours = 6, budget = 12.0, max = 90)`, "name"},
		{"equal_hours", five + `usage_window(agent = "opencode", name = "other", hours = 5, budget = 12.0, max = 90)`, "hours"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadUsageWindows(t, tt.text+"\n")

			require.NotEmpty(t, problems)
			require.Contains(t, problems.Error(), tt.want)
		})
	}
}

func TestUsageWindow_UsdForAnAgentThatReportsNoCostIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadUsageWindows(t, `usage_window(agent = "codex", name = "cx_day", hours = 24, budget = 40, unit = "usd", max = 85)`+"\n")

	require.NotEmpty(t, problems)
	require.Contains(t, problems.Error(), "reports no cost")

	_, problems = loadUsageWindows(t, `usage_window(agent = "codex", name = "cx_day", hours = 24, budget = 40, max = 85)`+"\n")

	require.NotEmpty(t, problems, "usd is the default unit, so a call that names none is refused too")
}

func TestUsageWindow_ANameOfAnotherDefaultIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadUsageWindows(t, `usage_window(agent = "opencode", name = "five_hour", hours = 5, budget = 12.0, max = 50)`+"\n")

	require.NotEmpty(t, problems)
	require.Contains(t, problems.Error(), "default")

	other := `usage_window(agent = "codex", name = "go_five_hour", hours = 5, budget = 40, unit = "calls", max = 50)` + "\n"
	_, problems = loadUsageWindows(t, goodWindow+other)

	require.NotEmpty(t, problems)
	require.Contains(t, problems.Error(), "default")
}

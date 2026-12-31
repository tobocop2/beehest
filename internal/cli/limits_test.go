package cli_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	countedRunners = "runner(name = \"g\", agent = \"opencode\")\n" +
		"usage_window(agent = \"opencode\", name = \"go_five_hour\", hours = 5, budget = 12.0, unit = \"usd\", max = 90)\n"
	overText     = "login a uses 93% of its seven-day window, at or over the limit of 90%, and the window resets at 2026-11-01T05:00:00Z"
	unreadText   = "cannot read the usage of login a, so beehest cannot say whether it is under its limits: the token is old"
	countedText  = "cannot read the usage of login g here, so beehest cannot say whether it is under its limits: the engine counts it from its ledger"
	sevenDayName = "seven_day"
)

// sevenDayUse reads a claude login that used percent of its seven-day window. Its default limit is 90.
func sevenDayUse(percent float64) func(context.Context, model.Runner) model.Reading {
	return func(context.Context, model.Runner) model.Reading {
		return model.Known(model.Usage{Windows: []model.Window{{Name: sevenDayName, Percent: percent, ResetsAt: time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)}}})
	}
}

func unreadUse(context.Context, model.Runner) model.Reading { return model.Unknown("the token is old") }

func TestDoctor_ALoginAtOrOverALimitWarnsAndStopsNothing(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		percent float64
		want    string
	}{
		"over":  {93, "WARN login of a has plan limits\n     " + overText},
		"at":    {90, "WARN login of a has plan limits\n     login a uses 90% of its seven-day window"},
		"under": {89, "ok   login of a has plan limits\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := newMachine(t)

			code, out := runDoctor(t, m, cli.Doctor{Logins: claudeLogin(sevenDayUse(tc.percent))}, m.env())

			require.Equal(t, 0, code, out)
			assert.Contains(t, out, tc.want)
		})
	}
}

func TestDoctor_ALoginWithNoConfigDirWarnsAboutItsLimitsAndAnUnreadUsage(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		runners string
		read    func(context.Context, model.Runner) model.Reading
		want    string
	}{
		"over":    {validRunners, sevenDayUse(93), "WARN usage limits of a\n     " + overText},
		"unread":  {validRunners, unreadUse, "WARN usage limits of a\n     " + unreadText},
		"under":   {validRunners, sevenDayUse(10), "ok   usage limits of a\n"},
		"counted": {countedRunners, sevenDayUse(10), "WARN usage limits of g\n     " + countedText},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := newMachine(t)
			writeConfig(t, m.config, "runners.star", tc.runners)

			code, out := runDoctor(t, m, cli.Doctor{Logins: claudeLogin(tc.read)}, m.env())

			require.Equal(t, 0, code, out)
			assert.Contains(t, out, tc.want)
		})
	}
}

func TestRun_TheStartOfARoundWarnsAboutALoginAtItsLimit(t *testing.T) {
	t.Parallel()

	const round = "round/integration/s1"

	for name, tc := range map[string]struct {
		runners string
		read    func(context.Context, model.Runner) model.Reading
		item    string
		want    string
	}{
		"over":             {validRunners, sevenDayUse(93), round, "warning: " + overText + "\n"},
		"unread":           {validRunners, unreadUse, round, "warning: " + unreadText + "\n"},
		"counted":          {countedRunners, sevenDayUse(10), round, "warning: " + countedText + "\n"},
		"under":            {validRunners, sevenDayUse(10), round, ""},
		"an_item_no_round": {validRunners, sevenDayUse(93), "12", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			writeConfig(t, rig.dir, "runners.star", tc.runners)
			rig.logins = map[model.Agent]func(context.Context, model.Runner) model.Reading{"claude": tc.read}

			code, _, stderr := rig.execute(t.Context(), "run", tc.item)

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, []string{tc.item + "@p"}, rig.runner.items, "a warning stops nothing")

			if tc.want == "" {
				assert.NotContains(t, stderr, "warning: ")

				return
			}

			assert.Contains(t, stderr, tc.want)
		})
	}
}

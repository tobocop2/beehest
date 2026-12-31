package model_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestUsageWait_TextAndSame(t *testing.T) {
	t.Parallel()

	reset := time.Date(2026, 11, 1, 5, 0, 10, 0, time.UTC)
	wait := model.UsageWait{Login: "a", Window: "seven_day", Use: 93.5, Limit: 90, ResetsAt: reset}

	assert.Equal(t, "login a uses 93.5% of its seven-day window, at or over the limit of 90%, and the window resets at 2026-11-01T05:00:10Z", wait.Text())
	assert.Equal(t, "login a uses 93.5% of its seven-day window, at or over the limit of 90%, and the window reports no reset time",
		model.UsageWait{Login: "a", Window: "seven_day", Use: 93.5, Limit: 90}.Text())

	change := func(edit func(*model.UsageWait)) model.UsageWait {
		other := wait
		edit(&other)

		return other
	}

	for name, tc := range map[string]struct {
		other model.UsageWait
		same  bool
	}{
		"more_use":                   {change(func(w *model.UsageWait) { w.Use = 99 }), true},
		"the_same_minute":            {change(func(w *model.UsageWait) { w.ResetsAt = reset.Add(40 * time.Second) }), true},
		"over_a_minute_border":       {change(func(w *model.UsageWait) { w.ResetsAt = reset.Add(-10200 * time.Millisecond) }), true},
		"a_minute_later":             {change(func(w *model.UsageWait) { w.ResetsAt = reset.Add(time.Minute) }), false},
		"a_minute_earlier":           {change(func(w *model.UsageWait) { w.ResetsAt = reset.Add(-time.Minute) }), false},
		"no_reset_time":              {change(func(w *model.UsageWait) { w.ResetsAt = time.Time{} }), false},
		"another_login":              {change(func(w *model.UsageWait) { w.Login = "b" }), false},
		"another_window":             {change(func(w *model.UsageWait) { w.Window = "five_hour" }), false},
		"another_limit":              {change(func(w *model.UsageWait) { w.Limit = 80 }), false},
		"a_later_reset":              {change(func(w *model.UsageWait) { w.ResetsAt = reset.Add(time.Hour) }), false},
		"nothing_recorded_before_it": {model.UsageWait{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.same, wait.Same(tc.other))
			assert.Equal(t, tc.same, tc.other.Same(wait), "the order of the two does not count")
		})
	}
}

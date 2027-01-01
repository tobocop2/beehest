package pool_test

import (
	"testing"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
)

func TestWarning_SaysEachWindowAtOrOverItsCapAndAnUnreadUsage(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		reading model.Reading
		want    string
	}{
		"under": {use(1, 1), ""},
		"at":    {use(90, 1), "login a uses 90% of its five-hour window, at or over the limit of 90%, and the window resets at 2026-10-24T05:00:00Z"},
		"both": {use(91, 96), "login a uses 91% of its five-hour window, at or over the limit of 90%, and the window resets at 2026-10-24T05:00:00Z. " +
			"login a uses 96% of its seven-day window, at or over the limit of 95%, and the window resets at 2026-10-25T07:00:00Z"},
		"unread": {model.Unknown("the token is old"), "cannot read the usage of login a, so beehest cannot say whether it is under its limits: the token is old"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := pool.Warning("a", tc.reading, caps); got != tc.want {
				t.Fatalf("Warning = %q, want %q", got, tc.want)
			}
		})
	}
}

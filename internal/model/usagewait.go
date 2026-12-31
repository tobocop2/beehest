package model

import (
	"fmt"
	"strings"
	"time"
)

// UsageWait is what holds a run that waits for a usage limit: the login that gets room first, its window over the limit, and the time of the reset.
type UsageWait struct {
	Login  string  `json:"login"`
	Window string  `json:"window"`
	Use    float64 `json:"use_percent"`
	Limit  float64 `json:"limit_percent"`
	// ResetsAt is the zero time for a window that reports no reset time, on which no run waits.
	ResetsAt time.Time `json:"resets_at,omitzero"`
}

// Text says the login, the window, its use, the limit and the time of the reset.
func (w UsageWait) Text() string {
	reset := "the window reports no reset time"
	if !w.ResetsAt.IsZero() {
		reset = "the window resets at " + w.ResetsAt.Format(time.RFC3339)
	}

	return fmt.Sprintf("login %s uses %g%% of its %s window, at or over the limit of %g%%, and %s",
		w.Login, w.Use, strings.ReplaceAll(w.Window, "_", "-"), w.Limit, reset)
}

// Same reports whether both are one wait. The use moves between two reads of one wait, and a reset time can move by less than a minute.
func (w UsageWait) Same(other UsageWait) bool {
	return w.Login == other.Login && w.Window == other.Window && w.Limit == other.Limit &&
		w.ResetsAt.Truncate(time.Minute).Equal(other.ResetsAt.Truncate(time.Minute))
}

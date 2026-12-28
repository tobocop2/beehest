package pool

import (
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

const percentOfBudget = 100.0

// Use is one recorded call of a login: the time it started and the cost it reported. A call with no cost has Cost 0.
type Use struct {
	At   time.Time
	Cost float64
}

// Counted returns the reading of a login that reports no usage, made from the uses of its own record.
// Each window is a cell of its grid: a use counts in the cell that holds its start time, and the cell ends where the next one starts.
// The windows come in the order given, which is shortest first. A login with no uses reads 0 percent.
func Counted(windows []config.CountedWindow, uses []Use, now time.Time) model.Reading {
	read := make([]model.Window, 0, len(windows))

	for _, window := range windows {
		start := cellStart(window, now)
		end := start.Add(window.Length)

		read = append(read, model.Window{Name: window.Name, Percent: usedIn(window, uses, start, end) / window.Budget * percentOfBudget, ResetsAt: end})
	}

	return model.Known(model.Usage{Windows: read})
}

// usedIn returns the amount of the uses that start in [start, end): their cost, or their count when the window counts calls.
func usedIn(window config.CountedWindow, uses []Use, start, end time.Time) float64 {
	var used float64

	for _, use := range uses {
		switch {
		case use.At.Before(start) || !use.At.Before(end):
		case window.Unit == config.UnitCalls:
			used++
		default:
			used += use.Cost
		}
	}

	return used
}

// Since returns the start of the earliest cell of the windows that holds now: the time from which the uses of a login count. It is now when there is no window.
func Since(windows []config.CountedWindow, now time.Time) time.Time {
	since := now

	for _, window := range windows {
		since = minTime(since, cellStart(window, now))
	}

	return since
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

// cellStart returns the start of the cell of the grid that holds now. The grid reaches before the anchor.
func cellStart(window config.CountedWindow, now time.Time) time.Time {
	elapsed := now.Sub(window.Anchor)
	index := elapsed / window.Length

	if elapsed%window.Length < 0 {
		index--
	}

	return window.Anchor.Add(index * window.Length)
}

package config

import (
	"cmp"
	"math"
	"slices"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	// UnitUSD counts the recorded cost of each finished call of a login against the budget of a counted window.
	UnitUSD = "usd"
	// UnitCalls counts each recorded call of a login against the budget of a counted window.
	UnitCalls = "calls"

	maxWindowHours = 720.0
)

// defaultAnchor is the start of the grid of a counted window that sets no anchor.
var defaultAnchor = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// CountedWindow is a usage window that the engine counts from its own record, for an agent that reports no usage.
// The window is a cell of the grid [Anchor + k*Length, Anchor + (k+1)*Length). Budget is the amount that is 100 percent, in Unit. Max is the default cap in percent.
type CountedWindow struct {
	Agent  model.Agent
	Name   string
	Length time.Duration
	Anchor time.Time
	Budget float64
	Unit   string
	Max    float64
}

func usageWindowSpec() spec {
	return spec{"usage_window", []string{"agent", "name", "hours", "budget", "max", "unit?", "anchor?"}}
}

// windowSpecs returns the registry windows and the counted windows that the file declared so far, one spec for each name.
func (f *runnersFile) windowSpecs() []model.WindowSpec {
	specs := slices.Clone(f.windows)

	for _, window := range f.counted {
		if !slices.ContainsFunc(specs, func(seen model.WindowSpec) bool { return seen.Name == window.Name }) {
			specs = append(specs, model.WindowSpec{Name: window.Name, DefaultMax: window.Max})
		}
	}

	return specs
}

func (f *runnersFile) addUsageWindow(at syntax.Position, kwargs []starlark.Tuple) error {
	var (
		agent, name         string
		hours, budget, most number
		unit, anchor        text
	)

	if err := usageWindowSpec().unpack(at, kwargs, &agent, &name, &hours, &budget, &most, &unit, &anchor); err != nil {
		return err
	}

	window, err := f.buildWindow(at, agent, name, float64(hours), float64(budget), float64(most), unit, anchor)
	if err != nil {
		return err
	}

	if err := f.refuseClash(at, window); err != nil {
		return err
	}

	f.counted = append(f.counted, window)
	slices.SortStableFunc(f.counted, func(a, b CountedWindow) int {
		return cmp.Or(cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.Length, b.Length))
	})

	if f.pools[window.Agent] == nil {
		f.pools[window.Agent] = Pool{}
	}

	f.pools[window.Agent][window.Name] = window.Max

	return nil
}

// buildWindow checks the values of one usage_window call and returns the window.
func (f *runnersFile) buildWindow(at syntax.Position, agent, name string, hours, budget, most float64, unit, anchor text) (CountedWindow, error) {
	parsed, err := f.adapters.parseAgent(agent)
	if err != nil {
		return CountedWindow{}, refuseAt(at, "usage_window: %w.", err)
	}

	entry := f.adapters.Agents[parsed]

	switch {
	case len(entry.Windows) > 0:
		return CountedWindow{}, refuseAt(at, "usage_window: the agent `%s` reports usage on its own, and the engine never replaces that reading. Remove the call.", parsed)
	case blank(name):
		return CountedWindow{}, refuseAt(at, "usage_window: `name` must be a non-empty string. Set it.")
	case !(hours > 0 && hours <= maxWindowHours):
		return CountedWindow{}, refuseAt(at, "usage_window `%s`: `hours` is %g: set it above 0 and up to %g.", name, hours, maxWindowHours)
	case !(budget > 0) || math.IsInf(budget, 0):
		return CountedWindow{}, refuseAt(at, "usage_window `%s`: `budget` is %g: set it to a finite number above 0.", name, budget)
	case !(most > 0 && most <= maxPercent):
		return CountedWindow{}, refuseAt(at, "usage_window `%s`: `max` is %g: set it above 0 and up to 100.", name, most)
	}

	window := CountedWindow{Agent: parsed, Name: name, Length: time.Duration(hours * float64(time.Hour)), Anchor: defaultAnchor, Budget: budget, Unit: UnitUSD, Max: most}

	if unit.Set {
		window.Unit = unit.Value
	}

	if window.Unit != UnitUSD && window.Unit != UnitCalls {
		return CountedWindow{}, refuseAt(at, "usage_window `%s`: `unit` is %q: set it to %q or %q.", name, window.Unit, UnitUSD, UnitCalls)
	}

	if window.Unit == UnitUSD && entry.NoCost {
		return CountedWindow{}, refuseAt(at, "usage_window `%s`: the agent `%s` reports no cost, so `unit` %q counts nothing. Set `unit = %q`.", name, parsed, UnitUSD, UnitCalls)
	}

	if anchor.Set {
		window.Anchor, err = time.Parse(time.RFC3339, anchor.Value)
		if err != nil {
			return CountedWindow{}, refuseAt(at, "usage_window `%s`: `anchor` is %q: write it as RFC 3339, such as 2026-01-01T00:00:00Z.", name, anchor.Value)
		}
	}

	return window, nil
}

// refuseClash refuses a window whose name or length another window already holds.
func (f *runnersFile) refuseClash(at syntax.Position, window CountedWindow) error {
	for _, seen := range f.counted {
		switch {
		case seen.Agent == window.Agent && seen.Name == window.Name:
			return refuseAt(at, "usage_window: the agent `%s` declares the name `%s` twice. Give each window its own `name`.", window.Agent, window.Name)
		case seen.Agent == window.Agent && seen.Length == window.Length:
			return refuseAt(at, "usage_window `%s`: the agent `%s` has a window of the same `hours` (`%s`). Give each window its own `hours`.", window.Name, window.Agent, seen.Name)
		case seen.Name == window.Name && seen.Max != window.Max:
			return refuseAt(at, "usage_window `%s`: the agents `%s` and `%s` declare it with the default caps %g and %g. Declare one default for the name.", window.Name, seen.Agent, window.Agent, seen.Max, window.Max)
		}
	}

	for _, declared := range f.windows {
		if declared.Name == window.Name && declared.DefaultMax != window.Max {
			return refuseAt(at, "usage_window `%s`: an agent declares the name with the default cap %g, and this window has %g. Declare one default for the name.", window.Name, declared.DefaultMax, window.Max)
		}
	}

	return nil
}

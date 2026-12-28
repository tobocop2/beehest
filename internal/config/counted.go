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

	minWindowHours = 0.01
	maxWindowHours = 720.0
)

// defaultAnchor is the start of the grid of a counted window that sets no anchor.
func defaultAnchor() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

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

// windowArgs holds the values of one usage_window call as written.
type windowArgs struct {
	agent, name         string
	hours, budget, most number
	unit, anchor        text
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
	window, err := f.parseWindow(at, kwargs)
	if err == nil {
		err = f.refuseClash(at, window)
	}

	if err != nil {
		return err
	}

	f.insertWindow(window)

	return nil
}

// insertWindow keeps the counted windows ordered by agent and then shortest first, and gives the pool of the agent the cap of the window.
func (f *runnersFile) insertWindow(window CountedWindow) {
	f.counted = append(f.counted, window)
	slices.SortStableFunc(f.counted, func(a, b CountedWindow) int {
		return cmp.Or(cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.Length, b.Length))
	})

	if f.pools[window.Agent] == nil {
		f.pools[window.Agent] = Pool{}
	}

	f.pools[window.Agent][window.Name] = window.Max
}

// parseWindow reads one usage_window call, checks its values and returns the window.
func (f *runnersFile) parseWindow(at syntax.Position, kwargs []starlark.Tuple) (CountedWindow, error) {
	var in windowArgs

	if err := usageWindowSpec().unpack(at, kwargs, &in.agent, &in.name, &in.hours, &in.budget, &in.most, &in.unit, &in.anchor); err != nil {
		return CountedWindow{}, err
	}

	parsed, err := f.adapters.parseAgent(in.agent)
	if err != nil {
		return CountedWindow{}, refuseAt(at, "usage_window: %w.", err)
	}

	if err = in.refuseValues(at, parsed, len(f.adapters.Agents[parsed].Windows) > 0); err != nil {
		return CountedWindow{}, err
	}

	return in.window(at, parsed, f.adapters.Agents[parsed].NoCost)
}

// refuseValues refuses an agent that reports usage on its own and a name or number that a window cannot have.
func (in windowArgs) refuseValues(at syntax.Position, agent model.Agent, reports bool) error {
	hours, budget, most := float64(in.hours), float64(in.budget), float64(in.most)

	switch {
	case reports:
		return refuseAt(at, "usage_window: the agent `%s` reports usage on its own, and the engine never replaces that reading. Remove the call.", agent)
	case blank(in.name):
		return refuseAt(at, "usage_window: `name` must be a non-empty string. Set it.")
	case !(hours >= minWindowHours && hours <= maxWindowHours):
		return refuseAt(at, "usage_window `%s`: `hours` is %g: set it from %g to %g.", in.name, hours, minWindowHours, maxWindowHours)
	case !(budget > 0) || math.IsInf(budget, 0):
		return refuseAt(at, "usage_window `%s`: `budget` is %g: set it to a finite number above 0.", in.name, budget)
	case !(most > 0 && most <= maxPercent):
		return refuseAt(at, "usage_window `%s`: `max` is %g: set it above 0 and up to 100.", in.name, most)
	}

	return nil
}

// window returns the window of the call, with the unit and the anchor that it names or their defaults.
func (in windowArgs) window(at syntax.Position, agent model.Agent, noCost bool) (CountedWindow, error) {
	unit, err := in.unitOf(at, agent, noCost)
	if err != nil {
		return CountedWindow{}, err
	}

	anchor, err := in.anchorOf(at)
	if err != nil {
		return CountedWindow{}, err
	}

	return CountedWindow{Agent: agent, Name: in.name, Length: time.Duration(float64(in.hours) * float64(time.Hour)), Anchor: anchor, Budget: float64(in.budget), Unit: unit, Max: float64(in.most)}, nil
}

// unitOf returns the unit of the call, usd when it names none, and refuses a unit that is not known or that the agent cannot report.
func (in windowArgs) unitOf(at syntax.Position, agent model.Agent, noCost bool) (string, error) {
	unit := UnitUSD
	if in.unit.Set {
		unit = in.unit.Value
	}

	switch {
	case unit != UnitUSD && unit != UnitCalls:
		return "", refuseAt(at, "usage_window `%s`: `unit` is %q: set it to %q or %q.", in.name, unit, UnitUSD, UnitCalls)
	case unit == UnitUSD && noCost:
		return "", refuseAt(at, "usage_window `%s`: the agent `%s` reports no cost, so `unit` %q counts nothing. Set `unit = %q`.", in.name, agent, UnitUSD, UnitCalls)
	}

	return unit, nil
}

// anchorOf returns the anchor of the call, the default anchor when it names none, and refuses a text that is not RFC 3339.
func (in windowArgs) anchorOf(at syntax.Position) (time.Time, error) {
	if !in.anchor.Set {
		return defaultAnchor(), nil
	}

	anchor, err := time.Parse(time.RFC3339, in.anchor.Value)
	if err != nil {
		return time.Time{}, refuseAt(at, "usage_window `%s`: `anchor` is %q: write it as RFC 3339, such as 2026-01-01T00:00:00Z.", in.name, in.anchor.Value)
	}

	return anchor, nil
}

// refuseClash refuses a window whose name or length another window already holds.
func (f *runnersFile) refuseClash(at syntax.Position, window CountedWindow) error {
	for _, seen := range f.counted {
		if err := clashWith(at, seen, window); err != nil {
			return err
		}
	}

	for _, declared := range f.windows {
		if declared.Name == window.Name && declared.DefaultMax != window.Max {
			return refuseAt(at, "usage_window `%s`: an agent declares the name with the default cap %g, and this window has %g. Declare one default for the name.", window.Name, declared.DefaultMax, window.Max)
		}
	}

	return nil
}

// clashWith refuses a window that repeats the name or the length of a window of the same agent, or the name with another default cap.
func clashWith(at syntax.Position, seen, window CountedWindow) error {
	switch {
	case seen.Agent == window.Agent && seen.Name == window.Name:
		return refuseAt(at, "usage_window: the agent `%s` declares the name `%s` twice. Give each window its own `name`.", window.Agent, window.Name)
	case seen.Agent == window.Agent && seen.Length == window.Length:
		return refuseAt(at, "usage_window `%s`: the agent `%s` has a window of the same `hours` (`%s`). Give each window its own `hours`.", window.Name, window.Agent, seen.Name)
	case seen.Name == window.Name && seen.Max != window.Max:
		return refuseAt(at, "usage_window `%s`: the agents `%s` and `%s` declare it with the default caps %g and %g. Declare one default for the name.", window.Name, seen.Agent, window.Agent, seen.Max, window.Max)
	}

	return nil
}

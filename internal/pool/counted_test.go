package pool_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
)

var (
	epoch      = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cellStart  = epoch.Add(5 * time.Hour)
	cellEnd    = cellStart.Add(5 * time.Hour)
	cellNow    = cellStart.Add(time.Hour)
	fiveWindow = config.CountedWindow{Agent: "opencode", Name: "go_five_hour", Length: 5 * time.Hour, Anchor: epoch, Budget: 10, Unit: config.UnitUSD, Max: 90}
	weekWindow = config.CountedWindow{Agent: "opencode", Name: "go_week", Length: 168 * time.Hour, Anchor: epoch, Budget: 100, Unit: config.UnitUSD, Max: 90}
)

// percentsOf returns the percent of each window of a counted reading, in order.
func percentsOf(t *testing.T, reading model.Reading) []float64 {
	t.Helper()

	usage, known := reading.Usage()
	require.True(t, known)

	percents := make([]float64, len(usage.Windows))
	for i, window := range usage.Windows {
		percents[i] = window.Percent
	}

	return percents
}

func TestCounted_PercentEqualsTheUseInTheGridWindow(t *testing.T) {
	t.Parallel()

	uses := []pool.Use{{At: cellStart.Add(time.Minute), Cost: 2}, {At: cellStart.Add(2 * time.Hour), Cost: 3}, {At: cellStart.Add(-time.Hour), Cost: 7}}

	assert.Equal(t, []float64{50}, percentsOf(t, pool.Counted([]config.CountedWindow{fiveWindow}, uses, cellNow)))
}

func TestCounted_APercentIsNotClampedAndAWindowBeforeTheAnchorHasAGrid(t *testing.T) {
	t.Parallel()

	before := epoch.Add(-3 * time.Hour)
	uses := []pool.Use{{At: before.Add(-time.Minute), Cost: 25}}

	assert.Equal(t, []float64{250}, percentsOf(t, pool.Counted([]config.CountedWindow{fiveWindow}, uses, before)), "the cell before the anchor starts 5 hours earlier")
}

func TestCounted_AUseAtTheStartCountsAndOneNanosecondBeforeDoesNot(t *testing.T) {
	t.Parallel()

	read := func(at time.Time) []float64 {
		return percentsOf(t, pool.Counted([]config.CountedWindow{fiveWindow}, []pool.Use{{At: at, Cost: 5}}, cellNow))
	}

	assert.Equal(t, []float64{50}, read(cellStart))
	assert.Equal(t, []float64{0}, read(cellStart.Add(-time.Nanosecond)))
	assert.Equal(t, []float64{50}, read(cellEnd.Add(-time.Nanosecond)))
	assert.Equal(t, []float64{0}, read(cellEnd), "the end belongs to the next window")
}

func TestCounted_TheResetIsTheEndOfTheWindow(t *testing.T) {
	t.Parallel()

	usage, known := pool.Counted([]config.CountedWindow{fiveWindow}, nil, cellNow).Usage()

	require.True(t, known)
	require.Len(t, usage.Windows, 1)
	assert.Equal(t, "go_five_hour", usage.Windows[0].Name)
	assert.True(t, usage.Windows[0].ResetsAt.Equal(cellEnd))
	assert.Zero(t, usage.Windows[0].Percent, "a login with no calls reads 0 percent")
}

func TestCounted_CallsUnitCountsEachCall(t *testing.T) {
	t.Parallel()

	calls := fiveWindow
	calls.Unit, calls.Budget = config.UnitCalls, 4
	uses := []pool.Use{{At: cellStart}, {At: cellStart.Add(time.Minute), Cost: 0}, {At: cellStart.Add(2 * time.Minute), Cost: 9}}

	assert.Equal(t, []float64{75}, percentsOf(t, pool.Counted([]config.CountedWindow{calls}, uses, cellNow)))
}

func TestCounted_TwoWindowsCountAcrossTheShortBoundary(t *testing.T) {
	t.Parallel()

	uses := []pool.Use{{At: cellStart.Add(-time.Hour), Cost: 20}, {At: cellStart.Add(time.Minute), Cost: 5}}

	assert.Equal(t, []float64{50, 25}, percentsOf(t, pool.Counted([]config.CountedWindow{fiveWindow, weekWindow}, uses, cellNow)))
}

func TestCounted_ACountedReadingGoesThroughChooseAndOverCap(t *testing.T) {
	t.Parallel()

	windows := []config.CountedWindow{fiveWindow, weekWindow}
	windowCaps := config.Pool{"go_five_hour": 90, "go_week": 90}
	spentNow := []pool.Use{{At: cellStart.Add(time.Minute), Cost: 9}}
	spentWeek := []pool.Use{{At: cellStart.Add(-2 * time.Hour), Cost: 95}}
	first, second := model.Runner{Name: "oc-1", Agent: "opencode"}, model.Runner{Name: "oc-2", Agent: "opencode"}

	usage, _ := pool.Counted(windows, spentNow, cellNow).Usage()
	over := pool.OverCap(usage, windowCaps)

	require.Len(t, over, 1, "a window at its cap is over it")
	assert.Equal(t, "go_five_hour", over[0].Name)

	room := map[string]model.Reading{"oc-1": pool.Counted(windows, spentNow, cellNow), "oc-2": pool.Counted(windows, nil, cellNow)}
	picked, found := pool.Choose([]model.Runner{first, second}, room, windowCaps)

	require.True(t, found)
	assert.Equal(t, "oc-2", picked.Name)

	spent := map[string]model.Reading{"oc-1": pool.Counted(windows, spentNow, cellNow), "oc-2": pool.Counted(windows, spentWeek, cellNow)}
	_, anyRoom := pool.Choose([]model.Runner{first, second}, spent, windowCaps)
	reset, known := pool.EarliestReset(spent, windowCaps)

	assert.False(t, anyRoom)
	require.True(t, known)
	assert.True(t, reset.Equal(cellEnd), "the earlier end of the two spent windows")
}

func TestSince_IsTheStartOfTheLongestCellThatHoldsNow(t *testing.T) {
	t.Parallel()

	assert.True(t, pool.Since([]config.CountedWindow{fiveWindow, weekWindow}, cellNow).Equal(epoch), "the week cell holds the 5 hour cell")
	assert.True(t, pool.Since([]config.CountedWindow{weekWindow, fiveWindow}, cellNow).Equal(epoch), "a later window does not move the start forward")
	assert.True(t, pool.Since([]config.CountedWindow{fiveWindow}, cellNow).Equal(cellStart))
	assert.True(t, pool.Since(nil, cellNow).Equal(cellNow), "no window reads nothing before now")
}

package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// twoSpawns is a workflow that starts items 21 and 22 with two spawn calls and gathers the value of joined.
func twoSpawns(joined string) string {
	return `def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22"], entry = "worker", name = "b")
    done = gather(` + joined + `, name = "all", failure = "return")
    command(name = "saw", run = ["saw", " ".join([one.item for one in done.results])])

def worker(item):
    command(name = "build", run = ["build"])
`
}

func TestSpawnResult_TwoSpawnsJoinedWithPlusAreRefusedAndTheTextNamesTheRepair(t *testing.T) {
	t.Parallel()

	for name, joined := range map[string]string{
		"two results":           "a + b",
		"a result and a list":   "a + b.runs",
		"a list and a result":   "a.runs + b",
		"a struct and a result": "struct(runs = a.runs) + b",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, twoSpawns(joined)), modeOff())
			require.ErrorContains(t, err, "the result of spawn cannot be joined with +. Join the lists of runs: first.runs + second.runs")
			require.Empty(t, h.commands.ranBy(testItem), "the parent goes no further")
		})
	}
}

func TestSpawnResult_TheRepairThatTheRefusalNamesGathersBothRuns(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, twoSpawns("a.runs + b.runs")), modeOff())
	require.NoError(t, err)
	assert.Equal(t, []string{"saw 21 22"}, h.commands.ranBy(testItem))
}

func TestSpawnResult_ItIsComparedByItsFields(t *testing.T) {
	t.Parallel()

	one, same, other := runsValue([]spawnedRun{{Item: "21", Run: "r"}}), runsValue([]spawnedRun{{Item: "21", Run: "r"}}), runsValue(nil)

	for _, row := range []struct {
		name string
		y    starlark.Value
		want bool
	}{
		{"a result with the same runs", same, true},
		{"a result with other runs", other, false},
		{"a plain struct", one.Struct, false},
	} {
		equal, err := starlark.Equal(one, row.y)
		require.NoError(t, err)
		assert.Equal(t, row.want, equal, row.name)

		equal, err = starlark.Equal(row.y, one)
		require.NoError(t, err)
		assert.Equal(t, row.want, equal, row.name+", on the left")
	}

	_, err := starlark.Binary(syntax.MINUS, one, other)
	require.ErrorContains(t, err, "unknown binary op: spawn_result - spawn_result")
}

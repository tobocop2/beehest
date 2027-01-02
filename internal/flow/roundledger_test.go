package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const roundSpawnFlow = `def worker(item):
    command(name = "w", run = ["w"])

def main(item):
    gather(spawn(items = ["21", "22"], entry = "worker", name = "fan"), name = "fan", failure = "return")
`

// roundOfNoRepository is a harness whose round item makes no worktree, so its spawn is the first step that touches the round.
func roundOfNoRepository(t *testing.T) *harness {
	t.Helper()

	h := newHarness(t)
	h.repository = func(string) bool { return false }
	h.trees = &fakeTrees{dir: t.TempDir(), ensured: &ensureLog{}}

	return h
}

// roundItemRow is one row of round_items, as a test reads it back.
type roundItemRow struct {
	Item, Run, State string
	Round, Attempt   int
}

func roundItemRows(t *testing.T, engine *Engine) []roundItemRow {
	t.Helper()

	rows, err := engine.ledger.DB().QueryContext(t.Context(), `SELECT item, run_id, state, round, attempt FROM round_items WHERE base = 'integration/s1' ORDER BY item`)
	require.NoError(t, err)

	defer func() { require.NoError(t, rows.Close()) }()

	var got []roundItemRow

	for rows.Next() {
		var row roundItemRow

		require.NoError(t, rows.Scan(&row.Item, &row.Run, &row.State, &row.Round, &row.Attempt))

		got = append(got, row)
	}

	require.NoError(t, rows.Err())

	return got
}

func TestRoundLedger_TheSpawnOfARoundItemOpensTheRoundAndRecordsEachChildRun(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, roundSpawnFlow), modeOff())
	require.NoError(t, err)

	var (
		status, build, steps string
		number               int
	)

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT round, status, build_version, step_versions FROM rounds WHERE base = 'integration/s1'`).Scan(&number, &status, &build, &steps))
	assert.Equal(t, 1, number)
	assert.Equal(t, "open", status)
	assert.Equal(t, testVersion, build, "the round records the build that spawned")
	assert.Equal(t, moduleVersions(), steps, "the round records the version of each step module")
	assert.Equal(t, []roundItemRow{
		{Item: "21", Run: "item-21-r1", State: "running", Round: 1, Attempt: 1},
		{Item: "22", Run: "item-22-r1", State: "running", Round: 1, Attempt: 1},
	}, roundItemRows(t, engine))
}

func TestRoundLedger_TheSpawnOfAnItemThatIsNoRoundWritesNoRoundRow(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, roundSpawnFlow), modeOff())
	require.NoError(t, err)

	var count int

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM rounds) + (SELECT count(*) FROM round_items)`).Scan(&count))
	assert.Zero(t, count)
}

func TestRoundLedger_AFailedLedgerWriteFailsTheSpawnAndNamesTheRoundItem(t *testing.T) {
	t.Parallel()

	for name, table := range map[string]string{"round": "rounds", "items": "round_items"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			engine := roundOfNoRepository(t).engine(t)

			_, err := engine.ledger.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE INSERT ON `+table+` BEGIN SELECT RAISE(ABORT, 'refused'); END`)
			require.NoError(t, err)

			_, err = engine.RunFile(testRound, testProject, writeFlow(t, roundSpawnFlow), modeOff())
			require.ErrorContains(t, err, "spawn of "+testRound)
			require.ErrorContains(t, err, "in the ledger")
		})
	}
}

func TestRoundLedger_ASecondAttemptOfAnItemRecordsItsAttemptNumber(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	require.NoError(t, engine.recordRound(t.Context(), testRound, []spawnedRun{{Item: "21", Run: "item-21-r2"}}))
	assert.Equal(t, []roundItemRow{{Item: "21", Run: "item-21-r2", State: "running", Round: 1, Attempt: 2}}, roundItemRows(t, engine))
}

package flow

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
)

const testRoundBase = "integration/s1"

// beginRound opens a round of the base in the ledger of the state folder, with one running item, as the spawn of the round item writes it.
func beginRound(t *testing.T, dir, base string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, dir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	number, err := held.BeginRound(t.Context(), base, testVersion, moduleVersions())
	require.NoError(t, err)
	require.NoError(t, held.SetRoundItem(t.Context(), ledger.RoundItem{Base: base, Round: number, Item: "21", Attempt: 1, Run: "item-21-r1", State: ledger.ItemRunning}))
}

// roundRow reads the status of round 1 of the base and the state of its item 21.
func roundRow(t *testing.T, dir, base string) (string, string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, dir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	var status, state string

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT status, (SELECT state FROM round_items WHERE base = ? AND round = 1 AND item = '21') FROM rounds WHERE base = ? AND round = 1`, base, base).Scan(&status, &state))

	return status, state
}

func TestRoundClose_ABaseWithNoOpenRoundIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)

	_, err := client.OpenRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound)
	require.ErrorContains(t, err, testRoundBase)

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound)
	require.ErrorContains(t, err, testRoundBase)
}

func TestRoundClose_TheOpenRunOfTheRoundIsCancelledThenTheRoundIsClosedWithItsRowsKept(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, waitFlow)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testRound)
	waitOn(t, ownerAsks(t, harness))
	beginRound(t, harness.opts.StateDir, testRoundBase)

	open, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, open)

	number, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number)
	assert.Equal(t, runCancelled, stateOfRun(t, client, "item-round/integration/s1-r1"), "the close cancels the open run of the round")

	status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
	assert.Equal(t, "closed", status)
	assert.Equal(t, string(runCancelled), state, "the item state is the word of the run state")

	harness.tick(t)
	receive(t, done)
}

func TestRoundClose_ARoundWithNoRunOrAFinishedRunClosesWithNothingToStop(t *testing.T) {
	t.Parallel()

	for name, ran := range map[string]bool{"no run": false, "finished run": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := roundOfNoRepository(t)
			harness.flowIs(t, noWorkFlow)

			if ran {
				_, err := harness.engine(t).Run(testRound, testProject)
				require.NoError(t, err)
			}

			client := harness.client(t, testVersion)
			beginRound(t, harness.opts.StateDir, testRoundBase)

			number, err := client.CloseRound(t.Context(), testRoundBase)
			require.NoError(t, err)
			assert.Equal(t, 1, number)

			status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
			assert.Equal(t, "closed", status)
			assert.Equal(t, string(runCancelled), state, "the item state is the word of the run state")
		})
	}
}

func TestRoundClose_ARunThatCannotBeStoppedLeavesTheRoundOpen(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	client := harness.client(t, testVersion)
	beginRound(t, harness.opts.StateDir, "bad base")

	_, err := client.CloseRound(t.Context(), "bad base")
	require.ErrorIs(t, err, ErrBadItem)

	status, state := roundRow(t, harness.opts.StateDir, "bad base")
	assert.Equal(t, "open", status)
	assert.Equal(t, "running", state)
}

func TestRoundClose_ALedgerThatCannotOpenNamesTheBase(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	client := harness.client(t, testVersion)
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "elsewhere.db"), filepath.Join(harness.opts.StateDir, ledger.FileName)))

	_, err := client.OpenRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, "read the round of base "+testRoundBase)

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, "close the round of base "+testRoundBase)

	require.ErrorContains(t, client.RestartRound(t.Context(), testRoundBase), "restart the round of base "+testRoundBase)
}

// childRunsAreRead is a store whose list fails when the rows hold the run of item 21, which only the read of the runs of the items of the round lists.
func childRunsAreRead(store dbos.Client) dbos.Client {
	return (&forkFault{list: func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
		if slices.ContainsFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ID == "item-21-r1" }) {
			return nil, errors.New("the store failed")
		}

		return rows, err
	}}).over(store)
}

func TestRoundClose_AnItemWhoseRunFinishedKeepsItsEndState(t *testing.T) {
	t.Parallel()

	harness := roundOfNoRepository(t)
	engine := harness.engine(t)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, roundSpawnFlow), modeOff())
	require.NoError(t, err)

	client := harness.client(t, testVersion)
	require.Equal(t, runDone, stateOfRun(t, client, "item-21-r1"))

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)

	status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
	assert.Equal(t, "closed", status)
	assert.Equal(t, string(runDone), state, "the close keeps the state of a run that ended")
	assert.Equal(t, []roundItemRow{
		{Item: "21", Run: "item-21-r1", State: string(runDone), Round: 1, Attempt: 1},
		{Item: "22", Run: "item-22-r1", State: string(runDone), Round: 1, Attempt: 1},
	}, roundItemRows(t, engine))
}

func TestRoundClose_TheCancelledItemStateIsTheWordOfTheCancelledRunState(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ledger.ItemCancelled, ledger.ItemState(runCancelled))
}

func TestRoundClose_AnOpenRoundRunWithNoRoundInTheLedgerIsRefusedAndKeepsRunning(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, waitFlow)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testRound)
	waitOn(t, ownerAsks(t, harness))

	_, err := client.CloseRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound)
	assert.Equal(t, runRunning, stateOfRun(t, client, "item-round/integration/s1-r1"), "a close that finds no round stops nothing")

	require.NoError(t, client.Cancel(testRound))
	harness.tick(t)
	receive(t, done)
}

func TestRoundClose_AFailedReadOrWriteOfTheItemsLeavesTheRoundOpen(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		fault func(t *testing.T, client *Client, held *ledger.Ledger)
		want  string
	}{
		"items that do not read": {func(t *testing.T, _ *Client, held *ledger.Ledger) {
			t.Helper()
			_, err := held.DB().ExecContext(t.Context(), `UPDATE round_items SET attempt = 'x' WHERE item = '22'`)
			require.NoError(t, err)
		}, "read the running items of round 1 of base " + testRoundBase},
		"runs that do not read": {func(_ *testing.T, client *Client, _ *ledger.Ledger) {
			client.flow = childRunsAreRead(client.flow)
		}, "stop the runs of round 1 of base " + testRoundBase},
		"an end state that is not written": {func(t *testing.T, _ *Client, held *ledger.Ledger) {
			t.Helper()
			_, err := held.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE UPDATE ON round_items BEGIN SELECT RAISE(ABORT, 'refused'); END`)
			require.NoError(t, err)
		}, "record item 21 of round 1 of base " + testRoundBase},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := roundOfNoRepository(t)
			engine := harness.engine(t)

			_, err := engine.RunFile(testRound, testProject, writeFlow(t, roundSpawnFlow), modeOff())
			require.NoError(t, err)

			client := harness.client(t, testVersion)
			test.fault(t, client, engine.ledger)

			_, err = client.CloseRound(t.Context(), testRoundBase)
			require.ErrorContains(t, err, test.want)

			status, _ := roundRow(t, harness.opts.StateDir, testRoundBase)
			assert.Equal(t, "open", status)
		})
	}
}

// beginRoundOf opens a round of the base in the ledger of the state folder, with item 21 running under the run id, as the spawn writes a run that it joined.
func beginRoundOf(t *testing.T, dir, base, id string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, dir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	number, err := held.BeginRound(t.Context(), base, testVersion, moduleVersions())
	require.NoError(t, err)
	require.NoError(t, held.SetRoundItem(t.Context(), ledger.RoundItem{Base: base, Round: number, Item: "21", Attempt: 1, Run: id, State: ledger.ItemRunning}))
}

func TestRoundClose_AnOpenItemRunThatIsNoChildOfTheRoundRunIsCancelledByItsRunId(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, waitFlow)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testItem)
	waitOn(t, ownerAsks(t, harness))
	beginRoundOf(t, harness.opts.StateDir, testRoundBase, "item-12-r1")
	require.Equal(t, runRunning, stateOfRun(t, client, "item-12-r1"))

	_, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)

	status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
	assert.Equal(t, "closed", status)
	assert.Equal(t, string(runCancelled), state)
	assert.Equal(t, runCancelled, stateOfRun(t, client, "item-12-r1"), "the close stops a joined run, so no agent of the round keeps working")

	harness.tick(t)
	receive(t, done)
}

func TestRoundClose_AQueuedItemRunIsCancelledAndTheItemIsWrittenCancelled(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)
	files := debounceFiles(t, "queued")

	startFile(engine, testItem, testProject, files[0], RunDebounce(time.Minute))
	soon(t, func() bool { return debouncedRunIs(t, client, dbos.WorkflowStatusDelayed, "item-12-r1", files[0]) }, "the start holds its window")
	beginRoundOf(t, harness.opts.StateDir, testRoundBase, "item-12-r1")
	require.Equal(t, runQueued, stateOfRun(t, client, "item-12-r1"))

	_, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)

	status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
	assert.Equal(t, "closed", status)
	assert.Equal(t, string(runCancelled), state, "the item of a queued run is never written queued")
	assert.Equal(t, runCancelled, stateOfRun(t, client, "item-12-r1"))
}

func TestRoundClose_AnOpenItemRunOfAnotherBuildIsRefusedAndTheRoundStaysOpen(t *testing.T) {
	t.Parallel()

	harness, _, other := strandedHarness(t)
	same := harness.client(t, testVersion)
	beginRoundOf(t, harness.opts.StateDir, testRoundBase, testRun)

	_, err := other.CloseRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "stop the runs of round 1 of base "+testRoundBase)

	status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
	assert.Equal(t, "open", status)
	assert.Equal(t, "running", state)
	assert.Equal(t, runRunning, stateOfRun(t, same, testRun), "the refused close leaves the run running")

	require.NoError(t, same.Cancel(testItem))
	harness.tick(t)
}

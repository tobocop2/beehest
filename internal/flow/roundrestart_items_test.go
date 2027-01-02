package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
)

const joinedItemRun = "item-21-r1"

// joinedItemFlow spawns item 21 in the round item run, where it waits for the owner, and asks for pass 1, which adopts the open run of item 21 from the ledger and gathers it.
const joinedItemFlow = `def worker(item):
    wait(name = "ask", question = "What now?")

def main(item):
    p = round_pass()
    if p.number == 0:
        spawn(items = ["21"], entry = "worker", name = "fan")
        next_pass()
        return None
    gather(p.runs, name = "fan", failure = "return")
`

// openJoinedItem opens pass 1 of a round whose item 21 waits as a run that no run of the round started as its child, and returns the harness and the engine.
func openJoinedItem(t *testing.T) (*harness, *Engine) {
	t.Helper()

	h := roundOfNoRepository(t)
	engine := openPassOne(t, h, writeFlow(t, joinedItemFlow))
	client := h.client(t, testVersion)

	require.True(t, waitUntil(func() bool { return stateOfRun(t, client, joinedItemRun) == runRunning }), "item 21 waits for the owner")
	require.Equal(t, runRunning, stateOfRun(t, client, passID(testRoundBase, 1, 1)))

	return h, engine
}

// itemStateInLedger reads the state of item 21 in the ledger of the round.
func itemStateInLedger(t *testing.T, h *harness) string {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, h.opts.StateDir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	var state string

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT state FROM round_items WHERE base = ? AND item = '21'`, testRoundBase).Scan(&state))

	return state
}

func TestRoundRestart_AJoinedItemRunOfTheOldBuildIsCanceledAndItsRowEnds(t *testing.T) {
	t.Parallel()

	h, engine := openJoinedItem(t)
	require.NoError(t, engine.Shutdown(t.Context()), "the stop of the old build leaves its runs open, as a SIGTERM does")

	client := h.client(t, otherVersion)
	require.Equal(t, runRunning, stateOfRun(t, client, joinedItemRun), "the joined run of the old build is stranded open")
	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))

	assert.Equal(t, runCancelled, stateOfRun(t, client, passID(testRoundBase, 1, 1)))
	assert.Equal(t, runCancelled, stateOfRun(t, client, joinedItemRun), "the item run that the pass adopted is no child of the pass, so only its own cancel stops it")
	assert.Equal(t, string(ledger.ItemCancelled), itemStateInLedger(t, h), "the next pass sees no open run of the item and starts a new attempt")
}

func TestRoundRestart_AJoinedItemRunOfThisBuildStaysOpen(t *testing.T) {
	t.Parallel()

	h, engine := openJoinedItem(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	_, err := sqlOf(t, h).ExecContext(t.Context(), `UPDATE workflow_status SET application_version = ? WHERE workflow_uuid = ?`, applicationVersion(otherVersion), joinedItemRun)
	require.NoError(t, err)

	client := h.client(t, otherVersion)
	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))

	assert.Equal(t, runCancelled, stateOfRun(t, client, passID(testRoundBase, 1, 1)), "the pass of the old build is stopped")
	assert.Equal(t, runRunning, stateOfRun(t, client, joinedItemRun), "the item run of this build is left to run")
	assert.Equal(t, string(ledger.ItemRunning), itemStateInLedger(t, h))
}

// ledgerExec runs one statement on the ledger of the round, as a fault that the ledger refuses a write.
func ledgerExec(t *testing.T, h *harness, statement string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, h.opts.StateDir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	_, err = held.DB().ExecContext(t.Context(), statement)
	require.NoError(t, err)
}

func TestRoundRestart_ALedgerThatRefusesToEndThePassesFailsTheRestartAndStopsNoItemRun(t *testing.T) {
	t.Parallel()

	h, engine := openJoinedItem(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	ledgerExec(t, h, "CREATE TRIGGER refuse_end_passes BEFORE UPDATE ON passes BEGIN SELECT RAISE(ABORT, 'the ledger refused the write'); END")

	client := h.client(t, otherVersion)
	err := client.RestartRound(t.Context(), testRoundBase)

	require.ErrorContains(t, err, "end the running passes of round 1 of base "+testRoundBase)
	assert.Equal(t, runRunning, stateOfRun(t, client, joinedItemRun), "the item run is not stopped when the pass rows stay open")
	assert.Equal(t, string(ledger.ItemRunning), itemStateInLedger(t, h))
}

func TestRoundRestart_ASecondRestartEndsTheItemRunThatAFailedRestartLeft(t *testing.T) {
	t.Parallel()

	h, engine := openJoinedItem(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	ledgerExec(t, h, "CREATE TRIGGER refuse_end_passes BEFORE UPDATE ON passes BEGIN SELECT RAISE(ABORT, 'the ledger refused the write'); END")

	client := h.client(t, otherVersion)
	require.Error(t, client.RestartRound(t.Context(), testRoundBase), "the first restart cancels the pass and fails at its rows")
	require.Equal(t, runCancelled, stateOfRun(t, client, passID(testRoundBase, 1, 1)))
	require.Equal(t, runRunning, stateOfRun(t, client, joinedItemRun))

	ledgerExec(t, h, "DROP TRIGGER refuse_end_passes")
	require.NoError(t, client.RestartRound(t.Context(), testRoundBase), "the round run is canceled already, and the second restart still settles the item runs")

	assert.Equal(t, runCancelled, stateOfRun(t, client, joinedItemRun))
	assert.Equal(t, string(ledger.ItemCancelled), itemStateInLedger(t, h))
}

func TestRoundRestart_ARowOfAnItemRunThatEndedKeepsItsState(t *testing.T) {
	t.Parallel()

	h, engine := openJoinedItem(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	_, err := sqlOf(t, h).ExecContext(t.Context(), `UPDATE workflow_status SET status = ? WHERE workflow_uuid = ?`, string(dbos.WorkflowStatusSuccess), joinedItemRun)
	require.NoError(t, err)

	client := h.client(t, otherVersion)
	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))

	assert.Equal(t, runDone, stateOfRun(t, client, joinedItemRun))
	assert.Equal(t, string(ledger.ItemRunning), itemStateInLedger(t, h), "a restart settles the rows of the open runs only")
}

package flow

import (
	"fmt"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chainOfThreeFlow runs a round whose round item run and its pass 1 each ask for the next pass, and whose pass 2 ends the chain.
const chainOfThreeFlow = `def main(item):
    if round_pass().number < 2:
        next_pass()
`

// nextAtOnceFlow asks for the next pass before it reads the pass, so the call of next_pass is the first to open the round.
const nextAtOnceFlow = `def main(item):
    next_pass()
`

// refuseNextPassRecord makes the store refuse the record of the step next_pass#1 of the run, as the crash between the write of the row and the record of the step does.
func refuseNextPassRecord(t *testing.T, h *harness, run string) {
	t.Helper()

	trigger := fmt.Sprintf("CREATE TRIGGER refuse_next_pass BEFORE INSERT ON operation_outputs WHEN NEW.workflow_uuid = '%s' AND NEW.function_name = 'next_pass#1' AND NEW.error IS NULL BEGIN SELECT RAISE(ABORT, 'the store refused the record'); END", run)
	_, err := sqlOf(t, h).ExecContext(t.Context(), trigger)
	require.NoError(t, err)
}

// allowNextPassRecord removes the refusal that refuseNextPassRecord made.
func allowNextPassRecord(t *testing.T, h *harness) {
	t.Helper()

	_, err := sqlOf(t, h).ExecContext(t.Context(), "DROP TRIGGER refuse_next_pass")
	require.NoError(t, err)
}

// passRowsOf lists the pass rows of round 1 of the test base as "<number>:<state>".
func passRowsOf(t *testing.T, engine *Engine) []string {
	t.Helper()

	rows, err := engine.ledger.DB().QueryContext(t.Context(), `SELECT pass, state FROM passes WHERE base = ? AND round = 1 ORDER BY pass`, testRoundBase)
	require.NoError(t, err)

	defer func() { require.NoError(t, rows.Close()) }()

	var got []string

	for rows.Next() {
		var (
			number int
			state  string
		)

		require.NoError(t, rows.Scan(&number, &state))

		got = append(got, fmt.Sprintf("%d:%s", number, state))
	}

	require.NoError(t, rows.Err())

	return got
}

// passRunIDsOf lists the ids of the pass runs of the store, in id order.
func passRunIDsOf(t *testing.T, engine *Engine) []string {
	t.Helper()

	rows, err := engine.store().List(dbos.WithFilterWorkflowIDPrefix(passPrefix), dbos.WithFilterName(itemName))
	require.NoError(t, err)

	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}

	return ids
}

func TestRoundPass_AReplayOfNextPassInARunThatIsNoPassQueuesTheSamePass(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	refuseNextPassRecord(t, h, testRoundRun)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.Error(t, err, "the refused record fails the first run")
	require.Equal(t, []string{"1:running"}, passRowsOf(t, engine), "the row of pass 1 was written before the store refused the record")

	allowNextPassRecord(t, h)

	_, err = resultOfHandle(t, engine.ctx, resumeRunOf(t, engine, client, testRound))
	require.NoError(t, err, "the resume runs the step next_pass again")
	pollRunState(t, client, passID(testRoundBase, 1, 1), runDone)

	assert.Equal(t, []string{"1:done"}, passRowsOf(t, engine), "the replay wrote pass 1 again and queued no pass 2")
	assert.Equal(t, []string{passID(testRoundBase, 1, 1)}, passRunIDsOf(t, engine))
	assert.Contains(t, stepNamesOf(t, engine, testRoundRun), "next_pass#1"+numberSuffix, "the slot of the pass is a recorded step of its own")
}

func TestRoundPass_AReplayOfNextPassInAPassRunQueuesTheSamePass(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	first := passID(testRoundBase, 1, 1)
	refuseNextPassRecord(t, h, first)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, chainOfThreeFlow), modeOff())
	require.NoError(t, err)
	pollRunState(t, client, first, runFailed)
	require.Equal(t, []string{"1:running", "2:running"}, passRowsOf(t, engine), "the row of pass 2 was written before the store refused the record")

	allowNextPassRecord(t, h)

	require.NoError(t, client.reopen(first), "DBOS ignores a resume of a failed run, so the run is rewound")
	pollRunState(t, client, passID(testRoundBase, 1, 2), runDone)

	assert.Equal(t, []string{"1:done", "2:done"}, passRowsOf(t, engine), "the replay wrote pass 2 again and queued no pass 3")
	assert.Equal(t, []string{first, passID(testRoundBase, 1, 2)}, passRunIDsOf(t, engine))
}

func TestRoundPass_ARefusedRecordOfTheSlotStepFailsTheRunAndWritesNoRow(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)

	trigger := "CREATE TRIGGER refuse_slot BEFORE INSERT ON operation_outputs WHEN NEW.function_name = 'next_pass#1" + numberSuffix + "' AND NEW.error IS NULL BEGIN SELECT RAISE(ABORT, 'the store refused the record'); END"
	_, err := sqlOf(t, h).ExecContext(t.Context(), trigger)
	require.NoError(t, err)

	_, err = engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.Error(t, err)
	assert.Empty(t, passRowsOf(t, engine), "the row is written after the slot is recorded")
}

func TestRoundPass_ALedgerThatRefusesToOpenTheRoundFailsTheRunAndWritesNoRow(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	ledgerExec(t, h, "CREATE TRIGGER refuse_round BEFORE INSERT ON rounds BEGIN SELECT RAISE(ABORT, 'the ledger refused the write'); END")

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, nextAtOnceFlow), modeOff())

	require.ErrorContains(t, err, "open a round of base "+testRoundBase)
	assert.Empty(t, passRowsOf(t, engine), "no pass row is written when the round does not open")
}

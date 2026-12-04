package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

func TestRunPass_AStartOfAPassIdThatAnotherWorkflowHoldsFailsTheWalkOfThePass(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engineWith(t, func(e *Engine) { dbos.RegisterWorkflow(e.ctx, takenPass, dbos.WithWorkflowName("taken-pass")) })

	in, err := pinnedInput(moduleChecker(t), testRound, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
	require.NoError(t, err)

	taken := passID(testRoundBase, 1, 1)
	handle, err := dbos.RunWorkflow(engine.ctx, takenPass, in, dbos.WithWorkflowID(taken))
	require.NoError(t, err)
	_, err = handle.GetResult()
	require.NoError(t, err)

	err = engine.runPass(in, 1)

	require.ErrorContains(t, err, "start pass "+taken)
}

func TestRunPass_ARoundThatTheLedgerCannotOpenFailsTheWalkOfThePass(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	_, err := engine.ledger.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE INSERT ON rounds BEGIN SELECT RAISE(ABORT, 'no round'); END`)
	require.NoError(t, err)

	err = engine.runPass(ItemInput{Item: testRound}, 1)

	require.ErrorContains(t, err, "no round")
}

func TestRunPass_APassRowThatTheLedgerCannotWriteFailsTheWalkOfThePass(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	_, err := engine.ledger.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE INSERT ON passes BEGIN SELECT RAISE(ABORT, 'no pass row'); END`)
	require.NoError(t, err)

	err = engine.runPass(ItemInput{Item: testRound}, 1)

	require.ErrorContains(t, err, "no pass row")
}

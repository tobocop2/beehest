package flow

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

// roundChainFlow runs a round of three runs: the round item run asks for pass 1, and pass 1 asks for pass 2 with the state that it read and changed.
const roundChainFlow = `def main(item):
    p = round_pass()
    if p.number < 2:
        next_pass(held = "h%d" % p.number, seen = p.seen + 1, acked = 3, posted = p.posted + ["row%d" % p.number])
`

// oneHopFlow runs a round whose round item run asks for one pass, which ends the chain.
const oneHopFlow = `def main(item):
    if round_pass().number == 0:
        next_pass()
`

// waitingHopFlow runs a round whose round item run asks for pass 1, and pass 1 waits for the owner.
const waitingHopFlow = `def main(item):
    if round_pass().number == 0:
        next_pass()
        return None
    wait(name = "ask", question = "What now?")
`

// adoptFlow spawns a child in the round item run and leaves it open, and its pass 1 gathers that child from the round record.
const adoptFlow = `def worker(item):
    command(name = "w", run = ["w"])

def main(item):
    p = round_pass()
    if p.number == 0:
        spawn(items = ["21"], entry = "worker", name = "fan")
        next_pass()
        return None
    gather(p.runs, name = "fan")
`

func passRow(t *testing.T, engine *Engine, round, number int) ledger.Pass {
	t.Helper()

	pass, err := engine.ledger.PassOf(t.Context(), testRoundBase, round, number)
	require.NoError(t, err)

	return pass
}

func TestRoundPass_APassIdNamesTheBaseTheRoundAndThePass(t *testing.T) {
	t.Parallel()

	id := passID(testRoundBase, 2, 7)
	assert.Equal(t, "round-integration/s1-r2-p7", id)
	assert.Regexp(t, runIDForm, id, "beehest cancel --run takes a pass id")

	round, number, isPass := passOfRun(id)
	assert.True(t, isPass)
	assert.Equal(t, []int{2, 7}, []int{round, number})

	_, _, isPass = passOfRun("item-round/integration/s1-r2")
	assert.False(t, isPass, "the run of the round item is no pass")

	for _, id := range []string{"round-integration/s1-r99999999999999999999-p1", "round-integration/s1-r1-p99999999999999999999"} {
		_, _, isPass = passOfRun(id)
		assert.False(t, isPass, "a number too large for an int is no pass: %s", id)
	}
}

func TestRoundPass_EachPassRunsUnderItsFixedIdAndReadsTheStateThatThePassBeforeItCarried(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, roundChainFlow), modeOff())
	require.NoError(t, err)

	pollRunState(t, client, passID(testRoundBase, 1, 2), runDone)
	assert.Equal(t, runDone, stateOfRun(t, client, passID(testRoundBase, 1, 1)))
	assert.Equal(t, RunState("absent"), stateOfRun(t, client, passID(testRoundBase, 1, 3)), "pass 2 asks for no pass")

	first := passRow(t, engine, 1, 1)
	assert.Equal(t, ledger.Pass{Base: testRoundBase, Round: 1, Number: 1, Run: passID(testRoundBase, 1, 1), State: ledger.PassState(runDone), Carried: ledger.Carried{Held: "h0", Seen: 1, Acked: 3, Posted: []string{"row0"}}}, first)

	second := passRow(t, engine, 1, 2)
	assert.Equal(t, ledger.Carried{Held: "h1", Seen: 2, Acked: 3, Posted: []string{"row0", "row1"}}, second.Carried, "pass 1 read the state of its row and carried it on")
	assert.Equal(t, ledger.PassState(runDone), second.State)

	var last int

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT last_pass FROM rounds WHERE base = ? AND round = 1`, testRoundBase).Scan(&last))
	assert.Equal(t, 2, last)
}

func TestRoundPass_ASecondStartOfAPassIdStartsNoSecondRun(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.NoError(t, err)

	first := passID(testRoundBase, 1, 1)
	pollRunState(t, client, first, runDone)

	in, err := pinnedInput(moduleChecker(t), testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.NoError(t, err)
	require.NoError(t, engine.chainPass(t.Context(), in, 0, 0, first), "the replay of the end step of the round item run")

	rows, err := engine.store().List(dbos.WithFilterWorkflowIDPrefix(passPrefix), dbos.WithFilterName(itemName))
	require.NoError(t, err)
	require.Len(t, rows, 1, "DBOS keeps one run for one pass id, and the pass is an item run")
	assert.Equal(t, dbos.WorkflowStatusSuccess, rows[0].Status, "the second start joined the run that ended")
}

// takenPass is a workflow of another name that holds a pass id.
func takenPass(_ dbos.Context, _ ItemInput) (ItemResult, error) { return ItemResult{}, nil }

func TestRoundPass_AStartOfAPassIdThatAnotherWorkflowHoldsFailsTheEndOfTheRun(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engineWith(t, func(e *Engine) { dbos.RegisterWorkflow(e.ctx, takenPass, dbos.WithWorkflowName("taken-pass")) })

	in, err := pinnedInput(moduleChecker(t), testRound, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
	require.NoError(t, err)

	taken := passID(testRoundBase, 1, 1)
	handle, err := dbos.RunWorkflow(engine.ctx, takenPass, in, dbos.WithWorkflowID(taken))
	require.NoError(t, err)
	_, err = handle.GetResult()
	require.NoError(t, err)

	_, err = engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.ErrorContains(t, err, "end the pass of "+testRound)
	require.ErrorContains(t, err, "start pass "+taken)
}

func TestRoundPass_AFailedMarkOfThePassDoneFailsThePass(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.ledger.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE UPDATE ON passes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	_, err = engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.NoError(t, err, "the round item run is no pass and marks none")

	pollRunState(t, client, passID(testRoundBase, 1, 1), runFailed)
}

func TestRoundPass_APassWithNoRowInTheLedgerIsRefusedByName(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	_, err := engine.readPass(t.Context(), testRoundBase, passID(testRoundBase, 1, 5))
	require.ErrorIs(t, err, ledger.ErrNoPass)
	require.ErrorContains(t, err, "pass 5 of round 1 of base "+testRoundBase)
}

func TestRoundPass_ThePassAfterTheRoundItemRunGathersTheChildThatTheRunSpawnedFromTheRoundRecord(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, adoptFlow), modeOff())
	require.NoError(t, err)

	pass := passID(testRoundBase, 1, 1)
	pollRunState(t, client, pass, runDone)

	assert.Contains(t, stepNamesOf(t, engine, pass), "gather:fan#1", "the gather of pass 1 waited for the child of the round item run")
	assert.Equal(t, []string{"w"}, h.commands.ran(), "the child ran once")
}

func TestRoundPass_TheBuiltinsRefuseAnItemThatIsNoRoundAndASecondNextPass(t *testing.T) {
	t.Parallel()

	for name, flow := range map[string]struct{ text, refusal string }{
		"round_pass in an item": {"def main(item):\n    round_pass()\n", "round_pass runs in a round item, and 12 is none"},
		"next_pass in an item":  {"def main(item):\n    next_pass()\n", "next_pass runs in a round item, and 12 is none"},
		"bad keyword":           {"def main(item):\n    round_pass(nope = 1)\n", "nope"},
		"posted of numbers":     {"def main(item):\n    next_pass(posted = [1])\n", "posted must hold strings only"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			item := testItem
			if name == "posted of numbers" {
				item = testRound
			}

			_, err := roundOfNoRepository(t).engine(t).RunFile(item, testProject, writeFlow(t, flow.text), modeOff())
			require.ErrorContains(t, err, flow.refusal)
		})
	}

	_, err := roundOfNoRepository(t).engine(t).RunFile(testRound, testProject, writeFlow(t, "def main(item):\n    next_pass()\n    next_pass()\n"), modeOff())
	require.ErrorIs(t, err, errSecondNextPass)
	require.ErrorContains(t, err, "this run asked for "+passID(testRoundBase, 1, 1)+" already")
}

func TestRoundPass_AFailedLedgerReadFailsTheStepAndNamesIt(t *testing.T) {
	t.Parallel()

	for name, table := range map[string]string{"round_pass": "round_items", "next_pass": "passes"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			engine := roundOfNoRepository(t).engine(t)
			_, err := engine.ledger.DB().ExecContext(t.Context(), `DROP TABLE `+table)
			require.NoError(t, err)

			_, err = engine.RunFile(testRound, testProject, writeFlow(t, "def main(item):\n    "+name+"()\n"), modeOff())
			require.ErrorContains(t, err, "base "+testRoundBase+" in the ledger")
		})
	}
}

func TestRoundPass_ALaterRunOfTheRoundItemWhoseLastPassCannotBeReadFailsAndNamesThePass(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)
	_, err := engine.ledger.BeginRound(t.Context(), testRoundBase, "v1", "core1")
	require.NoError(t, err)
	_, err = engine.ledger.DB().ExecContext(t.Context(), `UPDATE rounds SET last_pass = 3 WHERE base = ?`, testRoundBase)
	require.NoError(t, err)

	_, err = engine.RunFile(testRound, testProject, writeFlow(t, "def main(item):\n    round_pass()\n"), modeOff())
	require.ErrorIs(t, err, ledger.ErrNoPass)
	require.ErrorContains(t, err, "pass 3 of round 1 of base "+testRoundBase)
}

func TestRoundPass_AFailedOpenOfTheRoundFailsTheStepAndNamesTheBase(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)
	_, err := engine.ledger.DB().ExecContext(t.Context(), `DROP TABLE rounds`)
	require.NoError(t, err)

	_, err = engine.RunFile(testRound, testProject, writeFlow(t, "def main(item):\n    round_pass()\n"), modeOff())
	require.ErrorContains(t, err, "open a round of base "+testRoundBase+" in the ledger")
}

func TestRoundClose_ACancelledOpenPassIsMarkedCancelledBeforeTheArchive(t *testing.T) {
	t.Parallel()

	for name, refuse := range map[string]bool{"marked": false, "refused mark": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := newHarness(t)
			client := harness.client(t, testVersion)
			beginRound(t, harness.opts.StateDir, testRoundBase)

			held, err := ledger.Open(t.Context(), harness.opts.StateDir)
			require.NoError(t, err)

			t.Cleanup(func() { require.NoError(t, held.Close()) })

			open := ledger.Pass{Base: testRoundBase, Round: 1, Number: 2, Run: passID(testRoundBase, 1, 2), State: ledger.PassState(runRunning)}
			require.NoError(t, held.SetPass(t.Context(), ledger.Pass{Base: testRoundBase, Round: 1, Number: 1, Run: passID(testRoundBase, 1, 1), State: ledger.PassState(runDone)}))
			require.NoError(t, held.SetPass(t.Context(), open))

			if refuse {
				_, err = held.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE UPDATE ON passes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
				require.NoError(t, err)

				_, err = client.CloseRound(t.Context(), testRoundBase)
				require.ErrorContains(t, err, "end the running passes of round 1 of base "+testRoundBase)

				status, _ := roundRow(t, harness.opts.StateDir, testRoundBase)
				assert.Equal(t, "open", status, "the round is not archived before its open pass is marked")

				return
			}

			_, err = client.CloseRound(t.Context(), testRoundBase)
			require.NoError(t, err)

			got, err := held.PassOf(t.Context(), testRoundBase, 1, 2)
			require.NoError(t, err)
			assert.Equal(t, ledger.PassState(runCancelled), got.State)

			done, err := held.PassOf(t.Context(), testRoundBase, 1, 1)
			require.NoError(t, err)
			assert.Equal(t, ledger.PassState(runDone), done.State, "a pass that ended keeps its state")

			status, _ := roundRow(t, harness.opts.StateDir, testRoundBase)
			assert.Equal(t, "closed", status)
		})
	}
}

func TestDryRun_ARoundThatReadsItsPassAndAsksForTheNextPassShowsBothStepsAndEndsClean(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	file := dryFile(t, "def main(item):\n    p = round_pass(name = \"read\")\n    next_pass(seen = p.seen + 1, name = \"chain\")\n")

	require.NoError(t, DryRun(t.Context(), flowModules(), file, testRound, map[string]string{}, &out), out.String())
	assert.Contains(t, out.String(), "round_pass:read#1")
	assert.Contains(t, out.String(), "next_pass:chain#1")
	assert.NotContains(t, out.String(), "FAILED")
}

func TestRoundPass_TheEngineOfADryRunRecordsTheNextPassAndStartsNoRunOfIt(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engineWith(t, func(e *Engine) { e.walksOneRun = true })

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.NoError(t, err)

	rows, err := engine.store().List(dbos.WithFilterWorkflowIDPrefix(passPrefix))
	require.NoError(t, err)
	assert.Empty(t, rows, "the end step returned before any start, so no pass run exists")
	assert.Equal(t, ledger.PassState(runRunning), passRow(t, engine, 1, 1).State, "next_pass recorded the pass")
}

func TestDryRun_TheRoundPassesExampleWalksTheRunOfTheRoundItemAndEndsClean(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	file := filepath.Join("..", "..", "examples", "round-passes", "workflow.star")

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "round/main", map[string]string{}, &out), out.String())
	assert.Contains(t, out.String(), "round_pass:read#1")
	assert.Contains(t, out.String(), "next_pass:next#1")
	assert.NotContains(t, out.String(), "gather:open#1", "the run of the round item finds no open run")
}

func TestRoundPass_TheSweepReadsACancelledPassAsCancelledAndANewerRunOfTheRoundItemSupersedesIt(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
	require.NoError(t, err, "the run of the round item ends first")

	pass := passID(testRoundBase, 1, 1)
	h.flowIs(t, waitFlow)
	startUnder(t, h, engine, testRound, pass)
	pollRunState(t, client, pass, runRunning)
	require.NoError(t, client.CancelRun(pass))
	pollRunState(t, client, pass, runCancelled)

	state, err := engine.markerState(pass, testRound)
	require.NoError(t, err)
	assert.Equal(t, markerRun{canceled: true}, state, "the run of the round item started before the pass, so it is no newer run")

	startUnder(t, h, engine, testRound, runID(testRound, 2))

	state, err = engine.markerState(pass, testRound)
	require.NoError(t, err)
	assert.True(t, state.superseded, "a run of the round item that started after the pass supersedes it, so the give-back cannot stop the newer run")
}

func TestRoundClose_AnOpenPassIsTheRunOfTheRoundThatTheCloseCancels(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, waitingHopFlow), modeOff())
	require.NoError(t, err, "the run of the round item asks for pass 1 and ends")

	pass := passID(testRoundBase, 1, 1)
	pollRunState(t, client, pass, runRunning)

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, runCancelled, stateOfRun(t, client, pass), "the close cancels the pass, not only the newest attempt of the round item")
	assert.Equal(t, ledger.PassState(runCancelled), passRow(t, engine, 1, 1).State)
}

func TestRoundClose_AFailedReadOfThePassesFailsTheCloseAndKeepsTheRoundOpen(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, "def main(item):\n    round_pass()\n"), modeOff())
	require.NoError(t, err, "the read of the pass opens round 1")

	client.flow = (&forkFault{failList: 2}).over(client.flow)

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, "list the passes of "+testRound)

	open, err := engine.ledger.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, open, "a close that cannot read the passes closes nothing")
}

func TestRoundClose_AnOpenRunOfAnotherBuildIsRefusedAndTheRoundStaysOpen(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := openRoundRun(t, h)
	require.NoError(t, engine.Shutdown(), "the stop of the engine leaves its runs open, as a SIGTERM does")

	client := h.client(t, otherVersion)

	_, err := client.CloseRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, testRoundRun)

	number, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number, "round restart stops a run of another build; close does not")
}

func TestRoundClose_ARunOfTheRoundThatACancelStoppedClosesWithNothingMoreToStop(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	openRoundRun(t, h)
	client := h.client(t, testVersion)

	require.NoError(t, client.Cancel(testRound))
	pollRunState(t, client, testChildRun, runCancelled)

	number, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number)
}

// spawnThenReadFlow spawns a child of the round, then reads the pass, whose open runs hold that child already.
const spawnThenReadFlow = `def worker(item):
    command(name = "w", run = ["w"])

def main(item):
    spawn(items = ["21"], entry = "worker", name = "fan")
    p = round_pass(name = "read")
    gather(p.runs, name = "fan")
`

func TestRoundPass_AReadOfThePassAfterASpawnTakesTheSpawnedChildOnceAndGathersIt(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)

	result, err := engine.RunFile(testRound, testProject, writeFlow(t, spawnThenReadFlow), modeOff())
	require.NoError(t, err, "the open runs of the round hold the child that this run spawned, and gather takes it as a run of this run")
	assert.Empty(t, result.NextPass)
	assert.Equal(t, []string{"w"}, h.commands.ran(), "the child ran once")
}

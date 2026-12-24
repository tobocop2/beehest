package flow

import (
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// endRound ends the open pass, as another engine does that closes the round.
func endRound(t *testing.T, w waitingPass) {
	t.Helper()

	_, err := w.client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
}

func TestOpenRun_AnItemWithRoundsReturnsItsOpenPass(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)

	open, err := w.client.OpenRun(testRound)

	require.NoError(t, err)
	assert.Equal(t, OpenRun{Open: true, Run: w.pass, File: open.File, Sandbox: open.Sandbox, Pass: true}, open, "the read names the open pass and not the attempt of the round")
	assert.NotEmpty(t, open.File)
}

func TestOpenRun_AnItemWithNoRunAndAPlainOpenRunAreNoPass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.client(t, testVersion)

	none, err := client.OpenRun(testItem)
	require.NoError(t, err)
	assert.Equal(t, OpenRun{}, none)

	noneRound, err := client.OpenRun(testRound)
	require.NoError(t, err)
	assert.Equal(t, OpenRun{}, noneRound, "an item with rounds and no run has no open run")

	interrupted(t, h, askingFlow(t))

	open, err := client.OpenRun(testItem)
	require.NoError(t, err)
	assert.True(t, open.Open)
	assert.False(t, open.Pass, "the run of a plain item is no pass")
}

func TestRunContinues_ARoundThatEndsBetweenTheReadAndTheStartStartsNoSecondAttempt(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)

	open, err := w.client.OpenRun(testRound)
	require.NoError(t, err)

	attempts := len(rowsOf(t, w.client, testRound))

	endRound(t, w)

	_, err = w.engine.RunFile(testRound, testProject, file, RunContinues(open.Run), modeOff(), RunOnOpen(workflow.OnOpenReplace))

	require.Len(t, rowsOf(t, w.client, testRound), attempts, "no second attempt starts")
	require.ErrorContains(t, err, w.pass, "the start gives the end of the pass it names")
}

func TestRunContinues_ANamedRunThatEndsBeforeTheMoveGivesItsEnd(t *testing.T) {
	t.Parallel()

	t.Run("plain item", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		ranToTheEnd(joinFlow, false)(t, h)
		other := h.client(t, otherVersion)

		err := other.moveInStart(t.Context(), attemptPlan{Join: testRun, Move: true}, ItemInput{Item: testItem, Project: testProject, Continues: testRun})

		require.NoError(t, err, "the run that the start names has ended, so nothing moves and the join gives its end")
	})

	for _, onOpen := range []workflow.OnOpen{"", workflow.OnOpenReplace} {
		t.Run("a newer open run of the item is not the run that the start names, on open "+string(onOpen), func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, waitFlow)
			engine := h.engine(t)
			client := h.client(t, testVersion)

			done := runInBackground(engine, testItem)
			waitOn(t, ownerAsks(t, h))
			startUnder(t, h, engine, testItem, "item-12-r2")
			pollRunState(t, client, "item-12-r2", runRunning)
			require.NoError(t, client.CancelRun(testRun))

			other := h.client(t, otherVersion)
			err := other.moveInStart(t.Context(), attemptPlan{Join: testRun, Move: true}, ItemInput{Item: testItem, Project: testProject, Continues: testRun, OnOpen: onOpen})

			require.NoError(t, err, "the named run is over, so the newer run on another build is neither moved nor refused")
			assert.Equal(t, runRunning, stateOfRun(t, client, "item-12-r2"), "the newer run stays open")

			require.NoError(t, client.CancelRun("item-12-r2"))
			h.tick(t)
			receive(t, done)
		})
	}

	t.Run("item with rounds", func(t *testing.T) {
		t.Parallel()

		w := openWaitingPass(t)
		endRound(t, w)

		other := w.h.client(t, otherVersion)

		err := other.moveInStart(t.Context(), attemptPlan{Join: w.pass, Move: true}, ItemInput{Item: testRound, Project: testProject, Continues: w.pass})

		require.NoError(t, err, "the pass that the start names has ended")
	})
}

func TestRunContinues_AStartThatNamesAnOpenPassOfAStoppedBuildIsRefusedAndMovesNothing(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)

	before, err := w.client.runWithID(w.pass)
	require.NoError(t, err)

	_, client := w.strandPass(t)

	for _, onOpen := range []workflow.OnOpen{"", workflow.OnOpenReplace} {
		in, err := pinnedInput(w.engine.checker, testRound, testProject, file, modeOff(), RunContinues(w.pass), RunOnOpen(onOpen))
		require.NoError(t, err)

		_, err = client.planAndHandle(t.Context(), in)

		require.ErrorIs(t, err, errStranded, "on open %q", onOpen)
		require.ErrorContains(t, err, "beehest round restart "+testRoundBase)
	}

	stored, err := client.runWithID(w.pass)
	require.NoError(t, err)
	assert.Equal(t, before.Status.ApplicationVersion, stored.Status.ApplicationVersion, "the pass stays on the build that started it")
}

func TestRunContinues_AStartThatNamesAnOpenRunIsRefusedWhenTheLiveEngineIsAnotherBuild(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)
	before, err := w.client.runWithID(w.pass)
	require.NoError(t, err)

	other := w.h.client(t, otherVersion)

	_, err = other.JoinRun(t.Context(), testRound, testProject, file, RunContinues(w.pass), modeOff())

	require.ErrorIs(t, err, errOtherBuild, "the engine that serves the pass runs %s", testVersion)

	stored, err := w.client.runWithID(w.pass)
	require.NoError(t, err)
	assert.Equal(t, before.Status.ApplicationVersion, stored.Status.ApplicationVersion, "nothing moved")
	assert.Len(t, rowsOf(t, w.client, testRound), 1, "nothing joined and no attempt started")
}

func TestRunContinues_AStartThatNamesAnEndedPassOfAnotherBuildGivesItsEnd(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)
	endRound(t, w)

	_, client := w.strandPass(t)
	attempts := len(rowsOf(t, w.client, testRound))

	_, err := client.JoinRun(t.Context(), testRound, testProject, file, RunContinues(w.pass), modeOff())

	require.Len(t, rowsOf(t, w.client, testRound), attempts, "no attempt starts")
	require.Error(t, err)
	require.NotErrorIs(t, err, errStranded, "an ended pass is no open pass to refuse")
	require.NotContains(t, err.Error(), "round restart", "an ended pass needs no restart")
	require.ErrorContains(t, err, w.pass, "the start gives the end of the pass it names")
	require.ErrorContains(t, err, "cancel", "the end of the pass is its cancellation")
}

// planWindow is the time that a start has to read its plan before the test ends the run that the start names. A start that plans later sees an ended run and moves nothing, so a short window cannot fail the test.
const planWindow = 300 * time.Millisecond

// A start reaches the move through the join of the client and through the start of the engine. Each caller passes the run that the start names to the move, so a run
// that ends after the plan gives its end, and the move does not read the newest run of the item and say to run the item again.
func TestRunContinues_TheCallersOfTheMovePassTheRunThatTheStartNames(t *testing.T) {
	t.Parallel()

	for _, caller := range []string{"the join of the client", "the start of the engine"} {
		t.Run(caller, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, waitFlow)
			engine := h.engine(t)
			client := h.client(t, testVersion)

			done := runInBackground(engine, testItem)
			waitOn(t, ownerAsks(t, h))

			in, err := pinnedInput(engine.checker, testItem, testProject, writeFlow(t, updateFlow), modeOff(), RunContinues(testRun))
			require.NoError(t, err)

			ender := engine
			start := func() error {
				_, err := h.client(t, otherVersion).planHandle(t.Context(), in)

				return err
			}

			if caller == "the start of the engine" {
				require.NoError(t, engine.Shutdown(t.Context()))
				receive(t, done)

				h.opts.Version = otherVersion
				ender = h.engine(t)
				start = func() error {
					_, err := ender.handleFor(in)

					return err
				}
			}

			// The start plans while the named run is open. It waits for probe.lock before the move, and the named run ends meanwhile.
			probe, err := holdProbe(client.dir)
			require.NoError(t, err)

			started := make(chan error, 1)

			go func() { started <- start() }()

			time.Sleep(planWindow)
			require.NoError(t, dbos.CancelWorkflow(ender.ctx, testRun))
			require.NoError(t, probe.Unlock())

			require.NoError(t, receive(t, started), "the named run is over, so the move reads it and gives its end, not a request to run the item again")
		})
	}
}

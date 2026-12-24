package flow

import (
	"testing"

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

	require.ErrorContains(t, err, w.pass, "the start gives the end of the pass it names")
	assert.Len(t, rowsOf(t, w.client, testRound), attempts, "no second attempt starts")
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

	t.Run("a newer open run of the item is not the run that the start names", func(t *testing.T) {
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
		err := other.moveInStart(t.Context(), attemptPlan{Join: testRun, Move: true}, ItemInput{Item: testItem, Project: testProject, Continues: testRun})

		require.NoError(t, err, "the named run is over, so the newer run on another build is neither moved nor refused")
		assert.Equal(t, runRunning, stateOfRun(t, client, "item-12-r2"), "the newer run stays open")

		require.NoError(t, client.CancelRun("item-12-r2"))
		h.tick(t)
		receive(t, done)
	})

	t.Run("item with rounds", func(t *testing.T) {
		t.Parallel()

		w := openWaitingPass(t)
		endRound(t, w)

		other := w.h.client(t, otherVersion)

		err := other.moveInStart(t.Context(), attemptPlan{Join: w.pass, Move: true}, ItemInput{Item: testRound, Project: testProject, Continues: w.pass})

		require.NoError(t, err, "the pass that the start names has ended")
	})
}

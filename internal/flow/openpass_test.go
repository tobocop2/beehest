package flow

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// leaveOpenPass runs the round item under the build of the harness, starts a pass of the round, ends the attempt of the item as a hand-off does, and stops the engine.
// The pass stays open. The state folder holds no engine.
func leaveOpenPass(t *testing.T, h *harness) {
	t.Helper()

	h.flowIs(t, waitFlow)

	stopCtx, stop := context.WithCancel(t.Context())
	engine, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	client := h.client(t, testVersion)
	done := runInBackground(engine, testRound)

	waitOn(t, ownerAsks(t, h))
	startUnder(t, h, engine, testRound, testPassID)
	pollRunState(t, client, testPassID, runRunning)
	require.NoError(t, client.CancelRun("item-round/integration/s1-r1"))
	h.tick(t)
	receive(t, done)
	stop()
	require.NoError(t, engine.Shutdown(t.Context()))
}

// flowFileOf is the default workflow file of the harness.
func flowFileOf(h *harness) string {
	return filepath.Join(filepath.Dir(h.opts.StateDir), defaultFlowName)
}

func TestOpenRun_TheOpenPassOfARoundIsTheOpenRunOfTheRoundItem(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	leaveOpenPass(t, h)

	open, err := h.client(t, testVersion).OpenRun(testRound)

	require.NoError(t, err)
	assert.True(t, open.Open, "the attempt of the item ended, the pass did not")
	assert.Equal(t, testPassID, open.Run)
	assert.True(t, open.Pass, "the CLI needs to know that a replace does not end this run")
}

func TestOpenRun_ARoundWhoseEveryRunEndedHasNoOpenRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, waitFlow)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testRound)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, client.CancelRun("item-round/integration/s1-r1"))
	h.tick(t)
	receive(t, done)

	open, err := client.OpenRun(testRound)

	require.NoError(t, err)
	assert.False(t, open.Open)
	assert.Empty(t, open.Run)

	none, err := client.OpenRun("round/integration/never-ran")
	require.NoError(t, err)
	assert.False(t, none.Open, "an item that never ran has no open run")
}

func TestRunContinues_AnOpenPassOfAnotherBuildIsRefusedAndNamesRoundRestart(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	leaveOpenPass(t, h)

	h.opts.Version = otherBuild
	engine := h.engine(t)

	_, err := engine.RunFile(testRound, testProject, flowFileOf(h), modeOff(), RunContinues(testPassID))

	require.ErrorIs(t, err, errStranded)
	assert.Contains(t, err.Error(), "beehest round restart")

	last, err := h.client(t, testVersion).newest(testRound)
	require.NoError(t, err)
	assert.Equal(t, h.client(t, testVersion).version, last.Status.ApplicationVersion, "the refusal comes before a move")
}

func TestRunContinues_AnOpenPassOfAnotherBuildIsRefusedOnTheEngineOfAnotherProcess(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	leaveOpenPass(t, h)

	h.opts.Version = otherBuild
	h.engine(t)

	_, err := h.client(t, otherBuild).JoinRun(t.Context(), testRound, testProject, flowFileOf(h), modeOff(), RunContinues(testPassID))

	require.ErrorIs(t, err, errStranded)
	assert.Contains(t, err.Error(), "beehest round restart")
}

func TestRunContinues_AnEngineOfAnotherBuildRefusesTheStartBeforeItMovesOrJoinsTheRun(t *testing.T) {
	t.Parallel()

	h, file := otherBuildRun(t)
	engineOpts := h.opts
	engineOpts.Version = "v3"

	engine, err := NewEngine(t.Context(), engineOpts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	client := h.client(t, otherBuild)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)

	defer cancel()

	_, err = client.JoinRun(ctx, testItem, testProject, file, modeOff(), RunContinues(testRun))

	require.ErrorIs(t, err, errOtherBuild, "the check of the engine comes first")

	last, err := client.newest(testItem)
	require.NoError(t, err)
	assert.Equal(t, h.client(t, testVersion).version, last.Status.ApplicationVersion, "the run did not move to the build of the client")
	assert.Len(t, rowsOf(t, client, testItem), 1)
}

func TestRunContinues_AStartThatReadTheOpenPassGivesItsEndWhenTheRoundEndsFirst(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	leaveOpenPass(t, h)

	client := h.client(t, testVersion)
	open, err := client.OpenRun(testRound)
	require.NoError(t, err)
	require.True(t, open.Open)

	// Another engine ends the round between the read and the start.
	require.NoError(t, client.CancelRun(open.Run))

	before := len(rowsOf(t, client, testRound))
	_, err = client.JoinRun(t.Context(), testRound, testProject, flowFileOf(h), modeOff(), RunContinues(open.Run))

	require.Error(t, err, "the pass was cancelled, and the start gives that end")
	assert.Equal(t, before, len(rowsOf(t, client, testRound)), "the start planned no new attempt")
}

func TestRunContinues_AnOpenPassOfAnotherBuildAndAnotherProjectGetsTheRoundRestartTextNotTheProjectConflict(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	leaveOpenPass(t, h)

	h.opts.Version = otherBuild
	engine := h.engine(t)

	_, err := engine.RunFile(testRound, "another-project", flowFileOf(h), modeOff(), RunContinues(testPassID))

	require.ErrorIs(t, err, errStranded)
	assert.Contains(t, err.Error(), "beehest round restart", "the build check of the pass comes before the project check")
}

func TestClientJoin_AReplaceOfARoundItemWithAnOpenPassJoinsThePassAndPlansNoAttempt(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)

	in, err := pinnedInput(w.engine.checker, testRound, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenReplace))
	require.NoError(t, err)

	handle, err := w.client.planAndHandle(t.Context(), in)

	require.NoError(t, err)
	assert.Equal(t, w.pass, handle.GetWorkflowID(), "a replace does not end the open pass of a round: the start joins it")

	newest, err := newestOf(w.client.store(), testRound)
	require.NoError(t, err)
	assert.Equal(t, 1, newest.Attempt, "no new attempt of the round item exists")
}

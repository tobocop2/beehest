package flow

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// waitingPass is a round with pass 1 open and waiting for the owner on the build testVersion.
type waitingPass struct {
	h      *harness
	engine *Engine
	client *Client
	pass   string
}

// openWaitingPass opens pass 1 of a round, and waits until it asks its question.
func openWaitingPass(t *testing.T) waitingPass {
	t.Helper()

	h := roundOfNoRepository(t)
	engine := openPassOne(t, h, writeFlow(t, updateFlow))
	client := h.client(t, testVersion)
	pass := passID(testRoundBase, 1, 1)

	require.True(t, waitUntil(func() bool {
		infos, err := client.Status()
		require.NoError(t, err)

		return slices.ContainsFunc(infos, func(info RunInfo) bool { return info.ID == pass && info.Question != "" })
	}), "pass 1 asks its question")

	return waitingPass{h: h, engine: engine, client: client, pass: pass}
}

// strandPass stops the engine that opened the pass, as a SIGTERM does, and returns an engine and a client of another build.
func (w waitingPass) strandPass(t *testing.T) (*Engine, *Client) {
	t.Helper()

	require.NoError(t, w.engine.Shutdown(t.Context()))

	w.h.opts.Version = otherVersion

	return w.h.engine(t), w.h.client(t, otherVersion)
}

// spawnOfRoundItem plans the spawn of the round item by item 7, as the step of a spawn call does.
func spawnOfRoundItem(t *testing.T, engine *Engine) ([]spawnedRun, error) {
	t.Helper()

	policy, err := workflow.OpenPolicy("")
	require.NoError(t, err)

	return engine.planSpawn(t.Context(), ItemInput{Item: "7", Project: testProject}, []string{testRound}, policy, false)
}

func TestSpawn_AnOpenPassOfTheRoundItemIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)

	_, err := spawnOfRoundItem(t, w.engine)

	require.ErrorContains(t, err, w.pass, "the refusal names the open pass")
	assert.NotContains(t, err.Error(), "round restart", "a pass of this build needs no restart")
}

func TestSpawn_AnOpenPassOfAnotherBuildIsRefusedAndNamesRoundRestart(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	updated, _ := w.strandPass(t)

	_, err := spawnOfRoundItem(t, updated)

	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, w.pass)
	assert.ErrorContains(t, err, "beehest round restart "+testRoundBase)
}

func TestSpawn_TheRoundItemWithNoPassOpenReusesItsFinishedAttempt(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, oneHopFlow), modeOff())
	require.NoError(t, err)
	pollRunState(t, h.client(t, testVersion), passID(testRoundBase, 1, 1), runDone)

	plan, err := spawnOfRoundItem(t, engine)

	require.NoError(t, err)
	require.Len(t, plan, 1)
	assert.False(t, plan[0].Start, "the finished attempt is reused and no run starts")
}

func TestQueueRead_AnOpenPassMakesTheRoundItemRunning(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)

	views, _, err := w.engine.lastRuns([]string{testRound}, "")
	require.NoError(t, err)
	assert.Equal(t, queueRunning, views[0].State, "the finished attempt of the round item is no longer its last run")

	updated, _ := w.strandPass(t)

	views, _, err = updated.lastRuns([]string{testRound}, "")
	require.NoError(t, err)
	assert.Equal(t, queueRunning, views[0].State, "a pass of another build is open too")
}

func TestQueueRead_ARoundItemThatNeverRanReadsAsNone(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	views, _, err := engine.lastRuns([]string{testRound}, "")

	require.NoError(t, err)
	assert.Equal(t, runNone, views[0].State)
}

func TestReply_AnAnswerToTheRoundItemReachesThePassThatWaits(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)

	require.NoError(t, w.client.Reply(testRound, Reply{Text: "go"}))
	pollRunState(t, w.client, w.pass, runDone)
}

func TestReply_AStrandedPassIsRefusedAsStranded(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	_, client := w.strandPass(t)

	err := client.Reply(testRound, Reply{Text: "go"})

	require.ErrorIs(t, err, errStranded)
	assert.ErrorContains(t, err, w.pass)
}

func TestReply_ToARoundItemThatNeverRanIsRefused(t *testing.T) {
	t.Parallel()

	client := roundOfNoRepository(t).client(t, testVersion)

	require.ErrorIs(t, client.Reply(testRound, Reply{Text: "go"}), errNoRun)
}

func TestSend_ToTheRoundItemReachesTheOpenPass(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)

	id, err := w.client.Send(testRound, Outgoing{Topic: "note", Key: "note-1", Value: []byte(`"hello"`)})

	require.NoError(t, err, "the message goes to the pass, which is the open run of the round")
	assert.Equal(t, "note-1", id)

	var inbox int

	require.NoError(t, sqlOf(t, w.h).QueryRowContext(t.Context(), "SELECT COUNT(*) FROM notifications WHERE destination_uuid = ? AND topic = ?", w.pass, inboxTopic).Scan(&inbox))
	assert.Equal(t, 1, inbox, "the message is in the inbox of the pass")

	require.NoError(t, sqlOf(t, w.h).QueryRowContext(t.Context(), "SELECT COUNT(*) FROM notifications WHERE destination_uuid = ?", testRoundRun).Scan(&inbox))
	assert.Zero(t, inbox, "the attempt of the round item gets no message")
}

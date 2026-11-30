package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientJoin_AClientOnTheSameBuildJoinsTheOpenPassAndStartsNoSecondAttempt(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)

	in, err := pinnedInput(w.engine.checker, testRound, testProject, file, modeOff())
	require.NoError(t, err)

	handle, err := w.client.planHandle(t.Context(), in)

	require.NoError(t, err)
	assert.Equal(t, w.pass, handle.GetWorkflowID(), "the client joins pass 1 and starts no run")

	newest, err := newestOf(w.client.store(), testRound)
	require.NoError(t, err)
	assert.Equal(t, 1, newest.Attempt, "no second attempt of the round item exists")
}

func TestClientJoin_AClientOnAnotherBuildIsRefusedWithTheRoundRestartText(t *testing.T) {
	t.Parallel()

	w := openWaitingPass(t)
	file := writeFlow(t, updateFlow)

	in, err := pinnedInput(w.engine.checker, testRound, testProject, file, modeOff())
	require.NoError(t, err)

	_, client := w.strandPass(t)

	_, err = client.planHandle(t.Context(), in)

	require.ErrorIs(t, err, errStranded)
	assert.ErrorContains(t, err, "beehest round restart "+testRoundBase)
}

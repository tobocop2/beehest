package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

// roundWaitFlow is a round whose one child waits for the owner, so the round run and its child stay open.
const roundWaitFlow = `def worker(item):
    wait(name = "ask", question = "What now?")

def main(item):
    gather(spawn(items = ["21"], entry = "worker", name = "fan"), name = "fan", failure = "return")
`

const (
	testRoundRun = "item-round/integration/s1-r1"
	testChildRun = "item-21-r1"
)

// openRoundRun starts the round of the harness and returns when the round run and its child are open and the spawn recorded the round.
func openRoundRun(t *testing.T, h *harness) *Engine {
	t.Helper()

	h.flowIs(t, roundWaitFlow)
	engine := h.engine(t)
	runInBackground(engine, testRound)

	client := h.client(t, testVersion)
	require.True(t, waitUntil(func() bool {
		return stateOfRun(t, client, testChildRun) == runRunning && stateOfRun(t, client, testRoundRun) == runRunning
	}), "the round run and its child open")

	return engine
}

func TestRoundRestart_AfterSigtermAndANewBuildNoRunOfTheOldVersionReadsRunning(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := openRoundRun(t, h)
	require.NoError(t, engine.Shutdown(t.Context()), "the stop of the engine leaves its runs open, as a SIGTERM does")

	client := h.client(t, otherVersion)
	require.Equal(t, runRunning, stateOfRun(t, client, testRoundRun), "the round run of the old build is stranded open")
	require.Equal(t, runRunning, stateOfRun(t, client, testChildRun), "the child of the old build is stranded open")

	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))

	assert.Equal(t, runCancelled, stateOfRun(t, client, testRoundRun), "the restart cancels the stranded round run")
	assert.Equal(t, runCancelled, stateOfRun(t, client, testChildRun), "the restart cancels the stranded child with it")

	number, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number, "the round stays open in the ledger")
}

func TestRoundRestart_AnOpenRunOfThisBuildIsNotCanceled(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := openRoundRun(t, h)
	client := h.client(t, testVersion)

	require.NoError(t, engine.ledger.SetPass(t.Context(), ledger.Pass{Base: testRoundBase, Round: 1, Number: 1, Run: passID(testRoundBase, 1, 1), State: ledger.PassState(runRunning)}))
	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))

	assert.Equal(t, runRunning, stateOfRun(t, client, testRoundRun), "a run of this build is joined, not canceled")
	assert.Equal(t, runRunning, stateOfRun(t, client, testChildRun))
	assert.Equal(t, ledger.PassState(runRunning), passRow(t, engine, 1, 1).State, "a restart that cancels nothing marks no pass")
}

func TestRoundRestart_ABaseWithNoOpenRoundIsRefusedNamedAndStopsNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.client(t, testVersion)

	err := client.RestartRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound)
	require.ErrorContains(t, err, testRoundBase)
}

func TestRoundRestart_AnOpenRoundWhoseItemHasNoRunStopsNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.client(t, testVersion)
	beginRound(t, h.opts.StateDir, testRoundBase)

	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))
}

func TestRoundRestart_ARoundItemThatIsNoItemIdIsRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.client(t, testVersion)
	beginRound(t, h.opts.StateDir, "bad base")

	err := client.RestartRound(t.Context(), "bad base")
	require.ErrorIs(t, err, ErrBadItem)
}

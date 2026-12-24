package flow

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundintegration"
)

// streamLand is the item of the stream land of the test round, and streamLandKey is the key that its rows and its passes carry.
var (
	streamLand    = model.StreamItem("land", testRoundBase)
	streamLandKey = model.StreamKey("land", testRoundBase)
)

// rowsOfBase counts the rows of a table of the ledger that belong to the base column value.
func rowsOfBase(t *testing.T, engine *Engine, table, base string) int {
	t.Helper()

	var count int

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table+` WHERE base = ?`, base).Scan(&count))

	return count
}

func TestStreamRound_TheSpawnOfAStreamItemRecordsTheRoundAndItsItemsUnderTheKeyOfTheStream(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)

	_, err := engine.RunFile(streamLand, testProject, writeFlow(t, roundSpawnFlow), modeOff())
	require.NoError(t, err)

	assert.Equal(t, 1, rowsOfBase(t, engine, "rounds", streamLandKey))
	assert.Equal(t, 2, rowsOfBase(t, engine, "round_items", streamLandKey))
	assert.Zero(t, rowsOfBase(t, engine, "rounds", testRoundBase), "the round of a stream is no round of the base")
	assert.Zero(t, rowsOfBase(t, engine, "round_items", testRoundBase))
}

func TestStreamRound_APassChainOfAStreamKeepsItsRowsItsHostAndItsRunUnderTheKeyOfTheStream(t *testing.T) {
	t.Parallel()

	_, engine, client := runHostChainOf(t, streamLand, hostPassFlow("    return None"), false, 3)

	one, err := engine.ledger.PassOf(t.Context(), streamLandKey, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, ledger.PassState(runDone), one.State, "pass 1 ends done in the round of its stream")

	three, err := engine.ledger.PassOf(t.Context(), streamLandKey, 1, 3)
	require.NoError(t, err)
	assert.Equal(t, &ledger.Host{Started: true, Cluster: defaultCluster}, three.Carried.Host, "the host that pass 1 started reaches pass 3 through the rows of the stream")
	assert.Zero(t, rowsOfBase(t, engine, "rounds", testRoundBase), "the chain of a stream opens no round of the base")

	newest, err := client.newest(streamLand)
	require.NoError(t, err)
	assert.Equal(t, passID(streamLandKey, 1, 3), newest.Status.ID, "the newest run of a stream item is its last pass")

	reached, err := reachOf(client.store(), testVersion, streamLand)
	require.NoError(t, err)
	assert.Equal(t, passID(streamLandKey, 1, 3), reached.Status.ID, "an answer to a stream item reaches its last pass")

	last, found, err := engine.lastRunOf(streamLand, "")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, passID(streamLandKey, 1, 3), last.Status.ID, "the queue reads the last pass of the stream item")
}

func TestStreamRound_APassOfAStreamIsNewerThanTheOnesBeforeItAndOnlyOfItsOwnStream(t *testing.T) {
	t.Parallel()

	start := time.Now()
	one, two := passID(streamLandKey, 1, 1), passID(streamLandKey, 1, 2)
	rows := []dbos.WorkflowStatus{{ID: one, CreatedAt: start}, {ID: two, CreatedAt: start.Add(time.Second)}}
	foreign := dbos.WorkflowStatus{ID: passID(model.StreamKey("build", testRoundBase), 1, 2), CreatedAt: start.Add(time.Second)}

	newer := newerThan(one, streamLand, rows)

	assert.True(t, newer(rows[1]), "pass 2 of the stream is newer than its pass 1")
	assert.False(t, newer(foreign), "a pass of another stream is no newer run of this stream item")
	assert.False(t, newerThan(two, streamLand, rows)(rows[0]))
}

func TestStreamRound_TheCancelMarkOfAStreamRoundNamesTheStreamItem(t *testing.T) {
	t.Parallel()

	for name, stop := range map[string]func(*testing.T, *harness, *Client) error{
		"stop of the round": func(t *testing.T, _ *harness, client *Client) error {
			t.Helper()

			return client.stopRound(t.Context(), streamLandKey)
		},
		"stop of a run of another build": func(t *testing.T, h *harness, _ *Client) error {
			t.Helper()

			stopped, err := h.client(t, otherBuild).stopStranded(t.Context(), streamLandKey)
			if err == nil {
				assert.True(t, stopped, "the run of the other build is open, so the stop cancels it")
			}

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			engine := h.engine(t)
			startOpenRun(t, h, engine, streamLand, testProject)

			client := h.client(t, testVersion)
			require.NoError(t, stop(t, h, client))

			mark, set := markOn(t, client.flow, runID(streamLand, 1))
			require.True(t, set, "the stop leaves the mark for the release")
			assert.Equal(t, streamLand, mark.Item, "the release gives back the worktree of the stream item, not of the item of the base")
		})
	}
}

func TestStreamRound_TheIntegrationPullRequestOfAStreamIsRecordedInTheRoundOfItsStream(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.rounds = &spyRounds{integrate: roundintegration.Result{PR: 9, State: "OPEN"}}
	engine := h.engine(t)

	_, err := engine.RunFile(streamLand, testProject, writeFlow(t, roundCall(`integration_pull(base = "integration", into = "main")`, "number")), modeOff())
	require.NoError(t, err)

	pr, err := engine.ledger.IntegrationPR(t.Context(), streamLandKey, 1)
	require.NoError(t, err)
	assert.Equal(t, 9, pr)
	assert.Zero(t, rowsOfBase(t, engine, "rounds", testRoundBase))
}

func TestStreamRound_ADryPassOfAStreamItemSeedsTheRoundOfItsStreamAndWalksThePass(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), writeFlow(t, hostPassFlow("    return None")), streamLand, nil, &out, dryRound, WithPass(1)), out.String())

	assert.Contains(t, out.String(), "host_up:round-host#1")
	assert.NotContains(t, out.String(), "FAILED")
}

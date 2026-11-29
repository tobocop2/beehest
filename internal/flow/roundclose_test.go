package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

const testRoundBase = "integration/s1"

// beginRound opens a round of the base in the ledger of the state folder, with one running item, as the spawn of the round item writes it.
func beginRound(t *testing.T, dir, base string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), dir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	number, err := held.BeginRound(t.Context(), base, testVersion, moduleVersions())
	require.NoError(t, err)
	require.NoError(t, held.SetRoundItem(t.Context(), ledger.RoundItem{Base: base, Round: number, Item: "21", Attempt: 1, Run: "item-21-r1", State: ledger.ItemRunning}))
}

// roundRow reads the status of round 1 of the base and the state of its item 21.
func roundRow(t *testing.T, dir, base string) (string, string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), dir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	var status, state string

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT status, (SELECT state FROM round_items WHERE base = ? AND round = 1 AND item = '21') FROM rounds WHERE base = ? AND round = 1`, base, base).Scan(&status, &state))

	return status, state
}

func TestRoundClose_ABaseWithNoOpenRoundIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)

	_, err := client.OpenRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound)
	require.ErrorContains(t, err, testRoundBase)

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound)
	require.ErrorContains(t, err, testRoundBase)
}

func TestRoundClose_TheOpenRunOfTheRoundIsCancelledThenTheRoundIsClosedWithItsRowsKept(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, waitFlow)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testRound)
	waitOn(t, ownerAsks(t, harness))
	beginRound(t, harness.opts.StateDir, testRoundBase)

	open, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, open)

	number, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number)
	assert.Equal(t, runCancelled, stateOfRun(t, client, "item-round/integration/s1-r1"), "the close cancels the open run of the round")

	status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
	assert.Equal(t, "closed", status)
	assert.Equal(t, "cancelled", state)

	harness.tick(t)
	receive(t, done)
}

func TestRoundClose_ARoundWithNoRunOrAFinishedRunClosesWithNothingToStop(t *testing.T) {
	t.Parallel()

	for name, ran := range map[string]bool{"no run": false, "finished run": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			harness := roundOfNoRepository(t)
			harness.flowIs(t, noWorkFlow)

			if ran {
				_, err := harness.engine(t).Run(testRound, testProject)
				require.NoError(t, err)
			}

			client := harness.client(t, testVersion)
			beginRound(t, harness.opts.StateDir, testRoundBase)

			number, err := client.CloseRound(t.Context(), testRoundBase)
			require.NoError(t, err)
			assert.Equal(t, 1, number)

			status, state := roundRow(t, harness.opts.StateDir, testRoundBase)
			assert.Equal(t, "closed", status)
			assert.Equal(t, "cancelled", state)
		})
	}
}

func TestRoundClose_ARunThatCannotBeStoppedLeavesTheRoundOpen(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	client := harness.client(t, testVersion)
	beginRound(t, harness.opts.StateDir, "bad base")

	_, err := client.CloseRound(t.Context(), "bad base")
	require.ErrorIs(t, err, ErrBadItem)

	status, state := roundRow(t, harness.opts.StateDir, "bad base")
	assert.Equal(t, "open", status)
	assert.Equal(t, "running", state)
}

func TestRoundClose_ALedgerThatCannotOpenNamesTheBase(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	client := harness.client(t, testVersion)
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "elsewhere.db"), filepath.Join(harness.opts.StateDir, ledger.FileName)))

	_, err := client.OpenRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, "read the round of base "+testRoundBase)

	_, err = client.CloseRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, "close the round of base "+testRoundBase)
}

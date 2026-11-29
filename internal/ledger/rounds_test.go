package ledger

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testBase = "integration/r2"

func itemState(t *testing.T, held *Ledger, round int, item string) (ItemState, int, string) {
	t.Helper()

	var (
		state   ItemState
		attempt int
		run     string
	)

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT state, attempt, run_id FROM round_items WHERE base = ? AND round = ? AND item = ?`, testBase, round, item).Scan(&state, &attempt, &run))

	return state, attempt, run
}

func TestOpenRound_ABaseWithNoOpenRoundIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	_, err := openLedger(t, t.TempDir()).OpenRound(t.Context(), testBase)
	require.ErrorIs(t, err, ErrNoRound)
	require.ErrorContains(t, err, testBase)
}

func TestBeginRound_OpensRoundOneThenReturnsTheOpenRoundAndOpensTheNextAfterAClose(t *testing.T) {
	t.Parallel()

	held := openLedger(t, t.TempDir())
	ctx := t.Context()

	first, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)
	assert.Equal(t, 1, first)

	again, err := held.BeginRound(ctx, testBase, "v2", "core1")
	require.NoError(t, err)
	assert.Equal(t, 1, again, "a base has one open round")

	other, err := held.BeginRound(ctx, "integration/r3", "v1", "core1")
	require.NoError(t, err)
	assert.Equal(t, 1, other, "each base counts its own rounds")

	closed, err := held.CloseRound(ctx, testBase)
	require.NoError(t, err)
	assert.Equal(t, 1, closed)

	next, err := held.BeginRound(ctx, testBase, "v2", "core1")
	require.NoError(t, err)
	assert.Equal(t, 2, next, "a closed base opens the round after the last one")

	var build, steps string

	require.NoError(t, held.DB().QueryRowContext(ctx, `SELECT build_version, step_versions FROM rounds WHERE base = ? AND round = 2`, testBase).Scan(&build, &steps))
	assert.Equal(t, "v2", build)
	assert.Equal(t, "core1", steps)
}

func TestSetRoundItem_ASecondWriteOfTheItemReplacesItsRow(t *testing.T) {
	t.Parallel()

	held := openLedger(t, t.TempDir())
	ctx := t.Context()

	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: 1, Item: "12", Attempt: 1, Run: "item-12-r1", State: ItemRunning}))
	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: 1, Item: "12", Attempt: 2, Run: "item-12-r2", State: ItemRunning}))

	state, attempt, run := itemState(t, held, 1, "12")
	assert.Equal(t, ItemRunning, state)
	assert.Equal(t, 2, attempt)
	assert.Equal(t, "item-12-r2", run)
}

func TestCloseRound_MarksTheRunningItemsOfTheOpenRoundCancelledAndKeepsTheRows(t *testing.T) {
	t.Parallel()

	held := openLedger(t, t.TempDir())
	ctx := t.Context()

	number, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)
	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: number, Item: "12", Attempt: 1, Run: "item-12-r1", State: ItemRunning}))
	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: 9, Item: "13", Attempt: 1, Run: "item-13-r1", State: ItemRunning}))

	closed, err := held.CloseRound(ctx, testBase)
	require.NoError(t, err)
	assert.Equal(t, number, closed)

	state, _, _ := itemState(t, held, number, "12")
	assert.Equal(t, ItemCanceled, state)

	other, _, _ := itemState(t, held, 9, "13")
	assert.Equal(t, ItemRunning, other, "an item of another round keeps its state")

	var status RoundStatus

	require.NoError(t, held.DB().QueryRowContext(ctx, `SELECT status FROM rounds WHERE base = ? AND round = ?`, testBase, number).Scan(&status))
	assert.Equal(t, RoundClosed, status)

	_, err = held.CloseRound(ctx, testBase)
	require.ErrorIs(t, err, ErrNoRound, "a closed round is not closed twice")
}

func TestCloseRound_AFailedWriteNamesItsStepAndAFailedItemWriteLeavesTheRoundOpen(t *testing.T) {
	t.Parallel()

	for name, refused := range map[string]struct{ table, step string }{
		"items": {"round_items", "cancel the running items of round 1 of base " + testBase + " in the ledger"},
		"round": {"rounds", "close round 1 of base " + testBase + " in the ledger"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			held := openLedger(t, t.TempDir())
			ctx := t.Context()

			number, err := held.BeginRound(ctx, testBase, "v1", "core1")
			require.NoError(t, err)
			// A running item gives the item update a row to write, so its trigger fires.
			require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: number, Item: "12", Attempt: 1, Run: "item-12-r1", State: ItemRunning}))

			_, err = held.DB().ExecContext(ctx, `CREATE TRIGGER refuse BEFORE UPDATE ON `+refused.table+` BEGIN SELECT RAISE(ABORT, 'refused'); END`)
			require.NoError(t, err)

			_, err = held.CloseRound(ctx, testBase)
			require.ErrorContains(t, err, refused.step)

			open, err := held.OpenRound(ctx, testBase)
			require.NoError(t, err)
			assert.Equal(t, 1, open, "the round stays open")
		})
	}
}

func TestRounds_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed(t *testing.T) {
	t.Parallel()

	held := openLedger(t, t.TempDir())
	require.NoError(t, held.Close())

	ctx := t.Context()

	_, err := held.OpenRound(ctx, testBase)
	require.ErrorContains(t, err, "read the open round of base "+testBase+" in the ledger")

	_, err = held.BeginRound(ctx, testBase, "v1", "core1")
	require.ErrorContains(t, err, "open a round of base "+testBase+" in the ledger")

	_, err = held.CloseRound(ctx, testBase)
	require.ErrorContains(t, err, "read the open round of base "+testBase+" in the ledger")

	require.ErrorContains(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: 1, Item: "12"}), "record item 12 of round 1 of base "+testBase+" in the ledger")
}

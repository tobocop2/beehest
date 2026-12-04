package ledger

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const testBase = "integration/r2"

// itemDone is the state of an item whose run ended with success, in the word of the run state.
const itemDone ItemState = "done"

func itemState(t *testing.T, held *Ledger, round int, item string) (ItemState, int, string) {
	t.Helper()

	var (
		state   ItemState
		attempt int
		run     string
	)

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT state, attempt, run_id FROM round_items WHERE base = $1 AND round = $2 AND item = $3`, testBase, round, item).Scan(&state, &attempt, &run))

	return state, attempt, run
}

func TestOpenRound_ABaseWithNoOpenRoundIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runOpenRound_ABaseWithNoOpenRoundIsRefusedAndNamed)
}

func runOpenRound_ABaseWithNoOpenRoundIsRefusedAndNamed(t *testing.T, database config.Database) {
	t.Helper()

	_, err := openLedgerOn(t, database, t.TempDir()).OpenRound(t.Context(), testBase)
	require.ErrorIs(t, err, ErrNoRound)
	require.ErrorContains(t, err, testBase)
}

func TestBeginRound_OpensRoundOneThenReturnsTheOpenRoundAndOpensTheNextAfterAClose(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runBeginRound_OpensRoundOneThenReturnsTheOpenRoundAndOpensTheNextAfterAClose)
}

func runBeginRound_OpensRoundOneThenReturnsTheOpenRoundAndOpensTheNextAfterAClose(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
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

	require.NoError(t, held.DB().QueryRowContext(ctx, `SELECT build_version, step_versions FROM rounds WHERE base = $1 AND round = 2`, testBase).Scan(&build, &steps))
	assert.Equal(t, "v2", build)
	assert.Equal(t, "core1", steps)
}

func TestSetRoundItem_ASecondWriteOfTheItemReplacesItsRow(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSetRoundItem_ASecondWriteOfTheItemReplacesItsRow)
}

func runSetRoundItem_ASecondWriteOfTheItemReplacesItsRow(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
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

	storetest.OnEachBackend(t, runCloseRound_MarksTheRunningItemsOfTheOpenRoundCancelledAndKeepsTheRows)
}

func runCloseRound_MarksTheRunningItemsOfTheOpenRoundCancelledAndKeepsTheRows(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	number, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)
	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: number, Item: "12", Attempt: 1, Run: "item-12-r1", State: ItemRunning}))
	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: 9, Item: "13", Attempt: 1, Run: "item-13-r1", State: ItemRunning}))
	require.NoError(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: number, Item: "14", Attempt: 1, Run: "item-14-r1", State: itemDone}))

	closed, err := held.CloseRound(ctx, testBase)
	require.NoError(t, err)
	assert.Equal(t, number, closed)

	state, _, _ := itemState(t, held, number, "12")
	assert.Equal(t, ItemCancelled, state)

	finished, _, _ := itemState(t, held, number, "14")
	assert.Equal(t, itemDone, finished, "an item that ended keeps its end state")

	other, _, _ := itemState(t, held, 9, "13")
	assert.Equal(t, ItemRunning, other, "an item of another round keeps its state")

	var status RoundStatus

	require.NoError(t, held.DB().QueryRowContext(ctx, `SELECT status FROM rounds WHERE base = $1 AND round = $2`, testBase, number).Scan(&status))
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

			held := openLedgerOn(t, config.Database{}, t.TempDir())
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

	storetest.OnEachBackend(t, runRounds_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed)
}

func runRounds_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	require.NoError(t, held.Close())

	ctx := t.Context()

	_, err := held.OpenRound(ctx, testBase)
	require.ErrorContains(t, err, "read the open round of base "+testBase+" in the ledger")

	_, err = held.BeginRound(ctx, testBase, "v1", "core1")
	require.ErrorContains(t, err, "open a round of base "+testBase+" in the ledger")

	_, err = held.CloseRound(ctx, testBase)
	require.ErrorContains(t, err, "read the open round of base "+testBase+" in the ledger")

	require.ErrorContains(t, held.SetRoundItem(ctx, RoundItem{Base: testBase, Round: 1, Item: "12"}), "record item 12 of round 1 of base "+testBase+" in the ledger")

	_, err = held.RunningItems(ctx, testBase, 1)
	require.ErrorContains(t, err, "read the running items of round 1 of base "+testBase+" in the ledger")

	_, err = held.IntegrationPR(ctx, testBase, 1)
	require.ErrorContains(t, err, "read the integration pull request of round 1 of base "+testBase+" in the ledger")

	require.ErrorContains(t, held.SetIntegrationPR(ctx, testBase, 1, 7), "record the integration pull request of round 1 of base "+testBase+" in the ledger")
}

func TestIntegrationPR_ARoundStartsWithNoneAndKeepsTheNumberItRecordsApartFromTheNextRound(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runIntegrationPR_ARoundStartsWithNoneAndKeepsTheNumberItRecordsApartFromTheNextRound)
}

func runIntegrationPR_ARoundStartsWithNoneAndKeepsTheNumberItRecordsApartFromTheNextRound(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	first, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	pr, err := held.IntegrationPR(ctx, testBase, first)
	require.NoError(t, err)
	assert.Zero(t, pr, "a new round has no integration pull request")

	require.NoError(t, held.SetIntegrationPR(ctx, testBase, first, 41))
	_, err = held.CloseRound(ctx, testBase)
	require.NoError(t, err)

	second, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	pr, err = held.IntegrationPR(ctx, testBase, first)
	require.NoError(t, err)
	assert.Equal(t, 41, pr, "the closed round keeps its pull request")

	pr, err = held.IntegrationPR(ctx, testBase, second)
	require.NoError(t, err)
	assert.Zero(t, pr, "the next round starts with none")
}

func TestBeginRound_ASecondBeginWhileARoundIsOpenLeavesOneRow(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runBeginRound_ASecondBeginWhileARoundIsOpenLeavesOneRow)
}

func runBeginRound_ASecondBeginWhileARoundIsOpenLeavesOneRow(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for range 2 {
		number, err := held.BeginRound(ctx, testBase, "v1", "core1")
		require.NoError(t, err)
		assert.Equal(t, 1, number)
	}

	var rows int

	require.NoError(t, held.DB().QueryRowContext(ctx, `SELECT count(*) FROM rounds WHERE base = $1`, testBase).Scan(&rows))
	assert.Equal(t, 1, rows)
}

func TestRounds_TheSchemaRefusesASecondOpenRoundOfABaseAndKeepsClosedOnes(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runRounds_TheSchemaRefusesASecondOpenRoundOfABaseAndKeepsClosedOnes)
}

func runRounds_TheSchemaRefusesASecondOpenRoundOfABaseAndKeepsClosedOnes(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	_, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	insert := `INSERT INTO rounds (base, round, status, last_pass, integration_pr, build_version, step_versions) VALUES ($1, $2, $3, 0, 0, 'v1', 'core1')`

	_, err = held.DB().ExecContext(ctx, insert, testBase, 2, RoundOpen)
	require.Error(t, err)
	assert.True(t, store.IsUniqueViolation(err), "a base holds one open round")

	for _, number := range []int{2, 3} {
		_, err = held.DB().ExecContext(ctx, insert, testBase, number, RoundClosed)
		require.NoError(t, err, "a base keeps any number of closed rounds")
	}

	_, err = held.DB().ExecContext(ctx, insert, "integration/r3", 1, RoundOpen)
	require.NoError(t, err, "each base has its own open round")
}

func TestRunningItems_ReturnsTheRunningItemsOfTheRoundOnly(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runRunningItems_ReturnsTheRunningItemsOfTheRoundOnly)
}

func runRunningItems_ReturnsTheRunningItemsOfTheRoundOnly(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for _, row := range []RoundItem{
		{Base: testBase, Round: 1, Item: "12", Attempt: 2, Run: "item-12-r2", State: ItemRunning},
		{Base: testBase, Round: 1, Item: "13", Attempt: 1, Run: "item-13-r1", State: itemDone},
		{Base: testBase, Round: 2, Item: "14", Attempt: 1, Run: "item-14-r1", State: ItemRunning},
		{Base: "integration/r3", Round: 1, Item: "15", Attempt: 1, Run: "item-15-r1", State: ItemRunning},
	} {
		require.NoError(t, held.SetRoundItem(ctx, row))
	}

	items, err := held.RunningItems(ctx, testBase, 1)
	require.NoError(t, err)
	assert.Equal(t, []RoundItem{{Base: testBase, Round: 1, Item: "12", Attempt: 2, Run: "item-12-r2", State: ItemRunning}}, items)
}

func TestRunningItems_ARowThatDoesNotReadIsAnErrorThatNamesTheRound(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	ctx := t.Context()

	_, err := held.DB().ExecContext(ctx, `INSERT INTO round_items (base, round, item, attempt, run_id, branch, pull_request, head, state) VALUES (?, 1, '12', 'x', 'item-12-r1', '', 0, '', ?)`, testBase, ItemRunning)
	require.NoError(t, err)

	_, err = held.RunningItems(ctx, testBase, 1)
	require.ErrorContains(t, err, "read the running items of round 1 of base "+testBase+" in the ledger")
}

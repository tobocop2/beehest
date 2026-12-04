package ledger

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestSetPass_WritesThePassAndItsCarriedStateAndRaisesTheLastPassOfTheRound(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSetPass_WritesThePassAndItsCarriedStateAndRaisesTheLastPassOfTheRound)
}

func runSetPass_WritesThePassAndItsCarriedStateAndRaisesTheLastPassOfTheRound(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	number, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	second := Pass{Base: testBase, Round: number, Number: 2, Run: "round-integration/r2-r1-p2", State: "running", Carried: Carried{Held: "sync", Seen: 2, Acked: 1, Posted: []string{"| a |"}}}
	require.NoError(t, held.SetPass(ctx, Pass{Base: testBase, Round: number, Number: 1, Run: "round-integration/r2-r1-p1", State: "running"}))
	require.NoError(t, held.SetPass(ctx, second))
	require.NoError(t, held.SetPass(ctx, Pass{Base: testBase, Round: number, Number: 1, Run: "round-integration/r2-r1-p1", State: "done"}), "a second write of a pass replaces its row")

	got, err := held.PassOf(ctx, testBase, number, 2)
	require.NoError(t, err)
	assert.Equal(t, second, got)

	first, err := held.PassOf(ctx, testBase, number, 1)
	require.NoError(t, err)
	assert.Equal(t, PassState("done"), first.State)

	last, err := held.LastPass(ctx, testBase, number)
	require.NoError(t, err)
	assert.Equal(t, 2, last)

	var column int

	require.NoError(t, held.DB().QueryRowContext(ctx, `SELECT last_pass FROM rounds WHERE base = $1 AND round = $2`, testBase, number).Scan(&column))
	assert.Equal(t, 2, column, "the write of pass 1 after pass 2 keeps the last pass at 2")

	none, err := held.LastPass(ctx, testBase, number+1)
	require.NoError(t, err)
	assert.Zero(t, none, "a round with no pass has last pass 0")

	_, err = held.PassOf(ctx, testBase, number, 3)
	require.ErrorIs(t, err, ErrNoPass)
	require.ErrorContains(t, err, "pass 3 of round 1 of base "+testBase)
}

func TestSetPassState_ChangesTheStateAndKeepsTheCarriedState(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSetPassState_ChangesTheStateAndKeepsTheCarriedState)
}

func runSetPassState_ChangesTheStateAndKeepsTheCarriedState(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	pass := Pass{Base: testBase, Round: 1, Number: 1, Run: "round-integration/r2-r1-p1", State: "running", Carried: Carried{Held: "h", Posted: []string{}}}
	require.NoError(t, held.SetPass(ctx, pass))
	require.NoError(t, held.SetPassState(ctx, testBase, 1, 1, "done"))

	got, err := held.PassOf(ctx, testBase, 1, 1)
	require.NoError(t, err)

	pass.State = "done"
	assert.Equal(t, pass, got)
}

func TestEndPasses_EndsTheRunningPassesOfTheOpenRoundOnly(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runEndPasses_EndsTheRunningPassesOfTheOpenRoundOnly)
}

func runEndPasses_EndsTheRunningPassesOfTheOpenRoundOnly(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	require.ErrorIs(t, held.EndPasses(ctx, testBase, "running", "ended"), ErrNoRound)

	number, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	for _, pass := range []Pass{
		{Base: testBase, Round: number, Number: 1, State: "done"},
		{Base: testBase, Round: number, Number: 2, State: "running"},
		{Base: testBase, Round: number + 1, Number: 1, State: "running"},
	} {
		require.NoError(t, held.SetPass(ctx, pass))
	}

	require.NoError(t, held.EndPasses(ctx, testBase, "running", "ended"))

	for want, at := range map[PassState][2]int{"done": {number, 1}, "ended": {number, 2}, "running": {number + 1, 1}} {
		got, err := held.PassOf(ctx, testBase, at[0], at[1])
		require.NoError(t, err)
		assert.Equal(t, want, got.State, at)
	}
}

func TestRunningItems_ListsTheRunningItemsOfOneRoundByItem(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runRunningItems_ListsTheRunningItemsOfOneRoundByItem)
}

func runRunningItems_ListsTheRunningItemsOfOneRoundByItem(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for _, item := range []RoundItem{
		{Base: testBase, Round: 1, Item: "22", Attempt: 2, Run: "item-22-r2", State: ItemRunning},
		{Base: testBase, Round: 1, Item: "21", Attempt: 1, Run: "item-21-r1", State: ItemRunning},
		{Base: testBase, Round: 1, Item: "23", Attempt: 1, Run: "item-23-r1", State: ItemState("done")},
		{Base: testBase, Round: 2, Item: "24", Attempt: 1, Run: "item-24-r1", State: ItemRunning},
	} {
		require.NoError(t, held.SetRoundItem(ctx, item))
	}

	got, err := held.RunningItems(ctx, testBase, 1)
	require.NoError(t, err)
	assert.Equal(t, []RoundItem{
		{Base: testBase, Round: 1, Item: "21", Attempt: 1, Run: "item-21-r1", State: ItemRunning},
		{Base: testBase, Round: 1, Item: "22", Attempt: 2, Run: "item-22-r2", State: ItemRunning},
	}, got)

	none, err := held.RunningItems(ctx, testBase, 3)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestSetPass_AFailedWriteOfTheLastPassNamesIt(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	ctx := t.Context()

	_, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	_, err = held.DB().ExecContext(ctx, `CREATE TRIGGER refuse BEFORE UPDATE ON rounds BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	err = held.SetPass(ctx, Pass{Base: testBase, Round: 1, Number: 1, State: "running"})
	require.ErrorContains(t, err, "record the last pass of round 1 of base "+testBase+" in the ledger")
}

func TestPasses_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runPasses_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed)
}

func runPasses_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	require.NoError(t, held.Close())

	ctx := t.Context()

	require.ErrorContains(t, held.SetPass(ctx, Pass{Base: testBase, Round: 1, Number: 2}), "record pass 2 of round 1 of base "+testBase+" in the ledger")
	require.ErrorContains(t, held.SetPassState(ctx, testBase, 1, 2, "done"), "set the state of pass 2 of round 1 of base "+testBase+" in the ledger")

	_, err := held.PassOf(ctx, testBase, 1, 2)
	require.ErrorContains(t, err, "read pass 2 of round 1 of base "+testBase+" in the ledger")

	_, err = held.LastPass(ctx, testBase, 1)
	require.ErrorContains(t, err, "read the last pass of round 1 of base "+testBase+" in the ledger")

	require.ErrorContains(t, held.EndPasses(ctx, testBase, "running", "ended"), "read the open round of base "+testBase)
}

func TestEndPasses_AFailedWriteNamesIt(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	ctx := t.Context()

	_, err := held.BeginRound(ctx, testBase, "v1", "core1")
	require.NoError(t, err)

	_, err = held.DB().ExecContext(ctx, `CREATE TRIGGER refuse BEFORE UPDATE ON passes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	require.NoError(t, held.SetPass(ctx, Pass{Base: testBase, Round: 1, Number: 1, State: "running"}))

	require.ErrorContains(t, held.EndPasses(ctx, testBase, "running", "ended"), "end the running passes of round 1 of base "+testBase+" in the ledger")
}

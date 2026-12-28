package ledger

import (
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

var epoch = time.UnixMilli(1_700_000_000_000)

func aCall(id, tree, item, name string, at time.Time) Call {
	return Call{ID: id, Tree: tree, Run: tree, Step: 4, Item: item, PullRequest: 0, Name: name, At: at}
}

func TestStartCall_WritesARowWithAnUnknownCostAndEndCallSetsTheCostAndTheSession(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runStartCall_WritesARowWithAnUnknownCostAndEndCallSetsTheCostAndTheSession)
}

func runStartCall_WritesARowWithAnUnknownCostAndEndCallSetsTheCostAndTheSession(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())

	require.NoError(t, held.StartCall(t.Context(), aCall("c1", "t", "12", "agent:fix#1", epoch)))

	var (
		cost    sql.NullFloat64
		session string
		step    int
		at      int64
	)

	read := func() {
		require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT cost, session, step, at FROM spend WHERE call = 'c1'`).Scan(&cost, &session, &step, &at))
	}

	read()
	assert.False(t, cost.Valid, "a call that started and has not ended has no cost")
	assert.Empty(t, session)
	assert.Equal(t, 4, step)
	assert.Equal(t, epoch.UnixMilli(), at)

	require.NoError(t, held.EndCall(t.Context(), "c1", "sess", sql.NullFloat64{Float64: 1.5, Valid: true}))

	read()
	assert.True(t, cost.Valid)
	assert.InDelta(t, 1.5, cost.Float64, 0)
	assert.Equal(t, "sess", session)

	require.NoError(t, held.EndCall(t.Context(), "c1", "sess", sql.NullFloat64{}))

	read()
	assert.False(t, cost.Valid, "an end with no valid cost leaves the cost unknown")
}

func TestStartCall_ASecondRowOfOneExecutionIdIsRefusedAndTwoExecutionsOfOneRunAndStepAreKept(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runStartCall_ASecondRowOfOneExecutionIdIsRefusedAndTwoExecutionsOfOneRunAndStepAreKept)
}

func runStartCall_ASecondRowOfOneExecutionIdIsRefusedAndTwoExecutionsOfOneRunAndStepAreKept(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())

	require.NoError(t, held.StartCall(t.Context(), aCall("c1", "t", "12", "agent:fix#1", epoch)))
	require.NoError(t, held.StartCall(t.Context(), aCall("c2", "t", "12", "agent:fix#1", epoch)), "a rewind or a reused run id repeats the run and the step")
	require.ErrorContains(t, held.StartCall(t.Context(), aCall("c1", "t", "12", "agent:fix#1", epoch)), "record the agent call c1 in the ledger")
}

func TestTreeSpend_SumsTheCostOfOneTreeAndMarksAnUnknownCost(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runTreeSpend_SumsTheCostOfOneTreeAndMarksAnUnknownCost)
}

func runTreeSpend_SumsTheCostOfOneTreeAndMarksAnUnknownCost(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	empty, err := held.TreeSpend(ctx, "t")
	require.NoError(t, err)
	assert.Equal(t, Sum{}, empty, "a tree with no row costs nothing and is known")

	for _, id := range []string{"c1", "c2"} {
		require.NoError(t, held.StartCall(ctx, aCall(id, "t", "12", "agent:fix#1", epoch)))
		require.NoError(t, held.EndCall(ctx, id, "s", sql.NullFloat64{Float64: 2, Valid: true}))
	}

	require.NoError(t, held.StartCall(ctx, aCall("c3", "other", "13", "agent:fix#1", epoch)))
	require.NoError(t, held.EndCall(ctx, "c3", "s", sql.NullFloat64{Float64: 50, Valid: true}))

	got, err := held.TreeSpend(ctx, "t")
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 4}, got, "the row of the other tree is not in the sum")

	require.NoError(t, held.StartCall(ctx, aCall("c4", "t", "12", "agent:fix#2", epoch)))

	got, err = held.TreeSpend(ctx, "t")
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 4}, got, "a call that runs in this process has no cost yet and adds 0")

	require.NoError(t, held.EndCall(ctx, "c4", "s", sql.NullFloat64{}))

	got, err = held.TreeSpend(ctx, "t")
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 4, Unpriced: []Unpriced{{Run: "t", Name: "agent:fix#2", At: epoch}}}, got, "a call that ended with no cost is unknown")
}

func TestSpendSince_ACallOfAnEarlierProcessWithNoCostIsUnknownAndACallThatRunsAddsZero(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpendSince_ACallOfAnEarlierProcessWithNoCostIsUnknownAndACallThatRunsAddsZero)
}

func runSpendSince_ACallOfAnEarlierProcessWithNoCostIsUnknownAndACallThatRunsAddsZero(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()
	earlier := openLedgerOn(t, database, dir)
	require.NoError(t, earlier.StartCall(t.Context(), aCall("crashed", "t", "12", "agent:fix#1", epoch)))

	held := openLedgerOn(t, database, dir)
	require.NoError(t, held.StartCall(t.Context(), aCall("running", "u", "13", "agent:fix#1", epoch)))

	got, err := held.SpendSince(t.Context(), epoch)
	require.NoError(t, err)
	assert.Equal(t, Sum{Unpriced: []Unpriced{{Run: "t", Name: "agent:fix#1", At: epoch, Lost: true}}}, got, "the call that this process runs adds 0, and the one that no process runs is unknown")
}

func TestSpendSince_ACallOfAnEarlierProcessCountsAtItsBoundAndACallThatRunsAddsZero(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpendSince_ACallOfAnEarlierProcessCountsAtItsBoundAndACallThatRunsAddsZero)
}

func runSpendSince_ACallOfAnEarlierProcessCountsAtItsBoundAndACallThatRunsAddsZero(t *testing.T, database config.Database) {
	t.Helper()

	dir := t.TempDir()
	call := aCall("crashed", "t", "12", "agent:fix#1", epoch)
	call.Bound = sql.NullFloat64{Float64: 5, Valid: true}

	require.NoError(t, openLedgerOn(t, database, dir).StartCall(t.Context(), call))

	held := openLedgerOn(t, database, dir)
	call.ID = "running"
	require.NoError(t, held.StartCall(t.Context(), call))

	got, err := held.SpendSince(t.Context(), epoch)
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 5, Estimated: true}, got)

	require.NoError(t, held.EndCall(t.Context(), "running", "s", sql.NullFloat64{Float64: 2, Valid: true}))

	got, err = held.SpendSince(t.Context(), epoch)
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 7, Estimated: true}, got, "the reported cost takes the place of the bound")
}

func TestRunExecutions_ListsTheEndedExecutionsOfOneRunInTheOrderOfTheirStarts(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runRunExecutions_ListsTheEndedExecutionsOfOneRunInTheOrderOfTheirStarts)
}

func runRunExecutions_ListsTheEndedExecutionsOfOneRunInTheOrderOfTheirStarts(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for _, call := range []Call{
		aCall("second", "r", "12", "agent:fix#2", epoch.Add(time.Second)),
		aCall("first", "r", "12", "agent:fix#1", epoch),
		aCall("other-run", "q", "13", "agent:fix#1", epoch),
	} {
		require.NoError(t, held.StartCall(ctx, call))
		require.NoError(t, held.EndCall(ctx, call.ID, "s", sql.NullFloat64{Float64: 2, Valid: true}))
	}

	require.NoError(t, held.StartCall(ctx, aCall("running", "r", "12", "agent:fix#3", epoch)))

	got, running, err := held.RunExecutions(ctx, "r")

	require.NoError(t, err)
	assert.True(t, running, "the run has an execution that this process runs")
	assert.Equal(t, []Execution{
		{ID: "first", Run: "r", Name: "agent:fix#1", At: epoch, Session: "s", Cost: sql.NullFloat64{Float64: 2, Valid: true}},
		{ID: "second", Run: "r", Name: "agent:fix#2", At: epoch.Add(time.Second), Session: "s", Cost: sql.NullFloat64{Float64: 2, Valid: true}},
	}, got)
	assert.Equal(t, Sum{Dollars: 4}, SumOf(got))

	_, running, err = held.RunExecutions(ctx, "q")
	require.NoError(t, err)
	assert.False(t, running, "an execution of another run does not count")
}

func TestSpendSince_EveryCallThatThisProcessRunsIsKnown(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpendSince_EveryCallThatThisProcessRunsIsKnown)
}

func runSpendSince_EveryCallThatThisProcessRunsIsKnown(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())

	for _, id := range []string{"r1", "r2", "r3"} {
		require.NoError(t, held.StartCall(t.Context(), aCall(id, "u", "13", "agent:fix#1", epoch)))
	}

	got, err := held.SpendSince(t.Context(), epoch)
	require.NoError(t, err)
	assert.Equal(t, Sum{}, got, "three calls that run in this process add 0 and none is unknown")

	require.NoError(t, held.EndCall(t.Context(), "r2", "s", sql.NullFloat64{}))

	got, err = held.SpendSince(t.Context(), epoch)
	require.NoError(t, err)
	assert.Equal(t, Sum{Unpriced: []Unpriced{{Run: "u", Name: "agent:fix#1", At: epoch}}}, got, "a call that ended with no cost is unknown, beside two that still run")
}

func TestCountCalls_TheNamePrefixAndTheRerunMarkMatchWithCase(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runCountCalls_TheNamePrefixAndTheRerunMarkMatchWithCase)
}

func runCountCalls_TheNamePrefixAndTheRerunMarkMatchWithCase(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for _, call := range []Call{
		aCall("c1", "t", "12", "agent:fix#1", epoch),
		aCall("c2", "t", "12", "AGENT:FIX#1", epoch),
		aCall("c3", "t", "12", "agent:fix#1/RERUN", epoch),
		aCall("c4", "t", "12", "agent:fix#1"+RerunMark+"-2", epoch),
	} {
		require.NoError(t, held.StartCall(ctx, call))
	}

	count, err := held.CountCalls(ctx, "12", "agent:fix#", []string{})
	require.NoError(t, err)
	assert.Equal(t, 2, count, "c1 and c3 count: the prefix and the mark match with case, and a name that holds the mark anywhere is a rerun")
}

func TestSpendSince_CountsTheCallsThatStartedAtTheStartOfTheWindowOrLater(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpendSince_CountsTheCallsThatStartedAtTheStartOfTheWindowOrLater)
}

func runSpendSince_CountsTheCallsThatStartedAtTheStartOfTheWindowOrLater(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for id, at := range map[string]time.Time{"old": epoch.Add(-time.Millisecond), "edge": epoch, "new": epoch.Add(time.Hour)} {
		require.NoError(t, held.StartCall(ctx, aCall(id, id, id, "agent:fix#1", at)))
		require.NoError(t, held.EndCall(ctx, id, "s", sql.NullFloat64{Float64: 1, Valid: true}))
	}

	got, err := held.SpendSince(ctx, epoch)
	require.NoError(t, err)
	assert.Equal(t, Sum{Dollars: 2}, got, "a call that started one millisecond before the window is out, and one at its start is in")
}

func TestCountCalls_CountsTheExecutionsOfOneItemByNamePrefixAndLeavesOutTheSkipped(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runCountCalls_CountsTheExecutionsOfOneItemByNamePrefixAndLeavesOutTheSkipped)
}

func runCountCalls_CountsTheExecutionsOfOneItemByNamePrefixAndLeavesOutTheSkipped(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for _, call := range []Call{
		aCall("c1", "t", "12", "agent:fix#1", epoch),
		aCall("c2", "t", "12", "agent:fix#1", epoch),
		aCall("c3", "t", "12", "agent:fix#2", epoch),
		aCall("c4", "t", "12", "agent:fix-scoped-1#1", epoch),
		aCall("c5", "t", "13", "agent:fix#1", epoch),
		aCall("c6", "t", "12", "agent:fix#1"+RerunMark, epoch),
	} {
		require.NoError(t, held.StartCall(ctx, call))
	}

	count, err := held.CountCalls(ctx, "12", "agent:fix#", nil)
	require.NoError(t, err)
	assert.Equal(t, 3, count, "two executions of fix#1 and one of fix#2 count, and neither a rerun, nor fix-scoped-1, nor the other item does")

	count, err = held.CountCalls(ctx, "12", "agent:fix#", []string{"c2", "c3", "unknown"})
	require.NoError(t, err)
	assert.Equal(t, 1, count, "the skipped executions are left out")

	count, err = held.CountCalls(ctx, "12", "agent:nothing#", nil)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestSpend_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpend_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed)
}

func runSpend_EveryReadAndWriteNamesItsFailureWhenTheLedgerIsClosed(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	require.NoError(t, held.Close())

	ctx := t.Context()

	_, err := held.TreeSpend(ctx, "t")
	require.ErrorContains(t, err, "sum the spend in the ledger")

	_, err = held.SpendSince(ctx, epoch)
	require.ErrorContains(t, err, "sum the spend in the ledger")

	_, err = held.UnpricedOfRun(ctx, "r")
	require.ErrorContains(t, err, "sum the spend in the ledger")

	_, err = held.CountCalls(ctx, "12", "agent:fix#", nil)
	require.ErrorContains(t, err, "count the agent calls of item 12 in the ledger")

	require.ErrorContains(t, held.EndCall(ctx, "c1", "s", sql.NullFloat64{}), "set the cost of the agent call c1 in the ledger")
}

func TestUnpricedOfRun_ListsTheCallsOfOneRunWithNoCostThatNoProcessRuns(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runUnpricedOfRun_ListsTheCallsOfOneRunWithNoCostThatNoProcessRuns)
}

func runUnpricedOfRun_ListsTheCallsOfOneRunWithNoCostThatNoProcessRuns(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	for _, call := range []Call{
		aCall("ended", "r", "12", "agent:fix#1", epoch),
		aCall("priced", "r", "12", "agent:fix#2", epoch),
		aCall("running", "r", "12", "agent:fix#3", epoch),
		aCall("other", "q", "13", "agent:fix#1", epoch),
	} {
		require.NoError(t, held.StartCall(ctx, call))
	}

	require.NoError(t, held.EndCall(ctx, "ended", "s", sql.NullFloat64{}))
	require.NoError(t, held.EndCall(ctx, "priced", "s", sql.NullFloat64{Float64: 1, Valid: true}))
	require.NoError(t, held.EndCall(ctx, "other", "s", sql.NullFloat64{}))

	got, err := held.UnpricedOfRun(ctx, "r")

	require.NoError(t, err)
	assert.Equal(t, []Unpriced{{Run: "r", Name: "agent:fix#1", At: epoch}}, got)
}

func TestSpendSince_ARowThatCannotBeReadFailsTheSum(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	require.NoError(t, held.StartCall(t.Context(), aCall("c1", "t", "12", "agent:fix#1", epoch)))

	_, err := held.DB().ExecContext(t.Context(), `UPDATE spend SET cost = 'x'`)
	require.NoError(t, err)

	_, err = held.SpendSince(t.Context(), epoch)

	require.ErrorContains(t, err, "sum the spend in the ledger")
}

func TestSums_ACallThatStartsOrEndsDuringTheReadNeverCountsAtItsBound(t *testing.T) {
	t.Parallel()

	capped := sql.NullFloat64{Float64: 5, Valid: true}

	for name, c := range map[string]struct {
		bound sql.NullFloat64
		ends  bool
	}{
		"a call with a cap starts":                 {bound: capped},
		"a call with no cap starts":                {},
		"a call with a cap starts and ends at $0":  {bound: capped, ends: true},
		"a call with no cap starts and ends at $0": {ends: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				held := openLedgerOn(t, database, t.TempDir())

				for sum, got := range sumsDuring(t, held, func(id string) error {
					call := aCall(id, "t", "12", "agent:fix#1", epoch)
					call.Bound = c.bound

					err := held.StartCall(t.Context(), call)
					if err != nil || !c.ends {
						return err
					}

					return held.EndCall(t.Context(), id, "s", sql.NullFloat64{Valid: true})
				}) {
					assert.Equal(t, Sum{}, got, "the %s sum of calls that spent nothing", sum)
				}
			})
		})
	}
}

// sumsDuring reads the sums of the tree, of the week and of the run again and again while step makes 200 calls. It returns the first read of each sum that is not empty, or its last read.
func sumsDuring(t *testing.T, held *Ledger, step func(id string) error) map[string]Sum {
	t.Helper()

	steps := make(chan error, 1)

	go func() {
		var err error
		for call := 0; call < 200 && err == nil; call++ {
			err = step(strconv.Itoa(call))
		}

		steps <- err
	}()

	got := map[string]Sum{}

	for len(steps) == 0 {
		for name, read := range map[string]func() (Sum, error){
			"tree": func() (Sum, error) { return held.TreeSpend(t.Context(), "t") },
			"week": func() (Sum, error) { return held.SpendSince(t.Context(), epoch) },
			"run": func() (Sum, error) {
				unpriced, err := held.UnpricedOfRun(t.Context(), "t")

				return Sum{Unpriced: unpriced}, err
			},
		} {
			if seen := got[name]; seen.Dollars > 0 || len(seen.Unpriced) > 0 {
				continue
			}

			sum, err := read()
			require.NoError(t, err)

			got[name] = sum
		}
	}

	require.NoError(t, <-steps)
	require.Len(t, got, 3, "each sum was read while the calls ran")

	return got
}

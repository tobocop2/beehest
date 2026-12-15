package ledger

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// loginCall is a call of the login that started at the given time.
func loginCall(id, login string, at time.Time) Call {
	call := aCall(id, "t", "12", "agent:fix#1", at)
	call.Login = login

	return call
}

func TestSpend_TheLoginOfACallIsRecordedAndUsesOfALoginAreListed(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpend_TheLoginOfACallIsRecordedAndUsesOfALoginAreListed)
}

func runSpend_TheLoginOfACallIsRecordedAndUsesOfALoginAreListed(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	require.NoError(t, held.StartCall(ctx, loginCall("c1", "oc-1", epoch)))
	require.NoError(t, held.StartCall(ctx, loginCall("c2", "oc-1", epoch.Add(time.Hour))))
	require.NoError(t, held.StartCall(ctx, loginCall("c3", "oc-2", epoch.Add(time.Hour))))
	require.NoError(t, held.StartCall(ctx, loginCall("c4", "oc-1", epoch.Add(-time.Hour))))
	require.NoError(t, held.EndCall(ctx, "c1", "s", sql.NullFloat64{Float64: 1.5, Valid: true}))
	require.NoError(t, held.EndCall(ctx, "c2", "s", sql.NullFloat64{}))
	require.NoError(t, held.EndCall(ctx, "c3", "s", sql.NullFloat64{Float64: 9, Valid: true}))
	require.NoError(t, held.EndCall(ctx, "c4", "s", sql.NullFloat64{Float64: 4, Valid: true}))

	got, err := held.UsesOf(ctx, "oc-1", epoch)

	require.NoError(t, err)
	assert.ElementsMatch(t, []Use{{At: epoch, Cost: 1.5}, {At: epoch.Add(time.Hour)}}, got, "the calls of the login from the time on, and a call with no cost reads 0")
}

func TestSpend_ACallThatThisProcessStillRunsAndALoginWithNoCallsAreNotCounted(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runSpend_ACallThatThisProcessStillRunsAndALoginWithNoCallsAreNotCounted)
}

func runSpend_ACallThatThisProcessStillRunsAndALoginWithNoCallsAreNotCounted(t *testing.T, database config.Database) {
	t.Helper()

	held := openLedgerOn(t, database, t.TempDir())
	ctx := t.Context()

	require.NoError(t, held.StartCall(ctx, loginCall("c1", "oc-1", epoch)))

	running, err := held.UsesOf(ctx, "oc-1", epoch)

	require.NoError(t, err)
	assert.Empty(t, running, "the execution runs in this process, so the call that crosses the budget does not count against itself")

	none, err := held.UsesOf(ctx, "oc-9", epoch)

	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestSpend_AFailedReadOfTheCallsOfALoginNamesTheLogin(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	_, err := held.DB().ExecContext(t.Context(), `INSERT INTO spend (call, tree, run_id, step, session, item, pull_request, call_name, cost, at) VALUES ('bad', 't', 't', 1, '', '12', 0, 'n', NULL, 'not a time')`)
	require.NoError(t, err)

	_, err = held.DB().ExecContext(t.Context(), `INSERT INTO spend_login (call, login) VALUES ('bad', 'oc-1')`)
	require.NoError(t, err)

	_, err = held.UsesOf(t.Context(), "oc-1", epoch)

	require.ErrorContains(t, err, "read the calls of the login oc-1 in the ledger")

	require.NoError(t, held.Close())

	_, err = held.UsesOf(t.Context(), "oc-1", epoch)

	require.ErrorContains(t, err, "list the calls of the login oc-1 in the ledger")
}

func TestSpend_ACallWhoseLoginRowCannotBeWrittenLeavesNoSpendRow(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	_, err := held.DB().ExecContext(t.Context(), `INSERT INTO spend_login (call, login) VALUES ('c1', 'oc-9')`)
	require.NoError(t, err)

	require.ErrorContains(t, held.StartCall(t.Context(), loginCall("c1", "oc-1", epoch)), "record the agent call c1 in the ledger")

	var rows int

	require.NoError(t, held.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM spend WHERE call = 'c1'`).Scan(&rows))
	assert.Zero(t, rows, "the spend row rolls back with the login row")
}

func TestSpend_ACallOnAClosedLedgerIsNotRecorded(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	require.NoError(t, held.Close())

	require.ErrorContains(t, held.StartCall(t.Context(), loginCall("c1", "oc-1", epoch)), "record the agent call c1 in the ledger")
}

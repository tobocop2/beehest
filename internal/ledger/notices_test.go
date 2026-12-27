package ledger

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestNotices_ARowIsReplacedByALaterEndAndOnlyTheRowOfThatEndIsDropped(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runNotices_ARowIsReplacedByALaterEndAndOnlyTheRowOfThatEndIsDropped)
}

func runNotices_ARowIsReplacedByALaterEndAndOnlyTheRowOfThatEndIsDropped(t *testing.T, database config.Database) {
	t.Helper()

	ctx := t.Context()
	held := openLedgerOn(t, database, t.TempDir())
	first := Notice{Run: "item-12-r1", Project: "p", Item: "12", At: time.UnixMilli(1000)}
	other := Notice{Run: "round-main-r1-p1", Project: "p", Item: "round/main", Round: 1, At: time.UnixMilli(2000)}
	again := first
	again.At = time.UnixMilli(3000)

	for _, notice := range []Notice{first, other, again} {
		require.NoError(t, held.AddNotice(ctx, notice))
	}

	require.NoError(t, held.DropNotice(ctx, first), "the notice of the first end went out while the run ended again")

	got, err := held.Notices(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Notice{other, again}, got, "the oldest first")

	require.NoError(t, held.DropNotice(ctx, again))

	got, err = held.Notices(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Notice{other}, got)
}

func TestNotices_AFailedStatementNamesTheRun(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	_, err := held.DB().ExecContext(t.Context(), `DROP TABLE notices`)
	require.NoError(t, err)

	require.ErrorContains(t, held.AddNotice(t.Context(), Notice{Run: "r"}), "record the notice of run r in the ledger")
	require.ErrorContains(t, held.DropNotice(t.Context(), Notice{Run: "r"}), "delete the notice of run r in the ledger")

	_, err = held.Notices(t.Context())
	require.ErrorContains(t, err, "read the notices in the ledger")
}

func TestNotices_ARowThatDoesNotScanIsAnError(t *testing.T) {
	t.Parallel()

	held := openLedgerOn(t, config.Database{}, t.TempDir())
	_, err := held.DB().ExecContext(t.Context(), `INSERT INTO notices (run_id, project, item, round, at) VALUES ('r', 'p', '12', 'x', 0)`)
	require.NoError(t, err)

	_, err = held.Notices(t.Context())
	require.ErrorContains(t, err, "read the notices in the ledger")
}

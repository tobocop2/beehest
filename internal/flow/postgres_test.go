package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestNewEngine_APostgresAddressHoldsTheLedgerInThePostgresDatabaseAndMakesNoLedgerFile(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.Database = storetest.NewPostgres(t)

	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	_, err = os.Stat(filepath.Join(harness.opts.StateDir, "ledger.db"))
	require.ErrorIs(t, err, os.ErrNotExist, "the ledger is in Postgres")

	for _, table := range []string{"rounds", "round_items", "spend", "passes", "notices"} {
		assert.Zero(t, ledgerRows(t, engine.ledger.DB(), table), table)
	}

	var version int

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT version FROM beehest_schema WHERE store = 'ledger'`).Scan(&version))
	assert.Positive(t, version)
}

func TestClient_ARoundOnAPostgresLedgerIsOpenedThenClosedByTheClient(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.Database = storetest.NewPostgres(t)
	client := harness.client(t, testVersion)

	held, err := ledger.Open(t.Context(), harness.opts.Database, harness.opts.StateDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, held.Close()) })

	number, err := held.BeginRound(t.Context(), testRoundBase, testVersion, moduleVersions())
	require.NoError(t, err)

	open, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, number, open)

	closed, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, number, closed)

	_, err = client.OpenRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, testRoundBase, "the round is closed in Postgres, so the client finds no open round")
}

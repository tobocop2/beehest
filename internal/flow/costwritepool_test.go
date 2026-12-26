package flow

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestSpend_BlockedCostWritesLeaveTheWorkflowLibraryOfPostgresAConnection(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.Database = storetest.NewPostgres(t)
	engine := rig.h.engine(t)

	tx, err := engine.ledger.DB().BeginTx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
			assert.NoError(t, err)
		}
	})

	_, err = tx.ExecContext(t.Context(), `LOCK TABLE spend IN EXCLUSIVE MODE`)
	require.NoError(t, err)

	const writes = config.PoolSize

	done := make(chan error, writes)

	for i := range writes {
		go func() {
			id := fmt.Sprintf("blocked%d", i)
			done <- engine.ledger.StartCall(t.Context(), ledger.Call{ID: id, Tree: id, Run: id, Item: testItem, Name: "agent:a#1", At: time.Now()})
		}()
	}

	conn, err := pgx.Connect(t.Context(), rig.h.opts.Database.URL())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close(t.Context())) })
	require.Eventually(t, func() bool {
		var blocked int

		err := conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&blocked)

		return err == nil && blocked >= writes/2
	}, 10*time.Second, 10*time.Millisecond)

	listed := make(chan error, 1)

	go func() {
		_, err := engine.store().List(dbos.WithFilterWorkflowIDs("no-run"))
		listed <- err
	}()

	select {
	case err := <-listed:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		assert.Fail(t, "the query of the workflow library gets no connection")
	}

	require.NoError(t, tx.Rollback())

	for range writes {
		require.NoError(t, <-done)
	}
}

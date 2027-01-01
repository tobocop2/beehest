package flow

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// waitingForSchema counts the sessions that wait for the lock under which a store writes its schema.
const waitingForSchema = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND objid = 4131304 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`

func TestStartFailure_OnlyAStepThatFailsAfterTheStopCarriesTheStop(t *testing.T) {
	t.Parallel()

	stopped, stop := context.WithCancel(t.Context())
	stop()

	require.NoError(t, StartFailure(t.Context(), nil))
	require.NoError(t, StartFailure(stopped, nil), "a step that did not fail has no failure to mark")
	assert.NotErrorIs(t, StartFailure(t.Context(), errFake), ErrStartStopped)

	marked := StartFailure(stopped, errFake)
	require.ErrorIs(t, marked, ErrStartStopped)
	assert.ErrorIs(t, marked, errFake, "the failure of the step stays in the error")
}

func TestNewEngine_AStartThatWasStoppedCarriesTheStopAndTheNextStartGoesOn(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		h := newHarness(t)
		h.opts.Database = database

		stopped, stop := context.WithCancel(t.Context())
		stop()

		_, err := NewEngine(stopped, h.opts, h.deps())
		require.ErrorIs(t, err, ErrStartStopped)

		idleEngine(t, h)
	})
}

// Each case holds one step of the start at a lock of the database, and then stops the start there.
func TestNewEngine_AStopWhileAStepOfTheStartWaitsOnPostgresCarriesTheStopAndTheNextStartGoesOn(t *testing.T) {
	t.Parallel()

	schema := func(name string) func(*testing.T, *harness) (func(), string) {
		return func(t *testing.T, h *harness) (func(), string) {
			t.Helper()

			holder := session(t, h.opts.Database)
			execAll(t, holder, `DELETE FROM beehest.beehest_schema WHERE store = '`+name+`'`, `SELECT pg_advisory_lock(4131304)`)

			return func() { execAll(t, holder, `SELECT pg_advisory_unlock(4131304)`) }, waitingForSchema
		}
	}
	steps := map[string]func(*testing.T, *harness) (func(), string){
		"the open of the ledger": schema("ledger"),
		"the open of the inbox":  schema("inbox"),
		"the turn to make the workflow tables": func(t *testing.T, h *harness) (func(), string) {
			t.Helper()

			turn, _, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
			require.NoError(t, err)

			return func() { endMigrationTurn(t.Context(), turn) }, waitingTurns
		},
	}

	for name, hold := range steps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := postgresHarness(t)
			first, err := NewEngine(t.Context(), h.opts, h.deps())
			require.NoError(t, err)
			require.NoError(t, first.Shutdown(t.Context()))

			release, waiting := hold(t, h)
			watch := session(t, h.opts.Database)

			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			opts := h.opts
			opts.Database = sameDatabase(t, h.opts.Database)
			deps := h.deps()
			ended := make(chan error, 1)

			go func() {
				_, err := NewEngine(ctx, opts, deps)
				ended <- err
			}()

			soon(t, func() bool { return counted(t, watch, waiting) == 1 }, "the start waits at "+name)
			stop()
			require.ErrorIs(t, <-ended, ErrStartStopped)

			release()
			idleEngine(t, h)
		})
	}
}

func TestNewEngine_AStoreOfAnotherVersionIsAFailureAndNoStop(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		h := newHarness(t)
		h.opts.Database = database

		first, err := NewEngine(t.Context(), h.opts, h.deps())
		require.NoError(t, err)
		require.NoError(t, first.Shutdown(t.Context()))
		setInboxVersion(t, h, 99)

		_, err = NewEngine(t.Context(), h.opts, h.deps())
		require.ErrorContains(t, err, "schema version 99")
		assert.NotErrorIs(t, err, ErrStartStopped)
	})
}

// setInboxVersion gives the inbox of the harness another schema version, as a store of another build has.
func setInboxVersion(t *testing.T, h *harness, version int) {
	t.Helper()

	statement := "UPDATE beehest_schema SET version = " + strconv.Itoa(version) + " WHERE store = 'inbox'"

	if h.opts.Database.Postgres() {
		storetest.Exec(t, h.opts.Database, "UPDATE beehest.beehest_schema SET version = "+strconv.Itoa(version)+" WHERE store = 'inbox'")

		return
	}

	db, err := sql.Open("sqlite", filepath.Join(h.opts.StateDir, "inbox.db"))
	require.NoError(t, err)

	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.ExecContext(t.Context(), statement)
	require.NoError(t, err)
}

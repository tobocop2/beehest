package flow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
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
	require.NotErrorIs(t, StartFailure(t.Context(), errFake), ErrStartStopped)

	marked := StartFailure(stopped, errFake)
	require.ErrorIs(t, marked, ErrStartStopped)
	assert.ErrorIs(t, marked, errFake, "the failure of the step stays in the error")
}

func TestOnlyStartStopped_AnErrorBesideTheStoppedStepIsNotAStop(t *testing.T) {
	t.Parallel()

	stopped, stop := context.WithCancel(t.Context())
	stop()

	marked := StartFailure(stopped, errFake)
	cleanup := errors.New("remove engine.info: permission denied")

	cases := map[string]struct {
		err  error
		only bool
	}{
		"no error":                           {nil, false},
		"a failure with no stop":             {errFake, false},
		"a stopped step":                     {marked, true},
		"a stopped step in a wrapper":        {fmt.Errorf("open the state folder: %w", marked), true},
		"two stopped steps":                  {errors.Join(marked, marked), true},
		"a stopped step and a cleanup":       {errors.Join(marked, cleanup), false},
		"a wrapped stopped step and cleanup": {errors.Join(fmt.Errorf("open: %w", errors.Join(marked, cleanup)), nil), false},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, one.only, OnlyStartStopped(one.err))
		})
	}
}

func TestCutStopped_KeepsEachFailureThatIsNoStoppedStep(t *testing.T) {
	t.Parallel()

	stopped, stop := context.WithCancel(t.Context())
	stop()

	marked := StartFailure(stopped, errFake)
	cleanup := errors.New("remove engine.info: permission denied")

	cut, rest := CutStopped(errors.Join(fmt.Errorf("open: %w", marked), cleanup))
	assert.True(t, cut)
	require.EqualError(t, rest, cleanup.Error())

	cut, rest = CutStopped(fmt.Errorf("open: %w", errors.Join(marked, cleanup)))
	assert.True(t, cut)
	require.EqualError(t, rest, cleanup.Error())

	both := errors.Join(errFake, cleanup)
	cut, rest = CutStopped(both)
	assert.False(t, cut)
	assert.Equal(t, both, rest, "an error with no stopped step stays as it is")
}

func TestGiveUpStores_AStopThatArrivesDuringTheReleaseDoesNotMarkTheFailure(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	ours, theirs := net.Pipe()
	defer func() { require.NoError(t, theirs.Close()) }()

	go func() { _, _ = io.Copy(io.Discard, theirs) }() //nolint:errcheck // the copy ends with the pipe, so its error says only that

	ended := make(chan struct{})
	close(ended)

	// The release of this lock stops the start.
	lock := &engineLock{stop: stop, done: ended, hold: &heldSession{conn: ours, ended: ended}}

	err := giveUpStores(ctx, lock, errFake)

	require.Error(t, ctx.Err(), "the stop arrived during the release")
	require.ErrorIs(t, err, errFake)
	assert.NotErrorIs(t, err, ErrStartStopped)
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
		assert.True(t, OnlyStartStopped(err), "the cleanup did not fail: %v", err)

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
			failure := <-ended
			require.ErrorIs(t, failure, ErrStartStopped)
			assert.True(t, OnlyStartStopped(failure), "the cleanup did not fail: %v", failure)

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

	if h.opts.Database.Postgres() {
		storetest.Exec(t, h.opts.Database, "UPDATE beehest.beehest_schema SET version = $1 WHERE store = 'inbox'", version)

		return
	}

	db, err := sql.Open("sqlite", filepath.Join(h.opts.StateDir, "inbox.db"))
	require.NoError(t, err)

	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.ExecContext(t.Context(), "UPDATE beehest_schema SET version = ? WHERE store = 'inbox'", version)
	require.NoError(t, err)
}

package flow

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// deadWord is the password of deadAddress. No message may hold it.
const deadWord = "topsecret"

// deadAddress is a Postgres address that no server answers, with a password that no message may hold.
func deadAddress() string {
	address := url.URL{Scheme: "postgres", User: url.UserPassword("beehest", deadWord), Host: "127.0.0.1:1", Path: "/none"}

	return address.String()
}

// postgresHarness is a harness whose state lives in a new Postgres database, with a state folder that holds no database file of the library.
func postgresHarness(t *testing.T) *harness {
	t.Helper()

	h := newHarness(t)
	h.opts.Database = storetest.NewPostgres(t)
	h.fresh(t)

	return h
}

// sameDatabase returns a Database with the address of database and a pool of its own, as a second process has.
func sameDatabase(t *testing.T, database config.Database) config.Database {
	t.Helper()

	again, err := config.ParseDatabase(database.URL())
	require.NoError(t, err)
	t.Cleanup(again.Close)

	return again
}

func tableCount(t *testing.T, engine *Engine, schema, table string) int {
	t.Helper()

	var count int

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2`, schema, table).Scan(&count))

	return count
}

func TestNewEngine_APostgresDatabaseHoldsTheRunsAndTheLedgerAndTheStateFolderHoldsNoDatabaseFile(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	engine := engineOn(t, h, h.deps())

	assert.Equal(t, 1, tableCount(t, engine, "dbos", "workflow_status"), "the runs are in the schema dbos")
	assert.Equal(t, 1, tableCount(t, engine, "beehest", "rounds"), "the ledger is in the schema beehest")

	entries, err := os.ReadDir(h.opts.StateDir)
	require.NoError(t, err)

	for _, entry := range entries {
		assert.NotContains(t, []string{databaseFile, "ledger.db", "local.db"}, entry.Name())
	}
}

func TestNewEngine_ASecondEngineOnOnePostgresDatabaseIsRefusedUntilTheFirstStops(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	first := engineOn(t, h, h.deps())

	other := h.opts
	other.StateDir = t.TempDir() + "/state"
	other.Database = sameDatabase(t, h.opts.Database)

	_, err := NewEngine(t.Context(), other, h.deps())

	require.ErrorContains(t, err, "another engine holds this database at "+h.opts.Database.Host())
	assert.NotContains(t, err.Error(), h.opts.Database.URL(), "the refusal names the host and never the address")

	require.NoError(t, first.Shutdown())

	other.Database = sameDatabase(t, h.opts.Database)
	second, err := NewEngine(t.Context(), other, h.deps())
	require.NoError(t, err, "the lock is free after the first engine stopped")
	require.NoError(t, second.Shutdown())
}

func TestNewEngine_AServerThatDoesNotAnswerIsRefusedWithItsHostAndNotItsPassword(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	database, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)

	h.opts.Database = database

	_, err = NewEngine(t.Context(), h.opts, h.deps())

	require.ErrorContains(t, err, "cannot reach the database at 127.0.0.1")
	assert.NotContains(t, err.Error(), deadWord)
}

func TestOpenClient_AServerThatDoesNotAnswerIsRefusedWithItsHostAndNotItsPassword(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	database, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)

	h.opts.Database = database

	_, err = OpenClient(t.Context(), h.opts, ReleaseDeps{})

	require.ErrorContains(t, err, "cannot reach the database at 127.0.0.1")
	assert.NotContains(t, err.Error(), deadWord)
}

func TestNewEngine_ADatabaseWhoseLibraryTablesCannotBeMadeIsRefusedAndTheLockIsReleased(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	storetest.Exec(t, h.opts.Database, `CREATE SCHEMA dbos`)
	storetest.Exec(t, h.opts.Database, `CREATE TABLE dbos.dbos_migrations (broken INTEGER)`)

	_, err := NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorContains(t, err, "cannot make the workflow tables in the database at "+h.opts.Database.Host())

	release, err := holdDatabase(t.Context(), sameDatabase(t, h.opts.Database))
	require.NoError(t, err, "the failed engine gave up its lock")
	require.NoError(t, release())

	_, err = h.opts.Database.Pool(t.Context())
	require.Error(t, err, "the refused engine closed the pool of the database")

	opts := h.opts
	opts.Database = sameDatabase(t, h.opts.Database)

	_, err = OpenClient(t.Context(), opts, ReleaseDeps{})
	require.ErrorContains(t, err, "cannot make the workflow tables in the database at "+h.opts.Database.Host())

	_, err = opts.Database.Pool(t.Context())
	require.Error(t, err, "the refused client closed the pool of the database")
}

func TestShutdown_APostgresEngineAndAPostgresClientCloseThePoolOfTheDatabase(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	engine := engineOn(t, h, h.deps())

	enginePool, err := h.opts.Database.Pool(t.Context())
	require.NoError(t, err)
	require.NoError(t, enginePool.Ping(t.Context()))
	require.NoError(t, engine.Shutdown())
	require.Error(t, enginePool.Ping(t.Context()), "the engine closed the pool when it stopped")

	opts := h.opts
	opts.Database = sameDatabase(t, h.opts.Database)

	client, err := OpenClient(t.Context(), opts, ReleaseDeps{})
	require.NoError(t, err)

	clientPool, err := opts.Database.Pool(t.Context())
	require.NoError(t, err)
	require.NoError(t, clientPool.Ping(t.Context()))
	require.NoError(t, client.Close())
	require.Error(t, clientPool.Ping(t.Context()), "the client closed the pool when it closed")
}

func TestHoldDatabase_SQLiteHasNoLockToTake(t *testing.T) {
	t.Parallel()

	release, err := holdDatabase(t.Context(), config.Database{})
	require.NoError(t, err)
	require.NoError(t, release())
}

func TestPlaces_APlaceThatAPersonSetIsKeptByTheWriteOfTheRulesOnEachBackend(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, runPlaces_APlaceThatAPersonSetIsKeptByTheWriteOfTheRules)
}

func runPlaces_APlaceThatAPersonSetIsKeptByTheWriteOfTheRules(t *testing.T, database config.Database) {
	t.Helper()

	h := newHarness(t)
	h.opts.Database = database

	if database.Postgres() {
		h.fresh(t)
	}

	_, _, engine, _ := blockedProjectOn(t, h)

	marked := queuedGate(t, engine, ExclusiveInput{Kind: kindGate, Project: testProject, Item: "12"}, priorityNormal)
	free := queuedGate(t, engine, ExclusiveInput{Kind: kindGate, Project: testProject, Item: "13"}, priorityNormal)

	moved, err := writePlaces(engine.database, engine.dir, true, map[string]placeWrite{marked: {place: priorityP0}})
	require.NoError(t, err)
	assert.True(t, moved)

	_, err = writePlaces(engine.database, engine.dir, false, map[string]placeWrite{marked: {place: priorityPersonWaits}, free: {place: priorityPersonWaits}})
	require.NoError(t, err)

	assert.Equal(t, int(priorityP0), placeOfRun(t, engine, marked), "the place that a person set stays")
	assert.Equal(t, int(priorityPersonWaits), placeOfRun(t, engine, free), "a run that nobody marked takes the place of the rules")
}

func TestWritePlaces_ADatabaseWhosePoolIsClosedRefusesTheWrite(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)

	database.Close()

	_, err = writePlaces(database, t.TempDir(), true, map[string]placeWrite{"run": {place: priorityP0}})

	require.ErrorContains(t, err, "write the place of a queued run")
	require.ErrorContains(t, err, "cannot reach the database at 127.0.0.1")
	assert.NotContains(t, err.Error(), deadWord)
}

func TestOpenClient_APostgresClientListsTheRunsAndSetsThePlaceOfAGateThroughThePool(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	_, _, engine, _ := blockedProjectOn(t, h)

	gate := queuedGate(t, engine, ExclusiveInput{Kind: kindGate, Project: testProject, Item: "12", Severity: string(model.SeverityP1)}, priorityNormal)

	opts := h.opts
	opts.Database = sameDatabase(t, h.opts.Database)

	client, err := OpenClient(t.Context(), opts, ReleaseDeps{Clock: clock{Release: time.Second}})
	require.NoError(t, err)

	_, err = client.Status()
	require.NoError(t, err)

	require.NoError(t, client.SetGatePriority("12", "P0"))
	assert.Equal(t, int(priorityP0), placeOfRun(t, engine, gate))
	require.NoError(t, client.Close())
}

func TestNewEngine_APostgresEngineRunsTheLibraryOnThePoolOfTheDatabase(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	engineOn(t, h, h.deps())

	text, err := os.ReadFile(filepath.Join(h.opts.StateDir, logFileName))
	require.NoError(t, err)

	assert.Contains(t, string(text), "Using custom database connection pool", "the library says that it runs on the pool that it was given, and not on one of its own")
}

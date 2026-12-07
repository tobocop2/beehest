package storetest

import (
	"context"
	"fmt"
	"net/url"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// recorderT is a scratch that keeps its calls and stops the way testing.T does: Skipf and Fatalf end the goroutine that run started.
type recorderT struct {
	skips    []string
	fatals   []string
	cleanups []func()
}

func (*recorderT) Helper() {}

func (r *recorderT) Skipf(format string, args ...any) {
	r.skips = append(r.skips, fmt.Sprintf(format, args...))

	runtime.Goexit()
}

func (r *recorderT) Fatalf(format string, args ...any) {
	r.fatals = append(r.fatals, fmt.Sprintf(format, args...))

	runtime.Goexit()
}

func (r *recorderT) Cleanup(fn func()) { r.cleanups = append(r.cleanups, fn) }

func (*recorderT) Name() string { return "TestRecorded" }

func (*recorderT) Context() context.Context { return context.Background() }

// run calls fn in a goroutine of its own and returns when fn returns or stops the recorder.
func (*recorderT) run(fn func()) {
	done := make(chan struct{})

	go func() {
		defer close(done)

		fn()
	}()

	<-done
}

// serverOf returns the address of the Postgres server of the gate, or skips the test when there is none.
func serverOf(t *testing.T) string {
	t.Helper()

	raw := config.ProcessEnv()[PostgresVariable]
	if raw == "" {
		t.Skipf("%s is not set, so this test of a real server is skipped", PostgresVariable)
	}

	return raw
}

func TestOnEachBackend_RunsTheTestOnceAsSqliteWithTheZeroDatabaseAndOnceAsPostgresWithANewOne(t *testing.T) {
	t.Parallel()

	serverOf(t)

	var (
		mu    sync.Mutex
		found = map[string]bool{}
	)

	t.Run("outer", func(t *testing.T) {
		t.Parallel()

		OnEachBackend(t, func(t *testing.T, database config.Database) {
			t.Helper()

			mu.Lock()
			defer mu.Unlock()

			found[t.Name()] = database.Postgres()
		})

		// The two backend subtests do not call t.Parallel, so both have finished when OnEachBackend returns.
		mu.Lock()
		defer mu.Unlock()

		assert.Equal(t, map[string]bool{
			"TestOnEachBackend_RunsTheTestOnceAsSqliteWithTheZeroDatabaseAndOnceAsPostgresWithANewOne/outer/sqlite":   false,
			"TestOnEachBackend_RunsTheTestOnceAsSqliteWithTheZeroDatabaseAndOnceAsPostgresWithANewOne/outer/postgres": true,
		}, found)
	})
}

func TestOnEachBackend_APostgresSubtestGetsANewDatabaseThatExecRunsAStatementOn(t *testing.T) {
	t.Parallel()

	serverOf(t)

	t.Run("outer", func(t *testing.T) {
		t.Parallel()

		OnEachBackend(t, func(t *testing.T, database config.Database) {
			t.Helper()

			if !database.Postgres() {
				return
			}

			Exec(t, database, `CREATE TABLE made_by_exec (id BIGINT NOT NULL)`)
			Exec(t, database, `INSERT INTO made_by_exec (id) VALUES ($1)`, 7)
		})
	})
}

func TestNewPostgres_GivesANewPostgresDatabaseForATestThatHoldsOnlyForPostgres(t *testing.T) {
	t.Parallel()

	serverOf(t)

	database := NewPostgres(t)

	require.True(t, database.Postgres())
	Exec(t, database, `CREATE TABLE made_by_new_postgres (id BIGINT NOT NULL)`)
}

func TestNewPostgresFor_GivesAHolderThatIsNotATestingTANewDatabaseThatItsCleanupDrops(t *testing.T) {
	t.Parallel()

	serverOf(t)

	rec := &recorderT{}

	var made config.Database

	rec.run(func() { made = NewPostgresFor(rec) })

	require.Empty(t, rec.fatals)
	require.True(t, made.Postgres())
	Exec(t, made, `CREATE TABLE made_by_new_postgres_for (id BIGINT NOT NULL)`)
	require.Len(t, rec.cleanups, 1)

	rec.run(rec.cleanups[0])
	require.Empty(t, rec.fatals, "the cleanup runs")

	rec.run(func() { execOn(rec, made, "SELECT 1", nil) })
	assert.Len(t, rec.fatals, 1, "the database is gone after the cleanup")
}

func TestDatabaseOn_ASetVariableThatNamesNoServerSkipsTheTestWithALineThatNamesTheVariable(t *testing.T) {
	t.Parallel()

	rec := &recorderT{}
	rec.run(func() { databaseOn(rec, map[string]string{}) })

	require.Len(t, rec.skips, 1)
	assert.Contains(t, rec.skips[0], PostgresVariable)
	assert.Contains(t, rec.skips[0], "TestRecorded")
	assert.Empty(t, rec.fatals)
}

func TestDatabaseOn_AnAddressThatIsNotPostgresFailsTheTestAndNamesTheVariable(t *testing.T) {
	t.Parallel()

	rec := &recorderT{}
	address := url.URL{Scheme: "mysql", User: url.UserPassword("user", "hunter2"), Host: "host", Path: "/db"}
	rec.run(func() { databaseOn(rec, map[string]string{PostgresVariable: address.String()}) })

	require.Len(t, rec.fatals, 1)
	assert.Contains(t, rec.fatals[0], PostgresVariable)
	assert.NotContains(t, rec.fatals[0], "hunter2")
}

func TestExecOn_AnAddressThatPgxRefusesFailsTheTestWithoutThePassword(t *testing.T) {
	t.Parallel()

	address := url.URL{Scheme: "postgres", User: url.UserPassword("user", "hunter2"), Host: "127.0.0.1", Path: "/db", RawQuery: "sslmode=bogus"}

	database, err := config.ParseDatabase(address.String())
	require.NoError(t, err)

	rec := &recorderT{}
	rec.run(func() { execOn(rec, database, "SELECT 1", nil) })

	require.Len(t, rec.fatals, 1)
	assert.Contains(t, rec.fatals[0], "127.0.0.1")
	assert.NotContains(t, rec.fatals[0], "hunter2")
}

func TestExecOn_AServerThatDoesNotAnswerFailsTheTestAndNamesItsHostAndNotThePassword(t *testing.T) {
	t.Parallel()

	address := url.URL{Scheme: "postgres", User: url.UserPassword("user", "hunter2"), Host: "127.0.0.1:1", Path: "/db"}

	database, err := config.ParseDatabase(address.String())
	require.NoError(t, err)

	rec := &recorderT{}
	rec.run(func() { execOn(rec, database, "SELECT 1", nil) })

	require.Len(t, rec.fatals, 1)
	assert.Contains(t, rec.fatals[0], "127.0.0.1")
	assert.NotContains(t, rec.fatals[0], "hunter2")
}

func TestDatabaseOn_MakesADatabaseThatTheCleanupDropsAndAStatementThatFailsFailsTheTest(t *testing.T) {
	t.Parallel()

	env := map[string]string{PostgresVariable: serverOf(t)}
	rec := &recorderT{}

	var made config.Database

	rec.run(func() { made = databaseOn(rec, env) })
	require.Empty(t, rec.fatals)
	require.True(t, made.Postgres())
	require.Contains(t, made.URL(), "/beehest_test_")

	rec.run(func() { execOn(rec, made, "CREATE TABLE made (x BIGINT)", nil) })
	require.Empty(t, rec.fatals, "the new database takes statements")

	rec.run(func() { execOn(rec, made, "CREATE TABLE made (x BIGINT)", nil) })
	require.Len(t, rec.fatals, 1, "a statement that fails fails the test")
	assert.Contains(t, rec.fatals[0], "CREATE TABLE made")

	require.Len(t, rec.cleanups, 1)
	rec.cleanups[0]()
	require.Len(t, rec.fatals, 1, "the drop works")

	rec.run(func() { execOn(rec, made, "SELECT 1", nil) })
	require.Len(t, rec.fatals, 2, "the database is gone")
}

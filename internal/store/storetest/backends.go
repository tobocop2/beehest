package storetest

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/tobocop2/beehest/internal/config"
)

// PostgresVariable names the environment variable that holds the address of the Postgres server that the store tests use.
// The role in the address must make and drop databases. The gate sets the variable, so the gate never skips a Postgres run.
const PostgresVariable = "BEEHEST_TEST_POSTGRES"

// The names of the two backends. A subtest of OnEachBackend has one of them as its name.
const (
	SQLite   = "sqlite"
	Postgres = "postgres"
)

// Scratch is the part of testing.T that the makers of a scratch database use. A test of these makers passes a recorder, and a script of the e2e harness passes its own.
type Scratch interface {
	Helper()
	Skipf(format string, args ...any)
	Fatalf(format string, args ...any)
	Cleanup(func())
	Name() string
	Context() context.Context
}

// OnEachBackend runs test as a subtest named sqlite with the zero Database, and as a subtest named postgres with a new database on the server.
// The postgres subtest is skipped when no server is set.
func OnEachBackend(t *testing.T, test func(t *testing.T, database config.Database)) {
	t.Helper()

	t.Run(SQLite, func(t *testing.T) { test(t, config.Database{}) })
	t.Run(Postgres, func(t *testing.T) { test(t, databaseOn(t, config.ProcessEnv())) })
}

// NewPostgres returns a new empty database on the Postgres server, for a test that holds only for Postgres. The test is skipped when no server is set.
func NewPostgres(t *testing.T) config.Database {
	t.Helper()

	return databaseOn(t, config.ProcessEnv())
}

// NewPostgresFor returns a new empty database on the Postgres server, for a holder of Scratch that is not a testing.T, such as a script of the e2e harness.
// The holder is stopped, with a line that names the variable, when no server is set.
func NewPostgresFor(t Scratch) config.Database {
	t.Helper()

	return databaseOn(t, config.ProcessEnv())
}

// Exec runs one statement on the database as the role of its address, with no schema in the search path. It fails the test when the statement fails.
func Exec(t *testing.T, database config.Database, statement string, args ...any) {
	t.Helper()

	execOn(t, database, statement, args)
}

// databaseOn makes a database on the server that env names and drops it when the test ends. It skips the test, with a line that names the variable, when env names no server.
func databaseOn(t Scratch, env map[string]string) config.Database {
	t.Helper()

	server := parseServer(t, env[PostgresVariable])
	name := "beehest_test_" + strings.ToLower(rand.Text())

	execOn(t, server, "CREATE DATABASE "+name, nil)
	database := server.Named(name)

	t.Cleanup(func() {
		database.Close()
		execOn(t, server, "DROP DATABASE "+name+" WITH (FORCE)", nil)
	})

	return database
}

// parseServer reads the address of the server. An empty address skips the test, with a line that names the variable.
func parseServer(t Scratch, raw string) config.Database {
	t.Helper()

	if raw == "" {
		t.Skipf("%s is not set, so the Postgres run of %s is skipped", PostgresVariable, t.Name())
	}

	server, err := config.ParseDatabase(raw)
	if err != nil {
		t.Fatalf("%s: %v", PostgresVariable, err)
	}

	return server
}

// execOn runs the statement. The context of the test ends before its cleanups run, so the statement runs on a context that keeps going.
func execOn(t Scratch, database config.Database, statement string, args []any) {
	t.Helper()

	conn, err := pgx.ParseConfig(database.URL())
	if err != nil {
		t.Fatalf("read the address of %s: %s", database.Host(), database.Redact(err.Error()))
	}

	db := stdlib.OpenDB(*conn)
	defer func() { _ = db.Close() }()

	if _, err = db.ExecContext(context.WithoutCancel(t.Context()), statement, args...); err != nil {
		t.Fatalf("run %q on %s: %s", statement, database.Host(), database.Redact(err.Error()))
	}
}

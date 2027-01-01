package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/rogpeppe/go-internal/testscript"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// e2eForgetInbox takes the version of the inbox out of a store, so that its next open writes the store again.
	e2eForgetInbox = `DELETE FROM beehest_schema WHERE store = 'inbox'`
	// e2eForgetHeader takes the version out of the SQLite header too: an open refuses a file that has it there and not in the table.
	e2eForgetHeader = `PRAGMA user_version = 0`
	// e2eSchemaLock is the advisory lock that an open of a Postgres store takes before it writes: schemaLockKey of the store package.
	e2eSchemaLock = 4_131_304
	// e2eSchemaWaiters counts the sessions that wait for that lock in this database.
	e2eSchemaWaiters = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objid = $1::bigint AND NOT granted ` +
		`AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	// e2eSettle is the time that a start on SQLite gets to reach the open of the inbox, which no other process can see.
	e2eSettle = 2 * time.Second
)

// e2eInboxKey is the key of the hold of a script on its inbox.
type e2eInboxKey struct{}

// e2eInbox is the hold of a script on its inbox: the database and the one connection that holds the lock.
type e2eInbox struct {
	db   *sql.DB
	conn *sql.Conn
}

func (h *e2eInbox) release() error {
	if h.db == nil {
		return nil
	}

	err := errors.Join(h.conn.Close(), h.db.Close())
	h.db, h.conn = nil, nil

	return err
}

// cmdInboxHold is "inboxhold": the next open of the inbox, of a state folder that had an engine, waits until "inboxrelease".
// On Postgres it holds the lock that the open takes to write the store. On SQLite it holds the write lock of inbox.db.
func cmdInboxHold(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 0 {
		ts.Fatalf("usage: inboxhold")
	}

	held, ok := ts.Value(e2eInboxKey{}).(*e2eInbox)
	if !ok || held.db != nil {
		ts.Fatalf("inboxhold: the script holds its inbox already")
	}

	ctx := context.Background()
	db := e2eInboxDatabase(ts)

	conn, err := db.Conn(ctx)
	ts.Check(err)

	held.db, held.conn = db, conn
	ts.Defer(func() {
		if err := held.release(); err != nil {
			ts.Logf("inboxhold: %v", err)
		}
	})

	_, err = conn.ExecContext(ctx, e2eForgetInbox)
	ts.Check(err)

	hold, values := "SELECT pg_advisory_lock($1::bigint)", []any{e2eSchemaLock}

	if ts.Getenv(e2eDatabaseVariable) == "" {
		_, err = conn.ExecContext(ctx, e2eForgetHeader)
		ts.Check(err)

		hold, values = "BEGIN IMMEDIATE", nil
	}

	_, err = conn.ExecContext(ctx, hold, values...)
	ts.Check(err)
}

// cmdInboxWait is "inboxwait": it waits until the engine that started is at the open of the inbox that the script holds.
// On Postgres the server shows the wait. On SQLite it waits for the engine to take the state folder, and then for e2eSettle.
func cmdInboxWait(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 0 {
		ts.Fatalf("usage: inboxwait")
	}

	held, ok := ts.Value(e2eInboxKey{}).(*e2eInbox)
	if !ok || held.db == nil {
		ts.Fatalf("inboxwait: the script does not hold its inbox")
	}

	if ts.Getenv(e2eDatabaseVariable) == "" {
		info := filepath.Join(ts.Getenv("BEEHEST_STATE_DIR"), "engine.info")
		e2eRunWait(ts, neg, e2eWaitingFor(ts, "an engine to take the state folder", func() bool {
			_, err := os.Stat(info)

			return err == nil
		}))
		time.Sleep(e2eSettle)

		return
	}

	e2eRunWait(ts, neg, e2eWaitingFor(ts, "an open of a store to wait for the schema lock", func() bool {
		var waiters int

		err := held.conn.QueryRowContext(context.Background(), e2eSchemaWaiters, e2eSchemaLock).Scan(&waiters)

		return err == nil && waiters > 0
	}))
}

// cmdInboxRelease is "inboxrelease": it ends the hold of "inboxhold".
func cmdInboxRelease(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 0 {
		ts.Fatalf("usage: inboxrelease")
	}

	held, ok := ts.Value(e2eInboxKey{}).(*e2eInbox)
	if !ok || held.db == nil {
		ts.Fatalf("inboxrelease: the script does not hold its inbox")
	}

	ts.Check(held.release())
}

// e2eInboxDatabase opens the database that holds the inbox of the script.
func e2eInboxDatabase(ts *testscript.TestScript) *sql.DB {
	address := ts.Getenv(e2eDatabaseVariable)
	if address == "" {
		db, err := sql.Open("sqlite", filepath.Join(ts.Getenv("BEEHEST_STATE_DIR"), "inbox.db"))
		ts.Check(err)

		return db
	}

	database, err := config.ParseDatabase(address)
	ts.Check(err)

	settings, err := pgx.ParseConfig(database.URL())
	ts.Check(err)

	settings.RuntimeParams["search_path"] = config.PostgresSchema

	return stdlib.OpenDB(*settings)
}

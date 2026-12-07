package flow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// engineLockKey is the key of the advisory lock that one engine holds on a Postgres database for as long as it runs. The schema lock of the stores has another key.
	engineLockKey = 4_131_305
	// tryEngineLock takes the session lock when it is free and says whether it did.
	tryEngineLock = `SELECT pg_try_advisory_lock($1)`
)

// holdDatabase takes the engine lock of the database and returns the call that releases it. The lock lives on one connection of its own, outside the pool,
// so it is held while the pool is busy, and the server frees it when this process dies. A SQLite database has no lock to take: the lock of the state folder serves it.
// A server that does not answer, and a lock that another engine holds, are refused with the host and never the password.
func holdDatabase(ctx context.Context, database config.Database) (func() error, error) {
	if !database.Postgres() {
		return func() error { return nil }, nil
	}

	conn, free, err := tryLock(ctx, database)
	release := func() error { return closeConn(ctx, conn) }

	switch {
	case err != nil:
		return nil, errors.Join(unreached(database, err), release())
	case !free:
		return nil, errors.Join(fmt.Errorf("another engine holds this database at %s. Stop that engine, or point this one at another database", database.Host()), release())
	}

	return release, nil
}

// tryLock connects to the server and asks for the lock. The connection is nil when the connect failed. It stays open when the lock is not free, and the caller closes it.
func tryLock(ctx context.Context, database config.Database) (*pgx.Conn, bool, error) {
	var free bool

	conn, err := pgx.Connect(ctx, database.URL())
	if err == nil {
		err = conn.QueryRow(ctx, tryEngineLock, engineLockKey).Scan(&free)
	}

	return conn, free, err
}

// closeConn closes a connection that the connect may not have made. Closing the connection frees the session lock.
func closeConn(ctx context.Context, conn *pgx.Conn) error {
	if conn == nil {
		return nil
	}

	return conn.Close(context.WithoutCancel(ctx))
}

// unreached is the refusal for a server that did not answer. It names the host and the cause of the driver with the password taken out.
func unreached(database config.Database, err error) error {
	return fmt.Errorf("cannot reach the database at %s: %s. Check that the server runs and that the address is right", database.Host(), database.Redact(err.Error()))
}

// engineConfig is the setup of the workflow engine for one state folder. On Postgres the engine migrates the tables of the workflow library first, because the library
// migrates only a database that it opens itself, and then hands the library the pool that every store of the database shares.
func engineConfig(ctx context.Context, opts Options, state store, logger *slog.Logger) (dbos.Config, error) {
	setup := dbos.Config{
		AppName:            appName,
		Logger:             logger,
		ApplicationVersion: applicationVersion(opts.Version),
		ExecutorID:         executorName,
	}

	if !opts.Database.Postgres() {
		setup.DatabaseURL = state.url

		return setup, nil
	}

	pool, err := sharedPool(ctx, opts.Database, logger)
	setup.SystemDBPool = pool

	return setup, err
}

// clientConfig is the setup of the workflow client for one state folder. It migrates the tables of the workflow library, so a first status on a new store lists no runs.
func clientConfig(ctx context.Context, database config.Database, state store, logger *slog.Logger) (dbos.ClientConfig, error) {
	setup := dbos.ClientConfig{AppName: appName, Logger: logger}

	if !database.Postgres() {
		setup.DatabaseURL = state.url

		return setup, dbos.Migrate(ctx, state.url, dbos.WithMigrateLogger(logger))
	}

	pool, err := sharedPool(ctx, database, logger)
	setup.SystemDBPool = pool

	return setup, err
}

// sharedPool migrates the tables of the workflow library in the Postgres database and returns the one pool of the database.
// It asks the server first: the migration of the library tries again for as long as the server stays down, so it never runs against a server that does not answer.
func sharedPool(ctx context.Context, database config.Database, logger *slog.Logger) (*pgxpool.Pool, error) {
	pool, err := database.Pool(ctx)
	if err == nil {
		err = pool.Ping(ctx)
	}

	if err != nil {
		return nil, unreached(database, err)
	}

	if err = dbos.Migrate(ctx, database.URL(), dbos.WithMigrateLogger(logger)); err != nil {
		return nil, fmt.Errorf("cannot make the workflow tables in the database at %s: %s", database.Host(), database.Redact(err.Error()))
	}

	return pool, nil
}

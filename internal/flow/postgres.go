package flow

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tobocop2/beehest/internal/config"
)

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

package flow

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// migrationLockKey is the key of the advisory lock that lets one process at a time make the tables of the workflow library.
	// It is not the key of the stores: an opener waits for that lock inside a statement, and an index build of the library waits for every such statement.
	migrationLockKey = 4_131_306
	// openMigrationTurn begins the transaction of one try. It is read committed, so between two statements it holds no snapshot that an index build waits for,
	// and no idle limit of the server ends it while the tables are made.
	openMigrationTurn = `BEGIN ISOLATION LEVEL READ COMMITTED; SET LOCAL idle_in_transaction_session_timeout = 0`
	// tryMigrationLock takes the lock until the transaction ends, or answers false at once. A statement that waited for the lock would hold the snapshot that the index build of the holder waits for.
	tryMigrationLock = `SELECT pg_try_advisory_xact_lock(`
	// noIndexWork ends the try: the answer is yes only while no index of the library is built or dropped. The server goes on with such a statement after its
	// command died, and the migration of the next command would drop the index under it. The progress view lists a build from before its index exists.
	// A drop has no such view: it holds this lock on the index, which VACUUM and ANALYZE take on tables only.
	noIndexWork = `) AND NOT EXISTS (SELECT FROM pg_stat_progress_create_index p JOIN pg_class c ON c.oid = p.relid JOIN pg_namespace n ON n.oid = c.relnamespace ` +
		`WHERE p.datname = current_database() AND n.nspname = 'dbos') ` +
		`AND NOT EXISTS (SELECT FROM pg_locks l JOIN pg_database d ON d.oid = l.database JOIN pg_class c ON c.oid = l.relation JOIN pg_namespace n ON n.oid = c.relnamespace ` +
		`WHERE d.datname = current_database() AND n.nspname = 'dbos' AND c.relkind = 'i' AND l.mode = 'ShareUpdateExclusiveLock')`
	// dropMigrationTurn ends the transaction of a try that got no lock.
	dropMigrationTurn = `ROLLBACK`
	// migrationPause is the time between two tries for the lock.
	migrationPause = 100 * time.Millisecond
	// migrationNotice is the wait after which a command says what it waits for.
	migrationNotice = 3 * time.Second
	// migrationBlocker is what a command that waits for its turn waits for.
	migrationBlocker = "another beehest command, or an index build in the database, before the workflow tables are made"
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

	pool, err := sharedPool(ctx, opts.Database, logger, opts.Progress)
	setup.SystemDBPool = pool

	return setup, err
}

// clientConfig is the setup of the workflow client for one state folder. It migrates the tables of the workflow library, so a first status on a new store lists no runs.
func clientConfig(ctx context.Context, database config.Database, state store, logger *slog.Logger, terminal io.Writer) (dbos.ClientConfig, error) {
	setup := dbos.ClientConfig{AppName: appName, Logger: logger}

	if !database.Postgres() {
		setup.DatabaseURL = state.url

		return setup, dbos.Migrate(ctx, state.url, dbos.WithMigrateLogger(logger))
	}

	pool, err := sharedPool(ctx, database, logger, terminal)
	setup.SystemDBPool = pool

	return setup, err
}

// sharedPool migrates the tables of the workflow library in the Postgres database and returns the one pool of the database.
// It asks the server first: the migration of the library tries again for as long as the server stays down, so it never runs against a server that does not answer.
func sharedPool(ctx context.Context, database config.Database, logger *slog.Logger, terminal io.Writer) (*pgxpool.Pool, error) {
	pool, err := database.Pool(ctx)
	if err == nil {
		err = pool.Ping(ctx)
	}

	if err != nil {
		return nil, unreached(database, err)
	}

	if err = migrateInTurn(ctx, pool, database, logger, terminal); err != nil {
		return nil, fmt.Errorf("cannot make the workflow tables in the database at %s: %s", database.Host(), database.Redact(err.Error()))
	}

	return pool, nil
}

// migrateInTurn migrates the tables of the workflow library while no other process does: the library takes no lock between processes.
func migrateInTurn(ctx context.Context, pool *pgxpool.Pool, database config.Database, logger *slog.Logger, terminal io.Writer) error {
	turn, err := takeMigrationTurn(ctx, pool, terminal)
	if err != nil {
		return err
	}

	defer endMigrationTurn(ctx, turn)

	return dbos.Migrate(ctx, database.URL(), dbos.WithMigrateLogger(logger))
}

// takeMigrationTurn waits for the migration lock and returns the connection that holds it. The server frees the lock when the connection ends.
// The connection takes the settings of the pool: the address can hold settings of a pool, and a server refuses a connection that sends them.
func takeMigrationTurn(ctx context.Context, pool *pgxpool.Pool, terminal io.Writer) (*pgx.Conn, error) {
	turn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return nil, err
	}

	if _, err = turn.Exec(ctx, freeWhenDead); err == nil {
		err = waitForTurn(ctx, turn, terminal)
	}

	if err != nil {
		endMigrationTurn(ctx, turn)

		return nil, err
	}

	return turn, nil
}

// waitForTurn tries for the lock until it gets it. A wait that lasts is said once on terminal, which can be nil.
func waitForTurn(ctx context.Context, turn *pgx.Conn, terminal io.Writer) error {
	said, notice := terminal == nil, time.Now().Add(migrationNotice)

	for waited := false; ; waited = true {
		mine, err := tryTurn(ctx, turn)

		switch {
		case err != nil && waited && ctx.Err() != nil:
			return fmt.Errorf("stopped while it waited for %s: %w", migrationBlocker, err)
		case err != nil || mine:
			return err
		case !said && time.Now().After(notice):
			// A failed write to the terminal does not stop the command.
			_, _ = fmt.Fprintln(terminal, "waiting for "+migrationBlocker)
			said = true
		}

		// The next try reports a context that ended.
		time.Sleep(migrationPause)
	}
}

// tryTurn asks for the lock once, in a transaction of its own. An index build that sees the snapshot of a try waits for the end of that transaction,
// so a command that got no lock ends it at once. The query is a plain one: a prepared one keeps its snapshot until the transaction ends.
func tryTurn(ctx context.Context, turn *pgx.Conn) (bool, error) {
	results, err := turn.PgConn().Exec(ctx, openMigrationTurn+"; "+tryMigrationLock+strconv.Itoa(migrationLockKey)+noIndexWork).ReadAll()
	if err != nil {
		return false, err
	}

	mine := string(results[len(results)-1].Rows[0][0]) == "t"
	if !mine {
		_, err = turn.Exec(ctx, dropMigrationTurn)
	}

	return mine, err
}

// endMigrationTurn closes the connection of a turn, which frees the lock.
func endMigrationTurn(ctx context.Context, turn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockBye)
	defer cancel()

	// A close that fails leaves a dead connection, and the server ends its session after the time of freeWhenDead.
	_ = turn.Close(ctx)
}

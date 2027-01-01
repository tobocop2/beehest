package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// insufficientPrivilege is the Postgres error code of a statement that the role has no right to run, as the driver writes it in its error.
	insufficientPrivilege = "(SQLSTATE 42501)"
	// schemaLockKey is the key of the advisory lock that lets one opener at a time run the schema.
	schemaLockKey = 4_131_304
	// lockSchema takes the advisory lock until the transaction ends.
	lockSchema = `SELECT pg_advisory_xact_lock($1)`
	// makeSchema makes the schema of beehest.
	makeSchema = `CREATE SCHEMA IF NOT EXISTS ` + config.PostgresSchema
	// versionTableExists asks whether the table of the schema versions is in the search path. A missing table is an answer and not an error.
	versionTableExists = `SELECT to_regclass('` + versionTableName + `') IS NOT NULL`
)

// statement is one SQL text with its arguments.
type statement struct {
	query string
	args  []any
}

// openPostgres opens the tables of file in the schema beehest of the database and makes them when they are missing.
// The first transaction both reaches the server and runs the schema under an advisory lock, so two openers never run it between them.
// A server that does not answer is refused with its host and never its password.
func openPostgres(ctx context.Context, database config.Database, file SQLiteFile) (*sql.DB, error) {
	db, tx, err := beginPostgres(ctx, database)
	if err != nil {
		return nil, err
	}

	if err = migratePostgres(ctx, tx, file); err == nil {
		err = tx.Commit()
	} else {
		err = errors.Join(err, tx.Rollback())
	}

	if err != nil {
		return nil, errors.Join(fmt.Errorf("cannot open the %s store in the database at %s: %s%s", file.Store, database.Host(), database.Redact(err.Error()), RightsAdvice(err)), db.Close())
	}

	return db, nil
}

// RightsAdvice is the sentence that follows the error of a failed open when Postgres refused it for a missing right, and nothing for any other error.
// The code is read from the text, because the library of the workflow store does not wrap the error of the driver.
func RightsAdvice(err error) string {
	if strings.Contains(err.Error(), insufficientPrivilege) {
		return ". Open the store once with a role that owns its tables and can create in the database"
	}

	return ""
}

// beginPostgres opens the connections to the database, with the schema beehest first in the search path of each, and begins the transaction that reaches the server.
// A failure closes the connections and names the host and never the password.
func beginPostgres(ctx context.Context, database config.Database) (*sql.DB, *sql.Tx, error) {
	pool, err := database.Pool(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot open the pool of the database: %s", database.Redact(err.Error()))
	}

	// The handle keeps no idle connection of its own, and closing it leaves the pool open: the pool alone bounds the connections of every store.
	db := stdlib.OpenDBFromPool(pool)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("cannot reach the database at %s: %s. Check that the server runs and that the address is right", database.Host(), database.Redact(err.Error())), db.Close())
	}

	return db, tx, nil
}

// migratePostgres reads the schema version and the indexes first and refuses a store of another version. A current store runs no statement that writes, so a role with no right to create anything opens it,
// and no statement waits for the table locks of a writer. A store that is not current takes the lock, makes the schema and the table of the schema versions,
// reads the version again, runs the statements of the schema and records the version. A store that has no row is new: Postgres holds no state of an older build, so no upgrade statement runs.
func migratePostgres(ctx context.Context, tx *sql.Tx, file SQLiteFile) error {
	current, err := schemaCurrent(ctx, tx, file)
	if err != nil || current {
		return err
	}

	if err = run(ctx, tx, statement{lockSchema, []any{schemaLockKey}}, statement{makeSchema, nil}, statement{versionTable, nil}); err != nil {
		return err
	}

	// Another opener may have run the schema while this one waited for the lock.
	current, err = schemaCurrent(ctx, tx, file)
	if err != nil || current {
		return err
	}

	return run(ctx, tx, statement{file.Schema, nil}, statement{file.Postgres, nil}, statement{versionWrite, []any{file.Store, file.Version}})
}

// run runs the statements in order and stops at the first that fails. A statement with no text is a list that a store leaves empty, and it is skipped.
func run(ctx context.Context, tx *sql.Tx, statements ...statement) error {
	for _, one := range statements {
		if one.query == "" {
			continue
		}

		if _, err := tx.ExecContext(ctx, one.query, one.args...); err != nil {
			return err
		}
	}

	return nil
}

// hasIndexes reports whether the schema of beehest holds every index of names.
func hasIndexes(ctx context.Context, tx *sql.Tx, names []string) (bool, error) {
	if len(names) == 0 {
		return true, nil
	}

	var found int

	list, args := InList(1, names)
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = '`+config.PostgresSchema+`' AND indexname IN `+list, args...).Scan(&found)

	return err == nil && found == len(names), err
}

// schemaCurrent reports whether the store records the schema version of this build and holds each index of Indexes.
// A store with no table of versions or no row is new and gives false. A store of another version is refused.
func schemaCurrent(ctx context.Context, tx *sql.Tx, file SQLiteFile) (bool, error) {
	var exists bool

	if err := tx.QueryRowContext(ctx, versionTableExists).Scan(&exists); err != nil || !exists {
		return false, err
	}

	var version int64

	err := tx.QueryRowContext(ctx, versionRead, file.Store).Scan(&version)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err == nil && version != int64(file.Version):
		return false, fmt.Errorf("the %s store has schema version %d, and this build knows version %d. Use a build that knows version %d, or set BEEHEST_DATABASE_URL to the address of a new, empty database", file.Store, version, file.Version, version)
	case err != nil:
		return false, err
	}

	return hasIndexes(ctx, tx, file.Indexes)
}

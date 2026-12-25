package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/tobocop2/beehest/internal/config"
)

// uniqueViolation is the Postgres error code of a row that breaks a primary key or a unique index.
const uniqueViolation = "23505"

// serializationFailure is the Postgres error code of a transaction that the server undid because another one changed a row after its snapshot.
const serializationFailure = "40001"

// Open opens the store that file describes on the database. On SQLite it opens the file in dir as OpenSQLite does. On Postgres it opens the tables in the schema beehest and ignores dir.
// Both give a handle that takes one query text: the placeholders are $1, $2 and so on.
func Open(ctx context.Context, database config.Database, dir string, file SQLiteFile) (*sql.DB, error) {
	if database.Postgres() {
		return openPostgres(ctx, database, file)
	}

	return OpenSQLite(ctx, dir, file)
}

// IsConflict reports whether err is a Postgres transaction that the server undid because another one changed a row that it writes, so that the caller can run it again.
func IsConflict(err error) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) && pgErr.Code == serializationFailure
}

// IsUniqueViolation reports whether err is a row that broke a primary key or a unique index, on either backend.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == uniqueViolation
	}

	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE:
			return true
		}
	}

	return false
}

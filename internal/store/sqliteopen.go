package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	// The driver registers itself under the name sqlite, as it does for the workflow store.
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	// sqliteFileMode is the mode of a SQLite file of the state folder, and of its -wal and -shm files.
	sqliteFileMode = 0o600
	// primaryCodeMask keeps the primary result code of an extended SQLite result code.
	primaryCodeMask = 0xff
	// privateInfix joins the name of a file and a random text into the private name that a new file is made under.
	privateInfix = ".new-"
	// versionTableName is the table that holds the schema version of each store.
	versionTableName = "beehest_schema"
	// versionTable makes the table of the schema versions.
	versionTable = `CREATE TABLE IF NOT EXISTS beehest_schema (store TEXT NOT NULL PRIMARY KEY, version BIGINT NOT NULL)`
	// versionRead reads the schema version of a store.
	versionRead = `SELECT version FROM beehest_schema WHERE store = ?`
	// versionWrite records the schema version of a store.
	versionWrite = `INSERT INTO beehest_schema (store, version) VALUES (?, ?) ON CONFLICT (store) DO UPDATE SET version = excluded.version`
	// clearHeaderVersion sets the version in the SQLite header to 0, so the table of the schema versions is the one place of the version.
	clearHeaderVersion = `PRAGMA user_version = 0`
)

// SQLiteFile describes a SQLite file of the state folder and the schema it must hold.
// Name is the file name in the folder. Store is the name of the store in the table beehest_schema, which holds Version.
// Schema is a list of statements that each run again on a file that has them. Upgrade moves a file whose SQLite header holds version Version-1 to Version, before Schema runs.
// Owned names every table the schema creates: a new file that holds another name is not a file of beehest.
// BusyMs is the time that a connection waits for a lock.
type SQLiteFile struct {
	Name    string
	Store   string
	Schema  string
	Upgrade string
	Version int
	Owned   []string
	BusyMs  int
}

// OpenSQLite opens a SQLite file in dir and makes its tables when they are missing. The folder must exist.
// The file has mode 0600, and so have its -wal and -shm files, also when they exist already with a wider mode.
// It refuses a symbolic link at the path of the file, a file of another schema version, and a file of version 0 that holds tables of another owner.
// A new file is in WAL mode and holds its tables when it first appears. A file at the version of the build with every owned table opens with no write lock.
// Otherwise the version is read and the schema runs in one transaction, so two openers never run the schema between them.
func OpenSQLite(ctx context.Context, dir string, file SQLiteFile) (*sql.DB, error) {
	if err := secureFiles(ctx, dir, file); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", walDSN(filepath.Join(dir, file.Name), file.BusyMs))
	if err == nil {
		err = prepareSQLite(ctx, db, file)
		if err != nil {
			err = errors.Join(adviseDamaged(err, file.Name), db.Close())
		}
	}

	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", file.Name, err)
	}

	return db, nil
}

// adviseDamaged adds the advice to move the file away when SQLite reports a damaged file or a file that is not a database. Every other error keeps its own cause.
func adviseDamaged(err error, name string) error {
	var sqliteErr *sqlite.Error

	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & primaryCodeMask {
		case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
			return fmt.Errorf("%w. If the file is damaged, move %s away and start again", err, name)
		}
	}

	return err
}

// walDSN returns the address of a file of the state folder: WAL mode, and transactions that take the write lock when they begin.
func walDSN(path string, busyMs int) string {
	return SQLiteDSN(path, busyMs, url.Values{"_pragma": {"journal_mode(WAL)"}, "_txlock": {"immediate"}})
}

// secureFiles makes the file when it is missing, and sets mode 0600 on it and on its -wal and -shm files. The folder is the root of every path, so no name leaves it.
func secureFiles(ctx context.Context, dir string, file SQLiteFile) error {
	root, err := os.OpenRoot(dir)
	if err == nil {
		err = errors.Join(placeFile(ctx, root, file), root.Close())
	}

	if err != nil {
		return fmt.Errorf("cannot create %s: %w", file.Name, err)
	}

	return nil
}

// placeFile makes the file when it is missing, refuses a folder at its path, and sets the modes.
func placeFile(ctx context.Context, root *os.Root, file SQLiteFile) error {
	info, err := root.Lstat(file.Name)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = makeWalFile(ctx, root, file)
	case err == nil && info.IsDir():
		err = fmt.Errorf("%s is a folder. Move it away, and beehest makes a new file", file.Name)
	}

	if err != nil {
		return err
	}

	return secureEach(root, file.Name)
}

// makeWalFile makes the file in WAL mode with its tables under a private name, and links it to its name. A file that another opener linked first is kept.
func makeWalFile(ctx context.Context, root *os.Root, file SQLiteFile) error {
	private := file.Name + privateInfix + rand.Text()

	made, err := root.OpenFile(private, os.O_CREATE|os.O_EXCL|os.O_WRONLY, sqliteFileMode)
	if err != nil {
		return err
	}

	err = errors.Join(made.Close(), preparePrivate(ctx, filepath.Join(root.Name(), private), file))
	if err == nil {
		err = linkOnce(root, private, file.Name)
	}

	return errors.Join(err, root.Remove(private))
}

// preparePrivate sets WAL mode on a file that no other opener can see and makes its tables. The close writes them into the file itself.
func preparePrivate(ctx context.Context, path string, file SQLiteFile) error {
	db, err := sql.Open("sqlite", walDSN(path, file.BusyMs))
	if err == nil {
		err = errors.Join(prepareSQLite(ctx, db, file), db.Close())
	}

	return err
}

// linkOnce links private to name. A name that exists keeps its file.
func linkOnce(root *os.Root, private, name string) error {
	if err := root.Link(private, name); !errors.Is(err, fs.ErrExist) {
		return err
	}

	return nil
}

// secureEach refuses a symbolic link at the file or at its -wal or -shm file, and sets mode 0600 on each. A file that is missing is skipped.
func secureEach(root *os.Root, name string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := root.Lstat(name + suffix)

		switch {
		case err == nil && info.Mode()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symbolic link. Remove the link, or point the state folder at a folder that holds the file itself", name+suffix)
		case err == nil || errors.Is(err, fs.ErrNotExist):
			err = secure(root, name+suffix)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// secure sets mode 0600 on a file. A file that is gone, such as a -wal or -shm file that SQLite removed, needs no mode and is skipped.
func secure(root *os.Root, name string) error {
	if err := root.Chmod(name, sqliteFileMode); !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}

// prepareSQLite only reads a file that is up to date; otherwise it reads the version and runs the schema in one transaction, and refuses a file of another schema.
func prepareSQLite(ctx context.Context, db *sql.DB, file SQLiteFile) error {
	current, err := upToDate(ctx, db, file)
	if err != nil || current {
		return err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	if err = migrate(ctx, tx, file); err != nil {
		return errors.Join(err, tx.Rollback())
	}

	return tx.Commit()
}

// migrate makes the table of the schema versions, runs the statements that the version of the file needs, and records the version of the build.
func migrate(ctx context.Context, tx *sql.Tx, file SQLiteFile) error {
	_, err := tx.ExecContext(ctx, versionTable)

	var statements string
	if err == nil {
		statements, err = statementsFor(ctx, tx, file)
	}

	for _, query := range []string{statements, clearHeaderVersion} {
		if err == nil {
			_, err = tx.ExecContext(ctx, query)
		}
	}

	if err == nil {
		_, err = tx.ExecContext(ctx, versionWrite, file.Store, file.Version)
	}

	return err
}

// statementsFor returns the statements that bring the file to the version of the build. A file with no row for its store holds its version in the SQLite header:
// 0 is a new file, which must hold no table of another owner, and Version-1 runs Upgrade first. Any other version is refused.
func statementsFor(ctx context.Context, tx *sql.Tx, file SQLiteFile) (string, error) {
	var row sql.NullInt64
	var header int64

	err := tx.QueryRowContext(ctx, `SELECT (`+versionRead+`), (SELECT user_version FROM pragma_user_version)`, file.Store).Scan(&row, &header)
	if err != nil {
		return "", err
	}

	switch {
	case !row.Valid && header == 0:
		return file.Schema, refuseForeign(ctx, tx, file)
	case !row.Valid && header == int64(file.Version-1):
		return file.Upgrade + file.Schema, nil
	case row.Int64 == int64(file.Version):
		return file.Schema, nil
	}

	return "", refuseVersion(file, cmp.Or(row.Int64, header))
}

// refuseVersion refuses a file of a schema version that the build does not take, and names the fix.
func refuseVersion(file SQLiteFile, version int64) error {
	return fmt.Errorf("the file has schema version %d, and this build knows version %d. Use a build that knows version %d, or move %s away", version, file.Version, version, file.Name)
}

// upToDate reports whether the file holds every owned table and the version of the build. It takes no write lock.
func upToDate(ctx context.Context, db *sql.DB, file SQLiteFile) (bool, error) {
	var tables, version int

	owned := ownedNames(file)
	list, args := InList(owned)
	query := `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ` + list

	err := db.QueryRowContext(ctx, query, args...).Scan(&tables)
	if err != nil || tables < len(owned) {
		return false, err
	}

	err = db.QueryRowContext(ctx, `SELECT COALESCE((`+versionRead+`), 0)`, file.Store).Scan(&version)

	return err == nil && version == file.Version, err
}

// ownedNames returns the tables of the schema and the table of the schema versions.
func ownedNames(file SQLiteFile) []string {
	return slices.Concat(file.Owned, []string{versionTableName})
}

// InList returns a parenthesized list of one placeholder for each value, and the values as arguments. Values must not be empty.
func InList(values []string) (string, []any) {
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}

	return `(?` + strings.Repeat(`, ?`, len(values)-1) + `)`, args
}

// foreignQuery returns the query for the first object that is not in owned, and its arguments. Owned must not be empty.
func foreignQuery(owned []string) (string, []any) {
	list, args := InList(owned)

	return `SELECT name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' AND name NOT IN ` + list + ` ORDER BY name LIMIT 1`, args
}

// refuseForeign refuses a file that holds an object that the schema does not name.
func refuseForeign(ctx context.Context, tx *sql.Tx, file SQLiteFile) error {
	var foreign string

	query, args := foreignQuery(ownedNames(file))

	err := tx.QueryRowContext(ctx, query, args...).Scan(&foreign)
	if err == nil {
		return fmt.Errorf("the file holds %q, which beehest does not own. Move %s away, and beehest makes a new file", foreign, file.Name)
	}

	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}

	return err
}

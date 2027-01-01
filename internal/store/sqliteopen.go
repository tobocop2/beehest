package store

import (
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
	"strconv"
	"strings"

	// The driver registers itself under the name sqlite, as it does for the workflow store.
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/tobocop2/beehest/internal/config"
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
	versionRead = `SELECT version FROM beehest_schema WHERE store = $1`
	// versionWrite records the schema version of a store.
	versionWrite = `INSERT INTO beehest_schema (store, version) VALUES ($1, $2) ON CONFLICT (store) DO UPDATE SET version = excluded.version`
)

const (
	// WorkflowFile is the name of the file of the workflow store in the state folder. A new ledger beside an old one repeats the ids of its runs.
	WorkflowFile = "dbos.db"
	// InboxFile is the name of the file of the messages in the state folder. A new run with the id of an old one can read the old messages before a start deletes them.
	InboxFile = "inbox.db"
	// LocalFile is the file of the local tracker and the local claim store.
	LocalFile = "local.db"
)

// SQLiteFile describes a SQLite file of the state folder and the schema it must hold.
// Name is the file name in the folder. Store is the name of the store in the table beehest_schema, which holds Version.
// Schema is a list of statements that each run again on a file that has them. Upgrade moves a file whose SQLite header holds version Version-1 to Version, before Schema runs, and the file must then hold only owned objects.
// Owned names every table the schema creates: a new file that holds another name is not a file of beehest.
// Indexes names each index of Schema that a file of Version can lack. A file or a database that lacks one runs Schema again at its open.
// BusyMs is the time that a connection waits for a lock.
// MoveWith names the other files of the folder that a user moves away with this one, because they are of no use beside a new one.
// Postgres is a list of statements that run after Schema in Postgres only, and each may run again. A store that takes its order from a counter uses them to give the counter to the database, which is the one place that hands out a number to two writers at once.
type SQLiteFile struct {
	Name     string
	Store    string
	Schema   string
	Postgres string
	Upgrade  string
	Version  int
	Owned    []string
	Indexes  []string
	BusyMs   int
	MoveWith []string
}

// OpenSQLite opens a SQLite file in dir and makes its tables when they are missing. The folder must exist.
// The file has mode 0600, and so have its -wal and -shm files, also when they exist already with a wider mode.
// It refuses a symbolic link at the path of the file, a file of another schema version, and a file of version 0 that holds tables of another owner.
// A new file is in WAL mode and holds its tables when it first appears. A file at the version of the build with every owned table and every index of Indexes opens with no write lock.
// Otherwise the version is read and the schema runs in one transaction, so two openers never run the schema between them.
func OpenSQLite(ctx context.Context, dir string, file SQLiteFile) (*sql.DB, error) {
	if err := secureFiles(ctx, dir, file); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", walDSN(filepath.Join(dir, file.Name), file.BusyMs))
	if err == nil {
		err = prepareSQLite(ctx, db, file)
		if err != nil {
			err = errors.Join(adviseDamaged(err, file.away()), db.Close())
		}
	}

	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", file.Name, err)
	}

	return db, nil
}

// adviseDamaged adds the advice to move the file away when SQLite reports a damaged file or a file that is not a database. Every other error keeps its own cause.
func adviseDamaged(err error, away string) error {
	if damaged(err) {
		return fmt.Errorf("%w. If the file is damaged, move %s and start again", err, away)
	}

	return err
}

// damaged reports whether SQLite says that a file is damaged or is not a database.
func damaged(err error) bool {
	var sqliteErr *sqlite.Error

	if !errors.As(err, &sqliteErr) {
		return false
	}

	code := sqliteErr.Code() & primaryCodeMask

	return code == sqlite3.SQLITE_CORRUPT || code == sqlite3.SQLITE_NOTADB
}

// AdviseWorkflowFile adds to cause, a failed open of the workflow store in dir, the advice to move the store away when a folder has the name of its file or the file is damaged.
// The library that opens the store gives no such advice. Every other failure, and each failure on Postgres, keeps cause as it is.
func AdviseWorkflowFile(ctx context.Context, database config.Database, dir string, cause error) error {
	if database.Postgres() {
		return cause
	}

	path := filepath.Join(dir, WorkflowFile)
	away := Away(WorkflowFile, InboxFile)

	info, err := os.Lstat(path)

	switch {
	case err != nil:
	case info.IsDir():
		return fmt.Errorf("%w. %s is a folder. Move %s, and beehest makes new files", cause, WorkflowFile, away)
	case damaged(readTables(ctx, path)):
		return fmt.Errorf("%w. If the file is damaged, move %s and start again", cause, away)
	}

	return cause
}

// readTables reads the table list of the SQLite file at path, which reads its schema: a file that is not a database has none.
func readTables(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", SQLiteDSN(path, 0, nil))
	if err == nil {
		var tables int

		err = errors.Join(db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&tables), db.Close())
	}

	return err //nolint:wrapcheck // The caller asks only which SQLite code the error carries.
}

// Away names the files that a user moves away, each with its -wal and -shm files: a process that was killed leaves them, and a new file of the same name takes their rows.
func Away(first string, others ...string) string {
	if len(others) == 0 {
		return first + " away with its -wal and -shm files"
	}

	last := len(others) - 1

	return strings.Join(append([]string{first}, others[:last]...), ", ") + " and " + others[last] + " away with their -wal and -shm files"
}

// away names the files that a user moves away to start again: the file and each file of MoveWith.
func (f SQLiteFile) away() string { return Away(f.Name, f.MoveWith...) }

// remade says what beehest makes after a user moved the files of away.
func (f SQLiteFile) remade() string {
	if len(f.MoveWith) == 0 {
		return "a new file"
	}

	return "new files"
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
		err = folderAt(file.Name)
	}

	if err != nil {
		return err
	}

	return secureEach(root, file.Name)
}

// folderAt refuses a folder at the path of a file.
func folderAt(name string) error {
	return fmt.Errorf("%s is a folder. Move %s, and beehest makes a new file", name, Away(name))
}

// linkAt refuses a symbolic link at the path of a file or of its -wal or -shm file.
func linkAt(name string) error {
	return fmt.Errorf("%s is a symbolic link. Remove the link, or point the state folder at a folder that holds the file itself", name)
}

// companions returns the endings of the names of a database file and of the files that SQLite keeps beside it.
func companions() []string { return []string{"", "-wal", "-shm"} }

// CheckSQLiteFile refuses what OpenSQLite refuses by the names in dir: a folder at the path of the file, a symbolic link at the file or beside it,
// and a name beside it that is no file.
// It opens no file and writes nothing, so it says nothing about what the file holds. A file that is not there passes.
func CheckSQLiteFile(dir, name string) error {
	for _, suffix := range companions() {
		info, err := os.Lstat(filepath.Join(dir, name+suffix))

		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("cannot read %s: %w", name+suffix, err)
		case suffix == "" && info.IsDir():
			return folderAt(name)
		case info.Mode()&fs.ModeSymlink != 0:
			return linkAt(name + suffix)
		case suffix != "" && !info.Mode().IsRegular():
			return NotAFile(name+suffix, Away(name))
		}
	}

	return nil
}

// NotAFile refuses a name beside a database file that is no file. away names the files that a user moves away.
func NotAFile(name, away string) error {
	return fmt.Errorf("%s is not a file. Move %s, and beehest makes new files", name, away)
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
	for _, suffix := range companions() {
		info, err := root.Lstat(name + suffix)

		switch {
		case err == nil && info.Mode()&fs.ModeSymlink != 0:
			return linkAt(name + suffix)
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

// migrate makes the table of the schema versions, brings the file to the version of the build, and records that version in the table and in the SQLite header.
// The table is the version of record. The header copy is for an older build, which reads only the header: it refuses the file as one of a newer version.
func migrate(ctx context.Context, tx *sql.Tx, file SQLiteFile) error {
	_, err := tx.ExecContext(ctx, versionTable)
	if err == nil {
		err = bringUp(ctx, tx, file)
	}

	header := headerVersion(file.Version)
	if err == nil {
		_, err = tx.ExecContext(ctx, header)
	}

	if err == nil {
		_, err = tx.ExecContext(ctx, versionWrite, file.Store, file.Version)
	}

	return err
}

// bringUp runs the statements that the version of the file needs. After an upgrade the file must hold only owned objects, so a file of another store is refused.
func bringUp(ctx context.Context, tx *sql.Tx, file SQLiteFile) error {
	statements, upgraded, err := statementsFor(ctx, tx, file)
	if err == nil {
		_, err = tx.ExecContext(ctx, statements)
	}

	if err == nil && upgraded {
		err = refuseForeign(ctx, tx, file)
	}

	return err
}

// statementsFor returns the statements that bring the file to the version of the build, and whether they upgrade it.
// A file with no row for its store holds its version in the SQLite header: 0 is a new file, which must hold no object of another owner, and Version-1 runs Upgrade first.
func statementsFor(ctx context.Context, tx *sql.Tx, file SQLiteFile) (string, bool, error) {
	var row sql.NullInt64
	var header int64

	err := tx.QueryRowContext(ctx, `SELECT (`+versionRead+`), (SELECT user_version FROM pragma_user_version)`, file.Store).Scan(&row, &header)

	switch {
	case err != nil:
		return "", false, err
	case row.Valid:
		return file.Schema, false, checkRow(file, row.Int64)
	case header == 0:
		return file.Schema, false, refuseForeign(ctx, tx, file)
	case header == int64(file.Version-1):
		return file.Upgrade + file.Schema, true, nil
	}

	return "", false, refuseHeader(file, header)
}

// headerVersion returns the statement that writes version into the SQLite header. PRAGMA takes no parameter, so the number is part of the text.
func headerVersion(version int) string {
	return "PRAGMA user_version = " + strconv.Itoa(version)
}

// checkRow refuses a version row that is not the version of the build.
func checkRow(file SQLiteFile, version int64) error {
	if version != int64(file.Version) {
		return refuseVersion(file, version)
	}

	return nil
}

// refuseHeader refuses a file with no version row whose SQLite header holds neither 0 nor the version before the build.
// A lower version is a file of an older build. A build that writes a higher version also writes the version row, so that file is of another store or damaged.
func refuseHeader(file SQLiteFile, header int64) error {
	if header < int64(file.Version) {
		return refuseVersion(file, header)
	}

	return fmt.Errorf("the file has no schema version for the store %s, and its SQLite header holds version %d. It is a file of another store, or a damaged file. Move %s, and beehest makes %s",
		file.Store, header, file.away(), file.remade())
}

// refuseVersion refuses a file of a schema version that the build does not take, and names the fix.
func refuseVersion(file SQLiteFile, version int64) error {
	return fmt.Errorf("the file has schema version %d, and this build knows version %d. Use a build that knows version %d, or move %s", version, file.Version, version, file.away())
}

// upToDate reports whether the file holds every owned table, every index of Indexes and the version of the build. It takes no write lock.
func upToDate(ctx context.Context, db *sql.DB, file SQLiteFile) (bool, error) {
	var found, version int

	needed := slices.Concat(ownedNames(file), file.Indexes)
	list, args := InList(1, needed)
	query := `SELECT count(*) FROM sqlite_master WHERE type IN ('table', 'index') AND name IN ` + list

	err := db.QueryRowContext(ctx, query, args...).Scan(&found)
	if err != nil || found < len(needed) {
		return false, err
	}

	err = db.QueryRowContext(ctx, `SELECT COALESCE((`+versionRead+`), 0)`, file.Store).Scan(&version)

	return err == nil && version == file.Version, err
}

// ownedNames returns the tables of the schema and the table of the schema versions.
func ownedNames(file SQLiteFile) []string {
	return slices.Concat(file.Owned, []string{versionTableName})
}

// InList returns a parenthesized list of one numbered placeholder for each value, from $first on, and the values as arguments. Values must not be empty.
// SQLite and Postgres both read $N, so one query text serves both.
func InList(first int, values []string) (string, []any) {
	args := make([]any, len(values))
	places := make([]string, len(values))

	for i, value := range values {
		args[i] = value
		places[i] = "$" + strconv.Itoa(first+i)
	}

	return "(" + strings.Join(places, ", ") + ")", args
}

// foreignQuery returns the query for the first object that is not in owned and is not an index of an owned table, and its arguments. Owned must not be empty.
// The two lists name the same placeholders, so the owned names are arguments once.
func foreignQuery(owned []string) (string, []any) {
	list, args := InList(1, owned)

	return `SELECT name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' AND name NOT IN ` + list +
		` AND NOT (type = 'index' AND tbl_name IN ` + list + `) ORDER BY name LIMIT 1`, args
}

// refuseForeign refuses a file that holds an object that the schema does not name.
func refuseForeign(ctx context.Context, tx *sql.Tx, file SQLiteFile) error {
	var foreign string

	query, args := foreignQuery(ownedNames(file))

	err := tx.QueryRowContext(ctx, query, args...).Scan(&foreign)
	if err == nil {
		return fmt.Errorf("the file holds %q, which beehest does not own. Move %s, and beehest makes %s", foreign, file.away(), file.remade())
	}

	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}

	return err
}

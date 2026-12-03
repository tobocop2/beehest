// Package local is the store that needs no other tool: the items and the claim rows of one project in one SQLite file, local.db, in the state folder.
// A Store belongs to one project, as a beads store belongs to one prefix. Many Store values, in one process or in many, may share the file.
// It implements store.Tracker and store.ClaimRows. The claim rows are as wide as the state folder: two machines need a shared store.
package local

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// The names the local adapter is chosen by: the tracker and the claim store that need no other tool.
const (
	Tracker model.TrackerName = "local"
	Claims  model.ClaimsName  = "local"
)

const (
	databaseFile  = "local.db"
	storeName     = "local"
	dirMode       = 0o700
	schemaVersion = 2
	busyTimeoutMs = 5000
	stateOpen     = "open"
)

// schema creates the tables of schemaVersion. Each statement may run again on a file that has them.
// seq is the order in which the items were added: each new item takes the highest seq plus one.
const schema = `
CREATE TABLE IF NOT EXISTS items (
	project TEXT NOT NULL,
	id      TEXT NOT NULL,
	title   TEXT NOT NULL,
	body    TEXT NOT NULL,
	state   TEXT NOT NULL,
	seq     BIGINT NOT NULL,
	PRIMARY KEY (project, id)
);
CREATE TABLE IF NOT EXISTS claims (
	project    TEXT NOT NULL,
	item       TEXT NOT NULL,
	holder     TEXT NOT NULL,
	lease_ends BIGINT NOT NULL,
	PRIMARY KEY (project, item)
);
`

// upgrade moves a file of version 1 to version 2. It makes every table from the statements of a new file and copies the rows of version 1 into them.
// The items and the comments take seq in the order that SQLite stored them. An older build that still has the file open then fails on each insert of an item
// or a comment: items has no default for seq, and the table comments is gone.
const upgrade = `
ALTER TABLE items RENAME TO items_v1;
ALTER TABLE claims RENAME TO claims_v1;
ALTER TABLE item_keys RENAME TO item_keys_v1;
ALTER TABLE item_links RENAME TO item_links_v1;
` + schema + writerSchema + `
INSERT INTO items (project, id, title, body, state, seq) SELECT project, id, title, body, state, rowid FROM items_v1 ORDER BY rowid;
INSERT INTO claims (project, item, holder, lease_ends) SELECT project, item, holder, lease_ends FROM claims_v1;
INSERT INTO item_keys (project, key, id) SELECT project, key, id FROM item_keys_v1;
INSERT INTO item_links (project, id, parent) SELECT project, id, parent FROM item_links_v1;
INSERT INTO item_comments (project, item, key, text, seq) SELECT project, item, key, text, rowid FROM comments ORDER BY rowid;
DROP TABLE items_v1;
DROP TABLE claims_v1;
DROP TABLE item_keys_v1;
DROP TABLE item_links_v1;
DROP TABLE comments;
`

// insertItem adds an open item and returns a row only when it did. An id that exists is left as it is. The WHERE clause lets SQLite read ON CONFLICT as the upsert.
const insertItem = `INSERT INTO items (project, id, title, body, state, seq)
	SELECT ?, ?, ?, ?, ?, COALESCE(MAX(seq), 0) + 1 FROM items WHERE true
	ON CONFLICT DO NOTHING RETURNING 1`

// Store is the items and the claim rows of one project.
type Store struct {
	db      *sql.DB
	project string
	now     func() time.Time
}

// Open opens local.db in stateDir for a project and creates the folder, the file and the tables when they are missing.
// The folder has mode 0700 and the file has mode 0600. SQLite gives its -wal and -shm files the mode of the file. now is the clock of the leases.
func Open(ctx context.Context, stateDir, project string, now func() time.Time) (*Store, error) {
	if err := os.MkdirAll(stateDir, dirMode); err != nil {
		return nil, fmt.Errorf("local store: cannot create the state folder: %w", err)
	}

	db, err := store.OpenSQLite(ctx, stateDir, store.SQLiteFile{
		Name:    databaseFile,
		Store:   storeName,
		Schema:  schema + writerSchema,
		Upgrade: upgrade,
		Version: schemaVersion,
		Owned:   []string{"items", "claims", "item_keys", "item_links", "item_comments"},
		BusyMs:  busyTimeoutMs,
	})
	if err != nil {
		return nil, fmt.Errorf("local store: %w", err)
	}

	return &Store{db: db, project: project, now: now}, nil
}

// inTx runs fn in one BEGIN IMMEDIATE transaction, so no other writer runs between its statements. An error from fn rolls it back.
func inTx(ctx context.Context, db *sql.DB, what string, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("local store: %s: %w", what, err)
	}

	if err = fn(tx); err == nil {
		err = tx.Commit()
	} else {
		err = errors.Join(err, tx.Rollback())
	}

	if err != nil {
		return fmt.Errorf("local store: %s: %w", what, err)
	}

	return nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

// ItemFields declares the fields that Item returns.
func (*Store) ItemFields() []string { return model.ItemFields() }

// Add files an open item. It refuses an empty id, an empty title, and an id that the project already has.
func (s *Store) Add(ctx context.Context, id, title, body string) error {
	switch {
	case id == "":
		return store.Refuse("an item needs an id")
	case title == "":
		return store.Refuse("an item needs a title")
	}

	var one int

	err := s.db.QueryRowContext(ctx, insertItem, s.project, id, title, body, stateOpen).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Refuse("item %s already exists in project %s", id, s.project)
	}

	if err != nil {
		return fmt.Errorf("local store: cannot add item %s: %w", id, err)
	}

	return nil
}

// Item reads one item and returns its id, title and body. An id that the project does not have is a refusal that names the fix.
func (s *Store) Item(ctx context.Context, id string) (map[string]string, error) {
	var title, body string

	err := s.db.QueryRowContext(ctx, `SELECT title, body FROM items WHERE project = ? AND id = ?`, s.project, id).Scan(&title, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.Refuse("no item %s in project %s. Add it: beehest item add", id, s.project)
	}

	if err != nil {
		return nil, fmt.Errorf("local store: cannot read item %s: %w", id, err)
	}

	return map[string]string{"id": id, "title": title, "body": body, "severity": string(model.SeverityUnknown)}, nil
}

// ItemList lists the open items and the held items of the project in the order they were added. A local item has no severity.
// An item with state hold has Hold set, as a beads item with the hold label has. A closed item is not listed.
// The local store keeps no labels, so a label lists no item.
func (s *Store) ItemList(ctx context.Context, label string) ([]model.Item, error) {
	if label != "" {
		return []model.Item{}, nil
	}

	return list(ctx, s.db, "the open items", func(rows *sql.Rows) (model.Item, error) {
		item := model.Item{Severity: model.SeverityUnknown, Association: model.AssociationOwner}
		var state string
		err := rows.Scan(&item.ID, &item.Title, &state, &item.Parent)
		item.Hold = state == string(store.StatusHold)

		return item, err
	}, `SELECT i.id, i.title, i.state, COALESCE(l.parent, '') FROM items i LEFT JOIN item_links l ON l.project = i.project AND l.id = i.id
		WHERE i.project = ? AND i.state IN (?, ?) ORDER BY i.seq`, s.project, stateOpen, string(store.StatusHold))
}

// HeldRows returns the claim rows that have a holder, with the end of each lease.
func (s *Store) HeldRows(ctx context.Context) ([]model.ClaimRow, error) {
	return list(ctx, s.db, "the held rows", func(rows *sql.Rows) (model.ClaimRow, error) {
		var (
			row  model.ClaimRow
			ends int64
		)

		err := rows.Scan(&row.Item, &row.Holder, &ends)
		row.LeaseEnds = time.UnixMilli(ends).UTC()

		return row, err
	}, `SELECT item, holder, lease_ends FROM claims WHERE project = ? AND holder <> '' ORDER BY item`, s.project)
}

// list runs a query and reads each row with read.
func list[T any](ctx context.Context, db *sql.DB, what string, read func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("local store: cannot read %s: %w", what, err)
	}

	defer rows.Close()

	var got []T

	for rows.Next() {
		one, err := read(rows)
		if err != nil {
			return nil, fmt.Errorf("local store: cannot read %s: %w", what, err)
		}

		got = append(got, one)
	}

	return got, rows.Err()
}

// TryHold gives the row to row.Holder when the item has no holder. It returns nil when it lost: HeldRows names the winner.
// The lease ends model.ClaimLease after the take. row.LeaseEnds is not read.
func (s *Store) TryHold(ctx context.Context, row model.ClaimRow) error {
	if row.Item == "" || row.Holder == "" {
		return store.Refuse("a claim needs an item and a holder")
	}

	ends := s.now().Add(model.ClaimLease).UnixMilli()

	return inTx(ctx, s.db, "take "+row.Item, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO claims (project, item, holder, lease_ends) VALUES (?, ?, '', 0) ON CONFLICT DO NOTHING`, s.project, row.Item); err != nil {
			return err
		}

		_, err := tx.ExecContext(ctx, `UPDATE claims SET holder = ?, lease_ends = ? WHERE project = ? AND item = ? AND holder = ''`, row.Holder, ends, s.project, row.Item)

		return err
	})
}

// Beat moves the lease of each row of the holder to model.ClaimLease from now. A holder with no row gets model.ErrNoClaim.
func (s *Store) Beat(ctx context.Context, holder string) error {
	var one int

	err := s.db.QueryRowContext(ctx, `UPDATE claims SET lease_ends = ? WHERE project = ? AND holder = ? AND holder <> '' RETURNING 1`,
		s.now().Add(model.ClaimLease).UnixMilli(), s.project, holder).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("local store: beat for %q: %w", holder, model.ErrNoClaim)
	}

	if err != nil {
		return fmt.Errorf("local store: beat for %q: %w", holder, err)
	}

	return nil
}

// Reclaim frees the row of the item when its lease has ended, and reports whether it did.
func (s *Store) Reclaim(ctx context.Context, item string) (bool, error) {
	var one int

	err := s.db.QueryRowContext(ctx, `UPDATE claims SET holder = '', lease_ends = 0 WHERE project = ? AND item = ? AND holder <> '' AND lease_ends <= ? RETURNING 1`,
		s.project, item, s.now().UnixMilli()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("local store: cannot reclaim %s: %w", item, err)
	}

	return true, nil
}

// Free clears the row only while row.Holder holds it. A row of another holder stays as it is, and the call returns model.ErrRowMoved.
// A row with no holder, or no row, is not an error.
func (s *Store) Free(ctx context.Context, row model.ClaimRow) error {
	return inTx(ctx, s.db, "free "+row.Item, func(tx *sql.Tx) error {
		var others int

		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM claims WHERE project = ? AND item = ? AND holder <> '' AND holder <> ?`, s.project, row.Item, row.Holder).Scan(&others); err != nil {
			return err
		}

		if others > 0 {
			return model.ErrRowMoved
		}

		_, err := tx.ExecContext(ctx, `UPDATE claims SET holder = '', lease_ends = 0 WHERE project = ? AND item = ? AND holder = ?`, s.project, row.Item, row.Holder)

		return err
	})
}

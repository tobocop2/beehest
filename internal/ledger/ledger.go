// Package ledger owns ledger.db, the lasting record of the rounds and of the spend. Retention of the runs never touches it.
package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
)

const (
	// FileName is the name of the ledger file in the state folder.
	FileName = "ledger.db"

	storeName     = "ledger"
	schemaVersion = 3
	busyTimeoutMs = 30000
)

// schema creates the tables of schemaVersion. Each statement may run again on a file that has them. Version 2 adds the index rounds_one_open, so a file of version 1 is refused.
// Version 3 keeps the tables of version 2 and holds its version in the table beehest_schema, so a file of version 2 needs no upgrade statement.
// A spend row is one agent execution. call is the id of that execution, so no workflow id or step number gives a row its identity.
// A NULL cost means the cost is unknown. A row with an empty session is an execution that has not ended or that was lost, and its cost is the most that it can have spent. The index rounds_one_open lets a base hold at most one open round.
// A pass row is one pass workflow of a round, with the loop state that the pass before it carried.
const schema = `
CREATE TABLE IF NOT EXISTS rounds (
	base           TEXT NOT NULL,
	round          BIGINT NOT NULL,
	status         TEXT NOT NULL,
	last_pass      BIGINT NOT NULL,
	integration_pr BIGINT NOT NULL,
	build_version  TEXT NOT NULL,
	step_versions  TEXT NOT NULL,
	PRIMARY KEY (base, round)
);
CREATE UNIQUE INDEX IF NOT EXISTS rounds_one_open ON rounds (base) WHERE status = 'open';
CREATE TABLE IF NOT EXISTS round_items (
	base         TEXT NOT NULL,
	round        BIGINT NOT NULL,
	item         TEXT NOT NULL,
	attempt      BIGINT NOT NULL,
	run_id       TEXT NOT NULL,
	branch       TEXT NOT NULL,
	pull_request BIGINT NOT NULL,
	head         TEXT NOT NULL,
	state        TEXT NOT NULL,
	PRIMARY KEY (base, round, item)
);
CREATE TABLE IF NOT EXISTS spend (
	call         TEXT NOT NULL PRIMARY KEY,
	tree         TEXT NOT NULL,
	run_id       TEXT NOT NULL,
	step         BIGINT NOT NULL,
	session      TEXT NOT NULL,
	item         TEXT NOT NULL,
	pull_request BIGINT NOT NULL,
	call_name    TEXT NOT NULL,
	cost         DOUBLE PRECISION,
	at           BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS passes (
	base    TEXT NOT NULL,
	round   BIGINT NOT NULL,
	pass    BIGINT NOT NULL,
	run_id  TEXT NOT NULL,
	state   TEXT NOT NULL,
	carried TEXT NOT NULL,
	PRIMARY KEY (base, round, pass)
);
`

// Ledger is the open ledger.db of one state folder.
type Ledger struct {
	db *sql.DB

	// endLimit is the longest time that the write at the end of an execution takes.
	endLimit time.Duration

	// running holds each execution that this process started and whose end is not on record: nil while it runs, and what it ended with while EndCall writes that.
	// The cost of an execution that runs is not unknown: it is still to come.
	// mu guards running and no write holds it, so a slow write holds up no other call. A mark is set before its row is written, and a sum holds mu while it reads
	// the rows and running, so no sum finds a row without the mark that it had then.
	mu      sync.RWMutex
	running map[string]*ending
}

// Open opens the ledger on the database and creates the tables when they are missing. On SQLite the ledger is ledger.db in the state folder, which must exist.
// The file and its -wal and -shm files have mode 0600. A symbolic link at the path, a file of another schema version and a new file of another owner are refused.
// On Postgres the tables are in the schema beehest and the state folder is not read.
func Open(ctx context.Context, database config.Database, stateDir string) (*Ledger, error) {
	db, err := store.Open(ctx, database, stateDir, store.SQLiteFile{
		Name:    FileName,
		Store:   storeName,
		Schema:  schema,
		Version: schemaVersion,
		Owned:   []string{"rounds", "round_items", "spend", "passes"},
		BusyMs:  busyTimeoutMs,
	})
	if err != nil {
		return nil, fmt.Errorf("the ledger: %w", err)
	}

	// The write at the end of an execution waits no longer than a connection of the SQLite file waits for a lock. Postgres has no such limit of its own.
	return &Ledger{db: db, endLimit: busyTimeoutMs * time.Millisecond, running: map[string]*ending{}}, nil
}

// DB returns the database handle.
func (l *Ledger) DB() *sql.DB { return l.db }

// Close closes the database.
func (l *Ledger) Close() error { return l.db.Close() }

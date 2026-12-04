// Package ledger owns ledger.db, the lasting record of the rounds and of the spend. Retention of the runs never touches it.
package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"github.com/tobocop2/beehest/internal/store"
)

const (
	// FileName is the name of the ledger file in the state folder.
	FileName = "ledger.db"

	storeName     = "ledger"
	schemaVersion = 3
	busyTimeoutMs = 30000
)

// roundTables creates the tables of the rounds and of their items. Each statement may run again on a file that has them.
const roundTables = `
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
`

// upgrade makes a file of version 1 or 2 fit the index rounds_one_open: for each base, an open round with a higher open round is closed, and its running items take the state ItemCancelled first. The highest open round stays, and no row is deleted.
// It makes the round tables first, so a file that holds no table of the ledger fails no statement. It runs again on a file that it upgraded, and changes nothing on a file with one open round for each base.
const upgrade = roundTables + `
UPDATE round_items SET state = '` + string(ItemCancelled) + `' WHERE state = '` + string(ItemRunning) + `' AND EXISTS (
	SELECT 1 FROM rounds AS lower WHERE lower.base = round_items.base AND lower.round = round_items.round AND lower.status = '` + string(RoundOpen) + `'
	AND EXISTS (SELECT 1 FROM rounds AS higher WHERE higher.base = lower.base AND higher.status = '` + string(RoundOpen) + `' AND higher.round > lower.round));
UPDATE rounds SET status = '` + string(RoundClosed) + `' WHERE status = '` + string(RoundOpen) + `'
	AND EXISTS (SELECT 1 FROM rounds AS higher WHERE higher.base = rounds.base AND higher.status = '` + string(RoundOpen) + `' AND higher.round > rounds.round);
`

// schema creates the tables of schemaVersion. Each statement may run again on a file that has them. Version 2 adds the index rounds_one_open.
// Version 3 keeps the tables of version 2 and holds its version in the table beehest_schema.
// A spend row is one agent execution. call is the id of that execution, so no workflow id or step number gives a row its identity.
// A NULL cost means the cost is unknown. The index rounds_one_open lets a base hold at most one open round.
// A pass row is one pass workflow of a round, with the loop state that the pass before it carried.
const schema = roundTables + `
CREATE UNIQUE INDEX IF NOT EXISTS rounds_one_open ON rounds (base) WHERE status = 'open';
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

	// running holds the ids of the executions that this process started and has not ended. Their cost is not unknown yet: it is still to come.
	mu      sync.Mutex
	running map[string]struct{}
}

// Open opens ledger.db in the state folder and creates the file and the tables when they are missing. The folder must exist.
// The file and its -wal and -shm files have mode 0600. A symbolic link at the path, a file of another schema version and a new file of another owner are refused.
func Open(ctx context.Context, stateDir string) (*Ledger, error) {
	db, err := store.OpenSQLite(ctx, stateDir, store.SQLiteFile{
		Name:        FileName,
		Store:       storeName,
		Schema:      schema,
		Upgrade:     upgrade,
		UpgradeFrom: 1,
		Version:     schemaVersion,
		Owned:       []string{"rounds", "round_items", "spend", "passes"},
		BusyMs:      busyTimeoutMs,
	})
	if err != nil {
		return nil, fmt.Errorf("the ledger: %w", err)
	}

	return &Ledger{db: db, running: map[string]struct{}{}}, nil
}

// DB returns the database handle.
func (l *Ledger) DB() *sql.DB { return l.db }

// Close closes the database.
func (l *Ledger) Close() error { return l.db.Close() }

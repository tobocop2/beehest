// Package inbox owns inbox.db, the messages to the runs. A row leaves the store only when its run does: which messages a run took is in the recorded steps of the run.
package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
)

const (
	// FileName is the name of the file of the messages in the state folder.
	FileName = store.InboxFile

	storeName     = "inbox"
	schemaVersion = 1
	busyTimeoutMs = 30000
	// firstTopic is the number of the first placeholder of the topics in readNumbers.
	firstTopic = 2
)

// schema creates the tables of schemaVersion. Each statement may run again on a file that has them.
// The key of a message makes a repeated send insert nothing. seq is the order of the messages, and messages_by_topic answers a look that finds nothing from the index alone.
const schema = `
CREATE TABLE IF NOT EXISTS messages (
	run      TEXT NOT NULL,
	key      TEXT NOT NULL,
	topic    TEXT NOT NULL,
	envelope TEXT NOT NULL,
	seq      BIGINT NOT NULL,
	sent     BIGINT NOT NULL,
	PRIMARY KEY (run, key)
);
CREATE UNIQUE INDEX IF NOT EXISTS messages_by_seq ON messages (seq);
CREATE INDEX IF NOT EXISTS messages_by_topic ON messages (run, topic, seq);
`

// postgresSequence makes the database give seq to each new message, because Postgres runs writers at the same time and two of them can compute one number.
// The trigger also tells the address of the message to every connection that listens. The database sends that at the commit of the insert, so no reader hears of a message that it cannot see.
const postgresSequence = `
CREATE SEQUENCE IF NOT EXISTS messages_seq;
CREATE OR REPLACE FUNCTION take_messages_seq() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	NEW.seq := nextval('messages_seq');
	PERFORM pg_notify('` + wakeChannel + `', NEW.run || ' ' || NEW.topic);
	RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS messages_seq ON messages;
CREATE TRIGGER messages_seq BEFORE INSERT ON messages FOR EACH ROW EXECUTE FUNCTION take_messages_seq();
`

const (
	// insertMessage names the key as the one conflict that inserts nothing, so any other conflict is an error and no message is lost in silence.
	// The number is the time of the send, or the next one after the highest number. So a number is not used again after its message is deleted, and Follow finds each new message above the last one.
	insertMessage = `INSERT INTO messages (run, key, topic, envelope, seq, sent)
SELECT CAST($1 AS TEXT), CAST($2 AS TEXT), CAST($3 AS TEXT), CAST($4 AS TEXT), CASE WHEN MAX(seq) >= CAST($5 AS BIGINT) THEN MAX(seq) + 1 ELSE CAST($5 AS BIGINT) END, CAST($5 AS BIGINT) FROM messages WHERE true
ON CONFLICT (run, key) DO NOTHING`
	readNumbers  = `SELECT seq FROM messages WHERE run = $1 AND topic IN %s ORDER BY seq`
	readKey      = `SELECT seq FROM messages WHERE run = $1 AND key = $2`
	readMessage  = `SELECT run, key, topic, envelope, seq, sent FROM messages WHERE run = $1 AND seq = $2`
	readTopic    = `SELECT run, key, topic, envelope, seq, sent FROM messages WHERE run = $1 AND topic = $2 ORDER BY seq`
	readRuns     = `SELECT run, MAX(seq) FROM messages GROUP BY run ORDER BY run`
	deleteOfARun = `DELETE FROM messages WHERE run = $1 AND seq <= $2`
)

// Message is one message to a run. The key names it within the run. Seq is its place in the order of the store, and Sent the time of the send in milliseconds. Put sets both.
type Message struct {
	Run      string
	Key      string
	Topic    string
	Envelope json.RawMessage
	Seq      int64
	Sent     time.Time
}

// Held is a run that has messages, with the highest number of them.
type Held struct {
	Run  string
	Last int64
}

// Store holds the messages to the runs of one state folder.
type Store struct {
	database config.Database
	dir      string
	waits    *waits

	mu sync.Mutex
	db *sql.DB
}

// At returns the store of a state folder, which opens at its first use, so a command that uses no message opens no file.
func At(database config.Database, stateDir string) *Store {
	return &Store{database: database, dir: stateDir, waits: newWaits()}
}

// Open returns the store of a state folder and opens it. On SQLite the messages are in inbox.db in the folder, which must exist. On Postgres they are in the schema beehest.
func Open(ctx context.Context, database config.Database, stateDir string) (*Store, error) {
	opened := At(database, stateDir)
	_, err := opened.handle(ctx)

	return opened, err
}

// Ready opens the store when nothing has yet. It stores no message, so a caller whose Ready fails knows that its message is not there.
func (s *Store) Ready(ctx context.Context) error {
	_, err := s.handle(ctx)

	return err
}

// handle returns the open database, and opens it when nothing has yet. A caller that is canceled ends its own open, and the next caller opens it again.
func (s *Store) handle(ctx context.Context) (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		return s.db, nil
	}

	db, err := store.Open(ctx, s.database, s.dir, file())
	if err != nil {
		return nil, fmt.Errorf("the inbox: %w", err)
	}

	s.db = db

	return db, nil
}

// file describes the file and the tables of the store.
func file() store.SQLiteFile {
	return store.SQLiteFile{
		Name:     FileName,
		Store:    storeName,
		Schema:   schema,
		Postgres: postgresSequence,
		Version:  schemaVersion,
		Owned:    []string{"messages"},
		BusyMs:   busyTimeoutMs,
	}
}

// Close closes the store. A later use opens it again.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	db := s.db
	s.db = nil

	if db == nil {
		return nil
	}

	return db.Close()
}

// Put stores a message and then wakes the waits of this process for it. A second message to the run with the same key stores nothing, so a send can run again.
func (s *Store) Put(ctx context.Context, msg Message) error {
	db, err := s.handle(ctx)
	if err == nil {
		_, err = db.ExecContext(ctx, insertMessage, msg.Run, msg.Key, msg.Topic, string(msg.Envelope), time.Now().UnixMilli())
	}

	if err == nil {
		s.waits.wake(addressOf(msg.Run, msg.Topic))
	}

	return wrapped("store a message to run "+msg.Run, err)
}

// Oldest returns the oldest message to a run on one of the topics whose number is not in taken, and false when there is none. Topics must not be empty.
// taken is a set and not a highest number: on Postgres a message with a lower number can commit after one with a higher number.
func (s *Store) Oldest(ctx context.Context, run string, topics []string, taken map[int64]bool) (Message, bool, error) {
	list, args := store.InList(firstTopic, topics)

	numbers, err := query(ctx, s, readNumber, fmt.Sprintf(readNumbers, list), append([]any{run}, args...)...)
	for i := 0; err == nil && i < len(numbers); i++ {
		if taken[numbers[i]] {
			continue
		}

		found, readErr := query(ctx, s, scanMessage, readMessage, run, numbers[i])
		if readErr == nil && len(found) == 1 {
			return found[0], true, nil
		}

		err = readErr
	}

	return Message{}, false, wrapped("read the messages to run "+run, err)
}

// Has reports whether the store holds the message to a run with the key.
func (s *Store) Has(ctx context.Context, run, key string) (bool, error) {
	found, err := query(ctx, s, readNumber, readKey, run, key)

	return len(found) > 0, wrapped("read the messages to run "+run, err)
}

// Topic returns every message to a run on a topic, the oldest first.
func (s *Store) Topic(ctx context.Context, run, topic string) ([]Message, error) {
	all, err := query(ctx, s, scanMessage, readTopic, run, topic)

	return all, wrapped("read the messages to run "+run, err)
}

// Runs lists the runs that have messages.
func (s *Store) Runs(ctx context.Context) ([]Held, error) {
	all, err := query(ctx, s, scanHeld, readRuns)

	return all, wrapped("list the runs with messages", err)
}

// Forget deletes every message of the runs, in one transaction.
func (s *Store) Forget(ctx context.Context, runs []string) error {
	all := make([]Held, len(runs))
	for i, run := range runs {
		all[i] = Held{Run: run, Last: math.MaxInt64}
	}

	return s.ForgetHeld(ctx, all)
}

// ForgetHeld deletes the messages of each run up to its last one, in one transaction. A message that came after Runs listed the run stays.
func (s *Store) ForgetHeld(ctx context.Context, runs []Held) error {
	if len(runs) == 0 {
		return nil
	}

	db, err := s.handle(ctx)
	if err == nil {
		err = deleteHeld(ctx, db, runs)
	}

	return wrapped("delete the messages of old runs", err)
}

// deleteHeld is the transaction of ForgetHeld.
func deleteHeld(ctx context.Context, db *sql.DB, runs []Held) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	for _, run := range runs {
		if _, err := tx.ExecContext(ctx, deleteOfARun, run.Run, run.Last); err != nil {
			return errors.Join(wrapped("run "+run.Run, err), tx.Rollback())
		}
	}

	return tx.Commit()
}

// missing reports whether the state folder is there and the file of the store is not, so a read has nothing to find and makes no file.
func (s *Store) missing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil || s.database.Postgres() {
		return false
	}

	_, folderErr := os.Stat(s.dir)
	_, fileErr := os.Stat(filepath.Join(s.dir, FileName))

	return folderErr == nil && errors.Is(fileErr, fs.ErrNotExist)
}

// query reads every row of a query with scan. A store with no file has no rows.
func query[T any](ctx context.Context, s *Store, scan func(*sql.Rows) (T, error), text string, args ...any) ([]T, error) {
	if s.missing() {
		return nil, nil
	}

	db, err := s.handle(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := db.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	return scanAll(rows, scan)
}

// scanAll reads each row with scan.
func scanAll[T any](rows *sql.Rows, scan func(*sql.Rows) (T, error)) ([]T, error) {
	var all []T

	for rows.Next() {
		one, err := scan(rows)
		if err != nil {
			return nil, err
		}

		all = append(all, one)
	}

	return all, rows.Err()
}

// readNumber reads a row that is one number.
func readNumber(rows *sql.Rows) (int64, error) {
	var number int64

	err := rows.Scan(&number)

	return number, err
}

// scanHeld reads a row of readRuns.
func scanHeld(rows *sql.Rows) (Held, error) {
	var one Held

	err := rows.Scan(&one.Run, &one.Last)

	return one, err
}

// scanMessage reads a row that is a message.
func scanMessage(rows *sql.Rows) (Message, error) {
	var (
		one      Message
		envelope string
		sent     int64
	)

	err := rows.Scan(&one.Run, &one.Key, &one.Topic, &envelope, &one.Seq, &sent)
	one.Envelope, one.Sent = json.RawMessage(envelope), time.UnixMilli(sent).UTC()

	return one, err
}

// wrapped says what failed, and is nil when nothing did.
func wrapped(what string, err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("%s: %w", what, err)
}

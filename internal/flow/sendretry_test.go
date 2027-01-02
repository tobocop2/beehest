package flow

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/storetest"
)

// tellFlow is a file whose child sends one message to its parent. The parent takes it after the child ended.
const tellFlow = `def child(item):
    send(to = "parent", topic = "found", value = "x", name = "tell")

def main(item):
    k = spawn(items = ["21"], entry = "child", name = "fan")
    gather(k, name = "all", failure = "return")
    m = recv("found", timeout = "5s", name = "answer")
    command(name = "got", run = ["got", str(m.value), str(m.timed_out)])
`

const (
	// triedAgain is the text that the log holds once for each new try of a step.
	triedAgain = "step failed, retrying"
	// hideMessages and showMessages take the table of the messages away and give it back, so each read and each write of the inbox fails in between.
	hideMessages = `ALTER TABLE messages RENAME TO away`
	showMessages = `ALTER TABLE away RENAME TO messages`
)

// foundMessages counts the messages of the topic found on the inbox of the harness.
func foundMessages(t *testing.T, db *sql.DB) int {
	t.Helper()

	var count int

	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM messages WHERE topic = 'found'`).Scan(&count))

	return count
}

// sendTriedAgain waits until the log has a new try of a step, and fails the test when the run of the item ended without one. It reads no inbox, because the test broke it.
func sendTriedAgain(t *testing.T, h *harness, engine *Engine, item string) {
	t.Helper()

	waitOn(t, condition(func() bool {
		sender, found, err := latestRun(engine.store(), item)

		return countIn(t, h, triedAgain) > 0 || err == nil && found && sender.terminal()
	}))
	require.Positive(t, countIn(t, h, triedAgain), "the send failed at its first error")
}

// The server ends the connection of the first two inserts of a message, as a restart of the database does.
func TestSend_AConnectionThatTheServerEndsLosesNoMessageAndFailsNoRun(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	h.flowIs(t, tellFlow)
	engine := h.engine(t)

	for _, statement := range []string{
		`CREATE SEQUENCE public.tries`,
		`CREATE FUNCTION public.cut() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.topic = 'found' AND nextval('public.tries') <= 2 THEN PERFORM pg_terminate_backend(pg_backend_pid()); PERFORM pg_sleep(1); END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER a_cut BEFORE INSERT ON beehest.messages FOR EACH ROW EXECUTE FUNCTION public.cut()`,
	} {
		storetest.Exec(t, h.opts.Database, statement)
	}

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)
	assert.Equal(t, []string{"got x False"}, h.commands.ranBy(testItem))
	assert.Equal(t, 2, countIn(t, h, triedAgain))

	var stored int

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM beehest.messages WHERE topic = 'found'`).Scan(&stored))
	assert.Equal(t, 1, stored)
}

func TestSend_AStoreErrorOnSQLiteIsTriedAgainAndTheMessageIsStoredOnce(t *testing.T) {
	t.Parallel()

	// Each case starts a fault of the inbox and returns its end.
	for name, start := range map[string]func(t *testing.T, db *sql.DB) (end func()){
		"the read and the write fail": func(t *testing.T, db *sql.DB) func() {
			t.Helper()

			_, err := db.ExecContext(t.Context(), hideMessages)
			require.NoError(t, err)

			return func() {
				_, err := db.ExecContext(t.Context(), showMessages)
				require.NoError(t, err)
			}
		},
		// The case takes as long as the busy timeout, 30 seconds.
		"a lock is held longer than the busy timeout": func(t *testing.T, db *sql.DB) func() {
			t.Helper()

			conn, err := db.Conn(t.Context())
			require.NoError(t, err)

			_, err = conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`)
			require.NoError(t, err)

			return func() {
				_, err := conn.ExecContext(t.Context(), `COMMIT`)
				require.NoError(t, err)
				require.NoError(t, conn.Close())
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.flowIs(t, tellFlow)
			engine := h.engine(t)
			db := inboxSQL(t, h)

			end := start(t, db)
			done := runInBackground(engine, testItem)
			sendTriedAgain(t, h, engine, "21")
			end()

			require.NoError(t, receive(t, done).err)
			assert.Equal(t, []string{"got x False"}, h.commands.ranBy(testItem))
			assert.Equal(t, 1, foundMessages(t, db))
		})
	}
}

// sendTo runs a file that sends one message to its parent as the test run, with the run named as the parent, and returns the channel of its error.
func sendTo(t *testing.T, engine *Engine, parent string) <-chan error {
	t.Helper()

	file := writeFlow(t, bodyFlow(`send(to = "parent", topic = "found", value = "x", name = "tell")`))
	pinned, err := moduleChecker(t).Pin(file)
	require.NoError(t, err)

	handle, err := dbos.RunWorkflow(engine.ctx, engine.item, ItemInput{Item: testItem, Project: testProject, File: file, Files: pinned, Parent: parent}, dbos.WithWorkflowID(testRun))
	require.NoError(t, err)

	done := make(chan error, 1)

	go func() {
		_, err := handle.GetResult()
		done <- err
	}()

	return done
}

// retryingAfter starts an engine over the harness whose first wait between two tries of a send is the time.
func retryingAfter(t *testing.T, h *harness, wait time.Duration) *Engine {
	t.Helper()

	return h.engineWith(t, func(e *Engine) { e.deps.Clock.Poll = wait })
}

func TestSend_AStoreThatStaysBrokenFailsTheRunAfterTheLastTry(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := retryingAfter(t, h, time.Millisecond)

	_, err := inboxSQL(t, h).ExecContext(t.Context(), hideMessages)
	require.NoError(t, err)

	err = receive(t, sendTo(t, engine, "item-21-r1"))
	require.ErrorContains(t, err, "read the messages to run item-21-r1")
	assert.Equal(t, sendRetries, countIn(t, h, triedAgain))
}

// retryDelay finds the wait before a new try of a step in a line of the log.
var retryDelay = regexp.MustCompile(triedAgain + `.* delay=(\S+)`)

// waitsBetweenTries are the waits before the new tries of the steps that the log of the harness holds, in their order.
func waitsBetweenTries(t *testing.T, h *harness) []time.Duration {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(h.opts.StateDir, logFileName))
	require.NoError(t, err)

	var waits []time.Duration

	for _, found := range retryDelay.FindAllSubmatch(data, -1) {
		wait, err := time.ParseDuration(string(found[1]))
		require.NoError(t, err)

		waits = append(waits, wait)
	}

	return waits
}

// The waits are 1, 2, 4, 8 and 16 polls and then nine times 30 polls. The poll of an engine is one second, so a send keeps trying for five minutes. The library moves each wait by up to a twentieth.
func TestSend_TheWaitsBetweenTheTriesLast301PollsInAll(t *testing.T) {
	t.Parallel()

	const poll = time.Millisecond

	h := newHarness(t)
	engine := retryingAfter(t, h, poll)

	_, err := inboxSQL(t, h).ExecContext(t.Context(), hideMessages)
	require.NoError(t, err)
	require.Error(t, receive(t, sendTo(t, engine, "item-21-r1")))

	var total time.Duration

	waits := waitsBetweenTries(t, h)
	for _, wait := range waits {
		total += wait
	}

	require.Len(t, waits, sendRetries)
	assert.InEpsilon(t, 301*poll, total, 0.05, "the waits were %s", waits)
}

func TestSend_ARefusalIsNotTriedAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := retryingAfter(t, h, time.Millisecond)

	require.ErrorContains(t, receive(t, sendTo(t, engine, "item-99-r1")), "the store has no such run")
	assert.Zero(t, countIn(t, h, triedAgain))
}

func TestSend_ACancelEndsTheWaitForTheNextTryAndRecordsNoSend(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := retryingAfter(t, h, time.Hour)
	client := h.client(t, testVersion)
	db := inboxSQL(t, h)

	_, err := db.ExecContext(t.Context(), hideMessages)
	require.NoError(t, err)

	done := sendTo(t, engine, "item-21-r1")
	sendTriedAgain(t, h, engine, testItem)
	require.NoError(t, dbos.CancelWorkflow(client.flow, testRun))
	h.tick(t) // the status tick ends the runs that another process canceled
	require.Error(t, receive(t, done), "the next try is an hour away")
	assert.Equal(t, 1, countIn(t, h, triedAgain))

	steps, err := dbos.GetWorkflowSteps(client.flow, testRun)
	require.NoError(t, err)
	assert.False(t, hasStep(steps, "send:tell#1"), "a resume runs the send again")

	_, err = db.ExecContext(t.Context(), showMessages)
	require.NoError(t, err)
	assert.Zero(t, foundMessages(t, db))
}

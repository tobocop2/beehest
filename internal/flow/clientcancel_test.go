package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockedInserts counts the inserts of a message that wait for a lock in the database of the reader.
const blockedInserts = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'INSERT INTO messages%'`

func TestClient_ACanceledCommandEndsItsBlockedSendAndNamesTheKeyThatRepeatsIt(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		command string
		send    func(c *Client) error
	}{
		"send": {"beehest send", func(c *Client) error {
			_, err := c.Send(testItem, Outgoing{Topic: "go", Key: "k1", Value: []byte(`"x"`)})

			return err
		}},
		"say": {"beehest say", func(c *Client) error {
			_, err := c.Say(testItem, TalkMessage{Key: "k1", Sender: "cli:ann", Text: "x"})

			return err
		}},
		"answer":           {"beehest answer", func(c *Client) error { return c.Reply(testItem, Reply{Text: "x", Key: "k1"}) }},
		"answer with note": {"beehest answer", func(c *Client) error { return c.Reply(testItem, Reply{Text: "x", Note: "y", Key: "k1"}) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := postgresHarness(t)
			h.flowIs(t, waitFlow)
			engine := h.engine(t)

			runInBackground(engine, testItem)
			waitOn(t, ownerAsks(t, h))

			opts := h.opts
			opts.Version = testVersion
			opts.Database = sameDatabase(t, h.opts.Database)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			client, err := OpenClient(ctx, opts, ReleaseDeps{})
			require.NoError(t, err)

			db := engine.ledger.DB()
			lock, err := db.BeginTx(t.Context(), nil)
			require.NoError(t, err)

			defer func() { require.NoError(t, lock.Rollback()) }()

			_, err = lock.ExecContext(t.Context(), `LOCK TABLE beehest.messages IN SHARE MODE`)
			require.NoError(t, err)

			done := make(chan error, 1)

			go func() { done <- test.send(client) }()

			waitOn(t, condition(func() bool {
				var blocked int

				return db.QueryRowContext(t.Context(), blockedInserts).Scan(&blocked) == nil && blocked > 0
			}))
			cancel()

			err = receive(t, done)
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "To repeat the command, put --key k1 directly after "+test.command+", so")
			require.NoError(t, client.Close())
		})
	}
}

// The table lock holds each insert. The first answer ends with its own context, and the same client then sends the answer.
func TestClient_AnAnswerThatEndsWithItsContextLeavesTheClientOpen(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	h.flowIs(t, waitFlow)
	engine := h.engine(t)

	runInBackground(engine, testItem)
	waitOn(t, ownerAsks(t, h))

	client := h.client(t, testVersion)
	db := engine.ledger.DB()
	lock, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	_, err = lock.ExecContext(t.Context(), `LOCK TABLE beehest.messages IN SHARE MODE`)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		_, err := client.AnswerWithin(ctx, testItem, Reply{Text: "x", Key: "k1"})
		done <- err
	}()

	waitOn(t, condition(func() bool {
		var blocked int

		return db.QueryRowContext(t.Context(), blockedInserts).Scan(&blocked) == nil && blocked > 0
	}))
	cancel()

	var unsure *UnsureSendError

	require.ErrorAs(t, receive(t, done), &unsure)
	assert.Equal(t, "k1", unsure.Key)
	require.NoError(t, lock.Rollback())

	_, err = client.AnswerWithin(t.Context(), testItem, Reply{Text: "x", Key: "k1"})
	require.NoError(t, err)
}

func TestClient_AnInboxThatDoesNotOpenStoredNothingSoTheErrorNamesNoRepeat(t *testing.T) {
	t.Parallel()

	client := &Client{flow: idleEngine(t, newHarness(t)).ctx, inbox: brokenInbox(t)}

	began := false
	err := client.put("beehest send", "k1", func() error {
		began = true

		return nil
	})
	require.ErrorContains(t, err, "the inbox")

	var unsure *UnsureSendError

	assert.NotErrorAs(t, err, &unsure)
	assert.False(t, began, "the write must not begin")
}

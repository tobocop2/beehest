package flow

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/inbox"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	// takeStep is the step that records one take from the inbox of the run: the message, or that the wait ended with none.
	takeStep = "inbox:take"
	// slowLook is the most time between two reads of the inbox by one wait. A wait reads when a wake comes, and this read finds a message whose wake was lost.
	slowLook = time.Minute
	// takeFailures is how many reads of the inbox in a row can fail before the take fails. With the poll of one second a wait outlives a restart of the database.
	takeFailures = 300
)

// takenMessage is the record of one take. Seq is the number of the message in the store. Run is the run that took it, so a fork that replays the record does not count the number as its own.
type takenMessage struct {
	Run      string   `json:"run"`
	Seq      int64    `json:"seq,omitempty"`
	Message  envelope `json:"message,omitzero"`
	TimedOut bool     `json:"timed_out,omitempty"`
}

// take returns the oldest message of the topics that the run did not take, and waits for one until the time. timedOut is true when none came.
// The take is one recorded step, and that record is the only mark that the message is taken: a cancel or a crash in the step leaves the message unread, and a rewind that drops the step gives it back.
func (s *script) take(topics []string, until time.Time) (got envelope, timedOut bool, err error) {
	run := workflowID(s.ctx)

	record, err := runStep(s.e, s.ctx, takeStep, func(ctx context.Context) (takenMessage, error) {
		return s.e.oldestBefore(ctx, inboxWait{run: run, topics: topics, read: s.messages, until: until})
	})
	if err != nil {
		return envelope{}, false, fmt.Errorf("item %s receives on topic %s: %w", s.in.Item, strings.Join(topics, ", "), err)
	}

	if record.Run == run && !record.TimedOut {
		s.markRead(record.Seq)
	}

	return record.Message, record.TimedOut, nil
}

// markRead keeps the number of a message that a recorded step of the run took.
func (s *script) markRead(seq int64) {
	if s.messages == nil {
		s.messages = map[int64]bool{}
	}

	s.messages[seq] = true
}

// inboxWait is what one take waits for: a message to the run on one of the topics whose number is not in read, until the time.
type inboxWait struct {
	run    string
	topics []string
	read   map[int64]bool
	until  time.Time
}

// oldestBefore looks for a message at once and then after each wake until the time. It subscribes before the first look, so a message that comes between the look and the sleep wakes it.
// The time is on the wall clock, so a machine that slept past it ends the wait at the next beat of followInbox.
// A read that fails is tried again at the next poll, up to takeFailures reads in a row.
func (e *Engine) oldestBefore(ctx context.Context, wait inboxWait) (takenMessage, error) {
	wake, release := e.inbox.Subscribe(wait.run, wait.topics, wait.until)
	defer release()

	for failures := 0; ; {
		taken, done, err := e.lookInbox(ctx, wait)
		if done || err != nil && (ctx.Err() != nil || failures == takeFailures) {
			return taken, err
		}

		failures = e.failedInARow(ctx, wait.run, failures, err)

		if err := e.untilLook(ctx, wake, wait.until, err != nil); err != nil {
			return takenMessage{}, err
		}
	}
}

// lookInbox is one look at the inbox. done is true when it found a message or the time of the wait is over.
func (e *Engine) lookInbox(ctx context.Context, wait inboxWait) (taken takenMessage, done bool, err error) {
	msg, found, err := e.inbox.Oldest(ctx, wait.run, wait.topics, wait.read)

	switch {
	case err != nil:
		return takenMessage{}, false, err
	case found:
		taken, err = takenOf(wait.run, msg)

		return taken, true, err
	}

	return takenMessage{Run: wait.run, TimedOut: true}, !e.deps.Clock.reading().Before(wait.until), nil
}

// failedInARow counts the failed reads in a row after one more read, and logs the first of them.
func (e *Engine) failedInARow(ctx context.Context, run string, before int, err error) int {
	if err == nil {
		return 0
	}

	if before == 0 {
		e.logger.WarnContext(ctx, "cannot read the inbox of the run; the wait tries again", "run", run, "error", err)
	}

	return before + 1
}

// untilLook waits for the next look: a wake, the time of the wait, or slowLook. A look after a failed read comes one poll later.
func (e *Engine) untilLook(ctx context.Context, wake <-chan struct{}, until time.Time, failed bool) error {
	if failed {
		return proc.Sleep(ctx, e.inboxPoll())
	}

	timer := time.NewTimer(min(cmp.Or(e.deps.Clock.Look, slowLook), max(until.Sub(e.deps.Clock.reading()), shortestReceive)))
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return errors.Join(ctx.Err(), context.Cause(ctx))
	case <-wake:
	case <-timer.C:
	}

	return nil
}

// inboxPoll is the time between two beats of followInbox.
func (e *Engine) inboxPoll() time.Duration { return cmp.Or(e.deps.Clock.Poll, followPoll) }

// followInbox starts the one follower of the inbox that wakes the waits of this engine, and stops it when the engine shuts down.
func (e *Engine) followInbox() {
	ctx, stop := context.WithCancel(e.ctx)
	beat := inbox.Beat{Every: e.inboxPoll(), Now: e.deps.Clock.reading}

	e.tickRun.Go(func() { e.inbox.Follow(ctx, beat, e.logger) })
	e.tickRun.Go(func() {
		<-e.tickEnd
		stop()
	})
}

// takenOf reads the envelope of a stored message.
func takenOf(run string, msg inbox.Message) (takenMessage, error) {
	taken := takenMessage{Run: run, Seq: msg.Seq}

	if err := json.Unmarshal(msg.Envelope, &taken.Message); err != nil {
		return takenMessage{}, fmt.Errorf("read the message %s: %w", msg.Key, err)
	}

	return taken, nil
}

// putMessage stores an envelope on the inbox of a run. A second one with the same key stores nothing.
func putMessage(ctx context.Context, box *inbox.Store, run, key string, env envelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("encode the message %s: %w", key, err)
	}

	return box.Put(ctx, inbox.Message{Run: run, Key: key, Topic: env.Topic, Envelope: raw})
}

// sendKey is the key of a message that a workflow file sends: its id, the time that the store made the sending run, and a hash of its topic and value.
// The time tells two runs apart that had one id, one after the retention deleted the other. The hash lets a run that a resume took back send another value from the same step.
func (e *Engine) sendKey(env envelope) (string, error) {
	rows, err := e.store().Exact(dbos.WithFilterWorkflowIDs(env.Sender))
	if err != nil {
		return "", fmt.Errorf("read the run %s that sends: %w", env.Sender, err)
	}

	if len(rows) == 0 {
		return "", fmt.Errorf("the run %s that sends is not in the store", env.Sender)
	}

	sum := sha256.Sum256([]byte(env.Topic + "\n" + string(env.Value)))

	return strings.Join([]string{env.ID, strconv.FormatInt(rows[0].CreatedAt.UnixMilli(), 10), hex.EncodeToString(sum[:])}, "."), nil
}

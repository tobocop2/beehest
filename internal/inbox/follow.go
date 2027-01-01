package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/store"
)

const (
	// wakeChannel is the channel on which the trigger of the Postgres table tells the address of each new message.
	wakeChannel = "beehest_inbox"
	listen      = `LISTEN ` + wakeChannel
	readNew     = `SELECT run, topic, seq FROM messages WHERE seq > $1 ORDER BY seq`
	readWaiting = `SELECT run, topic, seq FROM messages WHERE run IN %s`
	// firstRun is the number of the first argument of readWaiting.
	firstRun = 1
	// closeTime is the most time that the close of the LISTEN connection takes.
	closeTime = time.Second
)

// Subscribe registers a wait. Call it before the first read of the store: a message that comes after that read then fills wake.
// A wake can come with no new message, so read the store after each one. Call release when the wait is over.
func (s *Store) Subscribe(wait Wait) (wake <-chan struct{}, release func()) {
	filled := s.waits.add(wait)

	return filled, func() { s.waits.remove(filled) }
}

// Beat is the time that Follow keeps: Every is the time between two looks, Safety the time between two safety reads, and Now is the clock that ends a wait.
type Beat struct {
	Every  time.Duration
	Safety time.Duration
	Now    func() time.Time
}

// Follow wakes the waits of this process until ctx ends: those that have a new message, also from another process, and those whose time is over.
// On Postgres the database tells each new message to one connection. On SQLite one read for all waits looks for new messages at each beat.
func (s *Store) Follow(ctx context.Context, beat Beat, logger *slog.Logger) {
	var listener sync.WaitGroup
	defer listener.Wait()

	news := func(context.Context) {}

	if s.database.Postgres() {
		listener.Go(func() { s.listenAgain(ctx, beat.Every, logger) })
	} else {
		news = s.wakeNew(logger)
	}

	missed := s.wakeMissed(beat.Safety, logger)

	for proc.Sleep(ctx, beat.Every) == nil {
		s.waits.wakeEnded(beat.Now())
		news(ctx)
		missed(ctx)
	}
}

// wakeMissed returns the safety read: each time that every has passed, one read for all open waits wakes those that have a message, in case the wake for it was lost.
func (s *Store) wakeMissed(every time.Duration, logger *slog.Logger) func(context.Context) {
	last, reads := time.Now(), outage{logger: logger, what: "cannot look for the messages of the waiting runs; the next look tries again"}

	return func(ctx context.Context) {
		if time.Since(last) < every {
			return
		}

		waiting, err := s.ofOpenWaits(ctx)
		reads.note(ctx, err)

		if err == nil {
			last = time.Now()
		}

		for _, one := range waiting {
			s.waits.wakeUnread(one)
		}
	}
}

// ofOpenWaits reads the address and the number of each message to the runs that wait.
func (s *Store) ofOpenWaits(ctx context.Context) ([]Message, error) {
	runs := s.waits.runs()
	if len(runs) == 0 {
		return nil, nil
	}

	list, args := store.InList(firstRun, runs)

	return query(ctx, s, scanAddress, fmt.Sprintf(readWaiting, list), args...)
}

// wakeNew returns the look at each beat: it wakes the waits of the messages that came after the last look. SQLite commits the numbers in their order, so the highest one marks the place.
func (s *Store) wakeNew(logger *slog.Logger) func(context.Context) {
	last, reads := int64(0), outage{logger: logger, what: "cannot look for new messages to the runs; the next look tries again"}

	return func(ctx context.Context) {
		fresh, err := query(ctx, s, scanAddress, readNew, last)
		reads.note(ctx, err)

		for _, one := range fresh {
			s.waits.wake(addressOf(one.Run, one.Topic))
			last = one.Seq
		}
	}
}

// listenAgain listens until ctx ends, and connects again one beat after each loss of the connection.
func (s *Store) listenAgain(ctx context.Context, every time.Duration, logger *slog.Logger) {
	link := &outage{logger: logger, what: "lost the connection that tells new messages to the runs; it connects again"}

	for more := true; more; more = proc.Sleep(ctx, every) == nil {
		link.note(ctx, s.listen(ctx, func() { link.note(ctx, nil) }))
	}
}

// listen wakes the waits of each message that the database tells, until the connection is lost or ctx ends. The connection is not one of the pool, so the pool keeps its size.
// Once it listens it calls ready and wakes every wait, because a message that came before it told nobody.
func (s *Store) listen(ctx context.Context, ready func()) error {
	conn, err := s.dial(ctx)
	if err == nil {
		defer hangUp(ctx, conn)

		_, err = conn.Exec(ctx, listen)
	}

	if err == nil {
		ready()
		s.waits.wakeAll()
	}

	for err == nil {
		var told *pgconn.Notification
		if told, err = conn.WaitForNotification(ctx); err == nil {
			s.waits.wake(told.Payload)
		}
	}

	return errors.New(s.database.Redact(err.Error()))
}

// dial opens one connection to the database, outside the pool.
func (s *Store) dial(ctx context.Context) (*pgx.Conn, error) {
	setup, err := s.database.Connection()
	if err != nil {
		return nil, err
	}

	return pgx.ConnectConfig(ctx, setup)
}

// hangUp closes the LISTEN connection, also after the end of ctx. An error changes nothing: the server frees the connection when its socket closes.
func hangUp(ctx context.Context, conn *pgx.Conn) {
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTime)
	defer cancel()

	_ = conn.Close(closing)
}

// outage logs the first of the failures in a row.
type outage struct {
	logger *slog.Logger
	what   string
	open   bool
}

// note takes the result of one try. A failure after the end of ctx is no outage.
func (o *outage) note(ctx context.Context, err error) {
	if err != nil && !o.open && ctx.Err() == nil {
		o.logger.WarnContext(ctx, o.what, "error", err)
	}

	o.open = err != nil
}

// scanAddress reads a row of readNew or readWaiting.
func scanAddress(rows *sql.Rows) (Message, error) {
	var one Message

	err := rows.Scan(&one.Run, &one.Topic, &one.Seq)

	return one, err
}

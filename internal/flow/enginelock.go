package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// engineLockKey is the key of the advisory lock that one engine holds on a Postgres database for as long as it runs. The schema lock of the stores has another key.
	engineLockKey = 4_131_305
	// tryEngineLock takes the session lock when it is free and says whether it did.
	tryEngineLock = `SELECT pg_try_advisory_lock($1)`
	// ownSession reads the name of the session that asks.
	ownSession = `SELECT pid, backend_start FROM pg_stat_activity WHERE pid = pg_backend_pid()`
	// endSession ends the session of that name and counts it. The count is 0 when the server has no such session any more.
	endSession = `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE pid = $1 AND backend_start = $2`

	// lockLook is the time between two pings on the connection of the lock. The end of the connection is seen at once, and the ping finds a server that went silent.
	lockLook = 5 * time.Second
	// lockAnswer is the longest that one ping, and one try to take the lock again, waits for the server.
	lockAnswer = 2 * time.Second
	// lockRetry is the time between two tries to take the lock again.
	lockRetry = 500 * time.Millisecond
	// lockGiveUp is how long an engine tries to take its lock again while the server does not answer.
	lockGiveUp = 45 * time.Second
)

var (
	// errLockTaken says that a session of another engine holds the lock.
	errLockTaken = errors.New("another engine holds the lock")
	// errOldSession says that the server still had the old session of this engine. The server ends it now.
	errOldSession = errors.New("the server still ends the old connection of this engine")
)

// session names one session of the server. The server gives a process id to a later session again, and the start time tells the two apart.
type session struct {
	pid     int32
	started time.Time
}

// engineLock is the lock that one engine holds on a Postgres database. The nil lock is the one of SQLite, where the lock of the state folder serves.
type engineLock struct {
	database config.Database
	logger   *slog.Logger
	giveUp   time.Duration
	// onBack runs when the lock is held again and returns the number of log lines that the outage held back.
	onBack func() int
	// held is the session that holds the lock, or the last one that asked for it. Only the watch reads it.
	held session
	// lost closes when the engine gave the lock up, and why is the reason then.
	lost chan struct{}
	why  error
	stop context.CancelFunc
	done chan struct{}
}

// holdDatabase takes the engine lock of the database and watches it until release. The lock lives on one connection of its own, outside the pool,
// so it is held while the pool is busy, and the server frees it when this process dies. A SQLite database has no lock to take, so it gives the nil lock.
// A server that does not answer, and a lock that another engine holds, are refused with the host and never the password.
func holdDatabase(ctx context.Context, database config.Database, giveUp time.Duration, logger *slog.Logger, onBack func() int) (*engineLock, error) {
	if !database.Postgres() {
		return nil, nil //nolint:nilnil // the nil lock is the lock of SQLite
	}

	conn, own, err := takeFirst(ctx, database)
	if err != nil {
		return nil, err
	}

	watching, stop := context.WithCancel(context.WithoutCancel(ctx))
	lock := &engineLock{
		database: database, logger: logger, giveUp: cmp.Or(giveUp, lockGiveUp), onBack: onBack, held: own,
		lost: make(chan struct{}), stop: stop, done: make(chan struct{}),
	}

	go lock.watch(watching, conn)

	return lock, nil
}

// takeFirst takes the lock at the start of an engine, and names the host when it cannot.
func takeFirst(ctx context.Context, database config.Database) (*pgx.Conn, session, error) {
	conn, own, err := openSession(ctx, database)
	if err == nil {
		err = tryLock(ctx, conn)
	}

	if err == nil {
		return conn, own, nil
	}

	closeConn(ctx, conn)

	if errors.Is(err, errLockTaken) {
		return nil, session{}, fmt.Errorf("another engine holds this database at %s. Stop that engine, or point this one at another database", database.Host())
	}

	return nil, session{}, unreached(database, err)
}

// openSession connects to the server and reads the name of the session. The connection is nil when the connect failed, and the caller closes it in every case.
func openSession(ctx context.Context, database config.Database) (*pgx.Conn, session, error) {
	var own session

	conn, err := pgx.Connect(ctx, database.URL())
	if err == nil {
		err = conn.QueryRow(ctx, ownSession).Scan(&own.pid, &own.started)
	}

	return conn, own, err
}

// tryLock asks for the lock on the connection. It gives errLockTaken when another session holds the lock.
func tryLock(ctx context.Context, conn *pgx.Conn) error {
	var free bool

	err := conn.QueryRow(ctx, tryEngineLock, engineLockKey).Scan(&free)
	if err == nil && !free {
		return errLockTaken
	}

	return err
}

// closeConn closes a connection that the connect may not have made. Closing the connection frees the session lock. A close that fails leaves a dead connection, whose lock the server frees.
func closeConn(ctx context.Context, conn *pgx.Conn) {
	if conn == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockAnswer)
	defer cancel()

	_ = conn.Close(ctx)
}

// Lost returns the channel that closes when this engine gave the lock up. On SQLite it never closes.
func (l *engineLock) Lost() <-chan struct{} {
	if l == nil {
		return nil
	}

	return l.lost
}

// reason is why this engine gave the lock up. It is nil while the engine holds the lock.
func (l *engineLock) reason() error {
	if isClosed(l.Lost()) {
		return l.why
	}

	return nil
}

// release ends the watch and gives the lock up.
func (l *engineLock) release() {
	if l == nil {
		return
	}

	l.stop()
	<-l.done
}

// watch keeps the lock held until ctx ends. When the connection ends, it takes the lock again, and it gives up when another engine has the lock or the server stays away.
func (l *engineLock) watch(ctx context.Context, conn *pgx.Conn) {
	defer close(l.done)

	for conn != nil {
		ended := listen(ctx, conn)
		closeConn(ctx, conn)

		if ctx.Err() != nil {
			return
		}

		l.logger.WarnContext(ctx, "the database connection that holds the lock of this engine ended. The engine takes the lock again", "error", ended)

		conn = l.recovered(ctx)
	}
}

// recovered takes the lock again and returns the connection that holds it. It returns nil when ctx ended or the lock is lost.
func (l *engineLock) recovered(ctx context.Context) *pgx.Conn {
	conn, err := l.again(ctx)
	if ctx.Err() != nil {
		closeConn(ctx, conn)

		return nil
	}

	if err != nil {
		l.lose(ctx, err)

		return nil
	}

	l.logger.InfoContext(ctx, "the database is back, and this engine holds its lock again", "lines_held_back", l.onBack())

	return conn
}

// listen returns when the connection does not work any more, with the cause, or when ctx ends.
// The server sends nothing on this connection, so the wait ends at once when the connection ends, and the ping finds a server that went silent.
func listen(ctx context.Context, conn *pgx.Conn) error {
	for {
		wait, cancel := context.WithTimeout(ctx, lockLook)
		_, err := conn.WaitForNotification(wait)

		cancel()

		if ctx.Err() != nil || conn.IsClosed() {
			return err
		}

		if err = answer(ctx, conn); err != nil {
			return err
		}
	}
}

// answer asks the server for a sign of life on the connection. A stop of the engine does not cut the ping, because a cut would leave the close of the connection to the background.
func answer(ctx context.Context, conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockAnswer)
	defer cancel()

	return conn.Ping(ctx)
}

// again takes the lock on a new connection. It tries until the lock is held, another engine has it, ctx ends, or the server did not give it for the time of giveUp.
func (l *engineLock) again(ctx context.Context) (*pgx.Conn, error) {
	end := time.Now().Add(l.giveUp)

	for {
		conn, err := l.retake(ctx)
		if err == nil || errors.Is(err, errLockTaken) || time.Now().After(end) {
			return conn, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockRetry):
		}
	}
}

// retake makes one try to take the lock on a new connection. A try that fails leaves no connection open.
func (l *engineLock) retake(ctx context.Context) (*pgx.Conn, error) {
	try, cancel := context.WithTimeout(ctx, lockAnswer)
	defer cancel()

	conn, own, err := openSession(try, l.database)
	if err == nil {
		err = l.endOld(try, conn)
	}

	if err == nil {
		l.held = own
		err = tryLock(try, conn)
	}

	if err != nil {
		closeConn(ctx, conn)

		return nil, err
	}

	return conn, nil
}

// endOld ends the session that held the lock for this engine, when the server still has it: after a cut of the network the server can keep a dead session and its lock for hours.
// It gives errOldSession then, and the next try finds the session gone. A lock that is not free after that belongs to another engine.
func (l *engineLock) endOld(ctx context.Context, conn *pgx.Conn) error {
	var living int

	err := conn.QueryRow(ctx, endSession, l.held.pid, l.held.started).Scan(&living)
	if err == nil && living > 0 {
		return errOldSession
	}

	return err
}

// lose records why the engine gave the lock up, then says so to the command that runs the engine.
func (l *engineLock) lose(ctx context.Context, err error) {
	l.why = fmt.Errorf("the database at %s did not answer for %s: %s. This engine stops and ends its agents. The open runs stay open. Check that the server runs, then start the engine again",
		l.database.Host(), l.giveUp, l.database.Redact(err.Error()))

	if errors.Is(err, errLockTaken) {
		l.why = fmt.Errorf("another engine took this database at %s while this engine had no connection to it. This engine stops and ends its agents. The open runs stay open. "+
			"Stop the other engine before you start this one again, or point this one at another database", l.database.Host())
	}

	l.logger.ErrorContext(ctx, "this engine lost the database", "error", l.why.Error(), "lines_held_back", l.onBack())
	close(l.lost)
}

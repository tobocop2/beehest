package flow

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// engineLockKey is the key of the advisory lock that one engine holds on a Postgres database for as long as it runs. The schema lock of the stores has another key.
	engineLockKey = 4_131_305
	// freeWhenDead tells the server to end the session that asks, and so to free its lock, 90 to 100 seconds after the machine is gone. The default is about two hours.
	// The server asks the machine for a sign of life every 10 seconds, and it ends the session after 100 seconds without one. A server that lacks one of the settings skips it.
	freeWhenDead = `SELECT set_config(name, wanted, false) FROM pg_settings JOIN (VALUES ('tcp_keepalives_idle', '10'), ('tcp_keepalives_interval', '10'), ` +
		`('tcp_keepalives_count', '9'), ('tcp_user_timeout', '100000')) AS dead (name, wanted) USING (name)`
	// askLock gives lockHeld when a session of this engine holds the lock, lockTaken when nobody held it and the session that asks took it now, and lockOther when another engine holds it.
	// All sessions of one engine have the same application_name, and no other engine has it.
	askLock = `SELECT CASE WHEN EXISTS (SELECT FROM pg_locks JOIN pg_stat_activity USING (pid) WHERE locktype = 'advisory' AND granted AND classid = 0 AND objid = $1::bigint AND objsubid = 1 ` +
		`AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) AND application_name = current_setting('application_name')) THEN 'held' ` +
		`WHEN pg_try_advisory_lock($1::bigint) THEN 'taken' ELSE 'other' END`

	// lookPause is the time between two looks at the lock.
	lookPause = time.Second
	// lookAnswer is the longest that a look waits for its answer on an open connection.
	lookAnswer = 10 * time.Second
	// lookConnect is the longest that a look waits for a new connection to one address of the host.
	lookConnect = 25 * time.Second
	// lockGiveUp is the time after the last look that the server answered at which an engine stops. It is shorter than the time of freeWhenDead by the time that the engine needs to end its agents.
	lockGiveUp = 75 * time.Second
	// lockBye is the longest that a release waits for the server to end the session of the lock.
	lockBye = 2 * time.Second
)

// lockState is the answer of askLock.
type lockState string

const (
	lockHeld  lockState = "held"
	lockTaken lockState = "taken"
	lockOther lockState = "other"
)

var (
	// errLockTaken says that a session of another engine holds the lock.
	errLockTaken = errors.New("another engine holds the lock")
	// errNoAnswer says that a look ended because no answer came, from the server or from the name server.
	errNoAnswer = errors.New("the server gave no answer")
)

// engineLock is the lock that one engine holds on a Postgres database. The nil lock is the one of SQLite, where the lock of the state folder serves.
// The lock lives on a connection that the engine never uses, and a second connection asks the server who holds it. So no slow answer and no time limit of the engine can free the lock.
type engineLock struct {
	database config.Database
	logger   *slog.Logger
	giveUp   time.Duration
	// name is the application_name of the sessions of this engine.
	name string
	// onBack runs when the server answers again and returns the number of log lines that the outage held back.
	onBack func() int
	// hold is the connection whose session holds the lock. Only release and a session that took the lock after it close it.
	hold *heldSession
	// look is the connection that asks. It is nil after a look that failed.
	look *pgx.Conn
	// away is true from a look that failed to the next one that the server answered.
	away atomic.Bool
	// trip is the time that the last answer took, in nanoseconds. A look is one round trip.
	trip atomic.Int64
	// lost closes when the engine gave the lock up, and why is the reason then.
	lost chan struct{}
	why  error
	stop context.CancelFunc
	done chan struct{}
}

// holdDatabase takes the engine lock of the database and looks at it until release. The lock lives on one connection of its own, outside the pool,
// so it is held while the pool is busy, and the server frees it when this process dies. A SQLite database has no lock to take, so it gives the nil lock.
// A server that does not answer, and a lock that another engine holds, are refused with the host and never the password.
func holdDatabase(ctx context.Context, database config.Database, giveUp time.Duration, logger *slog.Logger, onBack func() int) (*engineLock, error) {
	if !database.Postgres() {
		return nil, nil //nolint:nilnil // the nil lock is the lock of SQLite
	}

	lock := &engineLock{
		database: database, logger: logger, giveUp: cmp.Or(giveUp, lockGiveUp), name: "beehest-lock-" + rand.Text(), onBack: onBack,
		lost: make(chan struct{}), done: make(chan struct{}),
	}

	if err := lock.takeFirst(ctx); err != nil {
		return nil, err
	}

	watching, stop := context.WithCancel(context.WithoutCancel(ctx))
	lock.stop = stop

	go lock.watch(watching)

	return lock, nil
}

// takeFirst takes the lock at the start of an engine, and names the host when it cannot.
func (l *engineLock) takeFirst(ctx context.Context) error {
	err := l.connect(ctx, 0)
	if err == nil {
		err = l.ask(ctx)
	}

	if err == nil {
		return nil
	}

	l.hangUp(ctx)

	if errors.Is(err, errLockTaken) {
		return fmt.Errorf("another engine holds this database at %s. Stop that engine, or point this one at another database. "+
			"If no other engine runs, the server still holds the connection of an engine that lost its network: try again in two minutes", l.database.Host())
	}

	return unreached(l.database, err)
}

// connect opens the connection that asks. A limit of 0 keeps the one of the address of the database.
func (l *engineLock) connect(ctx context.Context, limit time.Duration) error {
	setup, err := pgx.ParseConfig(l.database.URL())
	if err != nil {
		return err
	}

	// This mode takes one round trip for each question. The default takes two.
	setup.DefaultQueryExecMode = pgx.QueryExecModeExec
	setup.RuntimeParams["application_name"] = l.name
	setup.ConnectTimeout = cmp.Or(limit, setup.ConnectTimeout)
	// The keepalive of this machine would end the connection of the lock on a clock of its own. The server has the only one.
	setup.DialFunc = (&net.Dialer{KeepAlive: -1}).DialContext

	conn, err := pgx.ConnectConfig(ctx, setup)
	if err != nil {
		return err
	}

	l.look = conn
	_, err = conn.Exec(ctx, freeWhenDead)

	return err
}

// ask reads who holds the lock. When the session that asks took it, that session becomes the one of the lock, and the next look opens a new connection.
func (l *engineLock) ask(ctx context.Context) error {
	var state lockState
	if err := l.look.QueryRow(ctx, askLock, engineLockKey).Scan(&state); err != nil {
		return err
	}

	switch state {
	case lockHeld:
		return nil
	case lockOther:
		return errLockTaken
	case lockTaken:
	}

	raw, err := l.look.PgConn().Hijack()
	if err == nil {
		l.keep(ctx, raw.Conn)
	}

	return err
}

// keep makes the connection that asked the one of the lock. Nobody held the lock when it asked, so the connection before it holds nothing.
func (l *engineLock) keep(ctx context.Context, conn net.Conn) {
	if l.hold != nil {
		l.hold.close()
		l.sayBack(ctx)
	}

	l.hold, l.look = watched(conn), nil
}

// hangUp closes the connection that asks. It never holds the lock.
func (l *engineLock) hangUp(ctx context.Context) {
	if l.look == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockBye)
	defer cancel()

	// A close that fails leaves a dead connection that holds nothing, and the server ends its session.
	_ = l.look.Close(ctx)
	l.look = nil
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

// release ends the looks and then the session of the lock. The caller ended the agents first. It is the only place where a live lock is freed.
func (l *engineLock) release() {
	if l == nil {
		return
	}

	l.stop()
	<-l.done
	l.hold.leave()
}

// watch looks at the lock until ctx ends or the lock is lost. A loss does not free the lock: the agents of this engine still work then, and release comes after their end.
func (l *engineLock) watch(ctx context.Context) {
	defer close(l.done)
	defer l.hangUp(ctx)

	for heard := time.Now(); l.pause(ctx); {
		asked := time.Now()
		err := l.check(ctx, heard.Add(l.giveUp))

		switch {
		case err == nil, l.refused(err):
			heard = asked

			l.answered(ctx)
		case errors.Is(err, errLockTaken), time.Since(heard) >= l.giveUp:
			l.lose(ctx, err)

			return
		default:
			l.missed(ctx, err)
		}
	}
}

// refused reports whether the server answered and only refused the connection that asks, because it is full for example. The connection of the lock is open then, so the engine holds its lock.
func (l *engineLock) refused(err error) bool {
	_, answered := errors.AsType[*pgconn.PgError](err)

	return answered && !connectionLost(err) && !isClosed(l.hold.ended)
}

// pause waits for the time of the next look, or for the end of the connection of the lock. It reports false when ctx ended.
func (l *engineLock) pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-l.hold.news():
	case <-time.After(lookPause):
	}

	return true
}

// check makes one look. The end cuts it. A look that fails leaves no connection that asks.
func (l *engineLock) check(ctx context.Context, end time.Time) error {
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()

	err := l.redial(ctx)
	if err == nil {
		err = l.askSoon(ctx)
	}

	if err != nil {
		l.hangUp(ctx)
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return errNoAnswer
	}

	return err
}

// redial opens the connection that asks again after a look that failed.
func (l *engineLock) redial(ctx context.Context) error {
	if l.look != nil {
		return nil
	}

	return l.connect(ctx, lookConnect)
}

// askSoon is ask with the limit of one answer.
func (l *engineLock) askSoon(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, lookAnswer)
	defer cancel()

	asked := time.Now()
	err := l.ask(ctx)
	l.trip.Store(int64(time.Since(asked)))

	return err
}

// tooFar reports whether a stop cannot use the database: the lock is lost, the last look got no answer, or a round trip takes longer than stopTrip.
func (l *engineLock) tooFar() bool {
	return l.reason() != nil || l.away.Load() || time.Duration(l.trip.Load()) > stopTrip
}

// answered notes that the server answered and that this engine holds the lock.
func (l *engineLock) answered(ctx context.Context) {
	if l.away.Load() {
		l.sayBack(ctx)
	}
}

// sayBack ends an outage with one line in the log.
func (l *engineLock) sayBack(ctx context.Context) {
	l.away.Store(false)
	l.logger.InfoContext(ctx, "the database is back, and this engine holds its lock again", "lines_held_back", l.onBack())
}

// missed notes a look that failed and that no release cut. The log gets one line for each outage.
func (l *engineLock) missed(ctx context.Context, err error) {
	if ctx.Err() == nil && !l.away.Swap(true) {
		l.logger.WarnContext(ctx, "the database does not answer. The engine looks at its lock again until the time to give up", "give_up", l.giveUp, "error", err)
	}
}

// lose records why the engine gave the lock up, then says so to the command that runs the engine.
func (l *engineLock) lose(ctx context.Context, err error) {
	l.why = fmt.Errorf("this engine lost its connection to the database at %s and got no answer for %s: %s. "+
		"This engine stops and ends its agents. The open runs stay open. Check that the server runs and that this machine reaches it, then start the engine again",
		l.database.Host(), l.giveUp, l.database.Redact(err.Error()))

	if errors.Is(err, errLockTaken) {
		l.why = fmt.Errorf("another engine took this database at %s while this engine had no connection to it. This engine stops and ends its agents. The open runs stay open. "+
			"Stop the other engine before you start this one again, or point this one at another database", l.database.Host())
	}

	l.logger.ErrorContext(ctx, "this engine lost the database", "error", l.why.Error(), "lines_held_back", l.onBack())
	close(l.lost)
}

// heldSession is the connection of the session that holds the lock. It is taken out of the driver, so no question can go over it and no limit of a question can close it.
type heldSession struct {
	conn net.Conn
	// ended closes when the connection ended, and told is true after the watch read that.
	ended chan struct{}
	told  bool
}

// watched waits for the end of the connection in the background.
func watched(conn net.Conn) *heldSession {
	held := &heldSession{conn: conn, ended: make(chan struct{})}

	go func() {
		defer close(held.ended)

		// The server sends nothing that the engine needs here.
		_, _ = io.Copy(io.Discard, conn) //nolint:errcheck // the copy ends with the connection, so its error says only that
	}()

	return held
}

// news returns the channel that closes at the end of the connection, once. After that a look comes at each pause.
func (h *heldSession) news() <-chan struct{} {
	if h.told {
		return nil
	}

	h.told = isClosed(h.ended)

	return h.ended
}

// close drops the connection of a session that holds nothing.
func (h *heldSession) close() {
	// A close that fails leaves a dead connection, and the server ends its session after the time of freeWhenDead.
	_ = h.conn.Close()
}

// leave ends the session and waits a short time for the server to end it, so that a start directly after a stop finds the lock free.
func (h *heldSession) leave() {
	bye, err := (&pgproto3.Terminate{}).Encode(nil)
	if err == nil {
		_, err = h.conn.Write(bye)
	}

	if err == nil {
		select {
		case <-h.ended:
		case <-time.After(lockBye):
		}
	}

	h.close()
}

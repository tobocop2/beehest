package flow

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	// takeoverWait is the time that an engine waits before it resumes the open runs of a Postgres database. An engine that lost the database to this one ends its agents in that time.
	takeoverWait = 5 * time.Second
	// goneWait is the longest that a stop waits for its workers once the database does not answer.
	goneWait = 3 * time.Second
	// goneLook is the time between two looks at the database during a stop.
	goneLook = time.Second
)

// errLostAtLaunch ends a launch whose engine lost the database before it resumed the runs. Shutdown returns the reason.
var errLostAtLaunch = errors.New("the engine did not resume the open runs")

// Lost returns the channel that closes when this engine lost its Postgres database, to another engine or for too long. The caller stops the engine then, and Shutdown returns the reason.
func (e *Engine) Lost() <-chan struct{} { return e.holder.Lost() }

// awaitTakeover waits before the first resume when the Postgres database holds open runs, because the engine that ran them can still live: it lost the lock a moment ago and ends its agents now.
// SQLite needs no wait: the lock of the state folder goes only when its engine ends.
func (e *Engine) awaitTakeover() error {
	if e.holder == nil || len(e.openAtLaunch) == 0 {
		return nil
	}

	select {
	case <-time.After(cmp.Or(e.deps.Clock.Takeover, takeoverWait)):
	case <-e.Lost():
	}

	if e.holder.reason() != nil {
		return errLostAtLaunch
	}

	return nil
}

// Shutdown stops the workers and closes the log. Runs that are not finished resume at the next Launch.
// The stops of the agent scopes run even when ctx is canceled. A second call returns the result of the first.
// An engine that lost its database returns the reason. When the database does not answer, the stop leaves the workers that wait for it after a short limit.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.down.Do(func() { e.downErr = e.shutdown(ctx) })

	return e.downErr
}

func (e *Engine) shutdown(ctx context.Context) error {
	looking, enough := context.WithCancel(context.WithoutCancel(ctx))
	defer enough()

	gone := e.databaseGone(looking)
	ended := e.endWork(ctx, gone)

	e.sayLeftOpen(gone)
	e.holds.clear()

	return errors.Join(e.closeStores(), ended, e.log.Close(), removeEngineFiles(e.dir), e.lock.Unlock())
}

// endWork ends the side work, cancels the runs, ends the agents and waits for the workers. Once gone is closed it leaves the workers after a short limit.
func (e *Engine) endWork(ctx context.Context, gone <-chan struct{}) error {
	settled := e.settleSideWork(gone)

	var waited error

	stopped := inBackground(func() {
		waited = dbos.Shutdown(e.ctx, shutdownTimeout)
		<-settled
		e.callers.Wait()
	})

	// dbos.Shutdown cancels the runs first and then waits for them. The agents die only after the cancel:
	// an agent that dies before it would end its phase as failed, and the run would not stay open.
	<-e.ctx.Done()

	killed := e.killAgents(ctx)

	if finishes(stopped, gone, goneWait) {
		return errors.Join(killed, waited)
	}

	return killed
}

// settleSideWork ends the side work and returns the channel that closes when it ended. Once gone is closed it waits no longer and ends the notices, which the next engine sends.
func (e *Engine) settleSideWork(gone <-chan struct{}) <-chan struct{} {
	settled := inBackground(e.endSideWork)
	if !finishes(settled, gone, 0) {
		e.endNotices()
	}

	return settled
}

// closeStores closes the stores and then gives up the lock of the database. It returns the reason when the engine had lost the lock.
func (e *Engine) closeStores() error {
	closed := errors.Join(e.ledger.Close(), e.places.Close(), e.inbox.Close())

	e.holder.release()

	return errors.Join(e.holder.reason(), closed)
}

// endSideWork ends the work that the engine does beside the runs, cuts the runs that were canceled since the last tick, and sends the notices that still wait.
// The notices need the store, so they go out before the store closes.
func (e *Engine) endSideWork() {
	e.refuseStarts()

	end := e.limitNotices()
	defer end()

	close(e.tickEnd)
	e.tickRun.Wait()
	e.cutCanceled()
	e.sendNotices(0)
}

// sayLeftOpen says on the terminal and in the log that the engine stopped without its database. An engine that lost its lock gives the reason instead.
func (e *Engine) sayLeftOpen(gone <-chan struct{}) {
	const line = "the database does not answer, so the engine stops without it. The open runs stay open. Start an engine on this state folder to continue them"

	if !isClosed(gone) || e.holder.reason() != nil {
		return
	}

	e.progress.say("%s", line)
	e.logger.Warn(line, "lines_held_back", e.outage.over())
}

// databaseGone returns a channel that closes when this engine lost its database or the Postgres server does not answer. It looks until ctx ends. On SQLite the channel never closes.
func (e *Engine) databaseGone(ctx context.Context) <-chan struct{} {
	if e.holder == nil {
		return nil
	}

	gone := make(chan struct{})

	go func() {
		for e.holder.reason() == nil && answers(ctx, e.database) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(goneLook):
			}
		}

		close(gone)
	}()

	return gone
}

// answers reports whether the server answers a new connection. A server that refuses it, because it is full for example, answers.
func answers(ctx context.Context, database config.Database) bool {
	ctx, cancel := context.WithTimeout(ctx, lockAnswer)
	defer cancel()

	conn, _, err := openSession(ctx, database)
	closeConn(ctx, conn)

	_, refused := errors.AsType[*pgconn.PgError](err)

	return err == nil || (refused && !connectionLost(err))
}

// inBackground runs work and returns the channel that closes when it returns.
func inBackground(work func()) <-chan struct{} {
	done := make(chan struct{})

	go func() {
		defer close(done)

		work()
	}()

	return done
}

// isClosed reports whether the channel is closed. A nil channel is not.
func isClosed(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}

// finishes waits for done and reports true. Once gone is closed it waits no longer than the limit, and reports false when done is still open then.
func finishes(done, gone <-chan struct{}, limit time.Duration) bool {
	select {
	case <-done:
		return true
	case <-gone:
	}

	select {
	case <-done:
		return true
	case <-time.After(limit):
		return false
	}
}

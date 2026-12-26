package flow

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// takeoverWait is the time that an engine waits before it resumes the open runs of a Postgres database. An engine that lost the database to this one ends its agents in that time.
const takeoverWait = 5 * time.Second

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
// An engine that lost its database returns the reason.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.down.Do(func() { e.downErr = e.shutdown(ctx) })

	return e.downErr
}

func (e *Engine) shutdown(ctx context.Context) error {
	e.endSideWork()

	stopped := make(chan error, 1)

	go func() { stopped <- dbos.Shutdown(e.ctx, shutdownTimeout) }()

	// dbos.Shutdown cancels the runs first and then waits for them. The agents die only after the cancel:
	// an agent that dies before it would end its phase as failed, and the run would not stay open.
	<-e.ctx.Done()

	killed := e.killAgents(ctx)
	waited := <-stopped

	e.callers.Wait()
	e.holds.clear()

	return errors.Join(e.closeStores(), killed, waited, e.log.Close(), removeEngineFiles(e.dir), e.lock.Unlock())
}

// closeStores closes the stores and then gives up the lock of the database. It returns the reason when the engine had lost the lock.
func (e *Engine) closeStores() error {
	closed := errors.Join(e.ledger.Close(), e.places.Close(), e.inbox.Close())

	e.holder.release()

	return errors.Join(e.holder.reason(), closed)
}

// endSideWork ends the work that the engine does beside the runs, and cuts the runs that were canceled since the last tick.
func (e *Engine) endSideWork() {
	e.refuseStarts()
	close(e.tickEnd)
	e.tickRun.Wait()
	e.cutCanceled()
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

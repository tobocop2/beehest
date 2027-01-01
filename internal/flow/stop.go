package flow

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/proc"
)

const (
	// takeoverWait is the time that an engine waits before it resumes the open runs of a Postgres database. An engine that lost the database to this one ends its agents in that time:
	// it looks at the lock, makes the round trips of linkReserve, and then kills the groups of all its agents at the same time.
	takeoverWait = lookPause + linkReserve + proc.KillLimit
	// linkReserve is the time for the round trips of an engine that lost its connections. It needs about six to learn that another engine has the lock.
	linkReserve = 2 * time.Second
	// goneWait is the longest that a stop waits for its workers once the database does not answer.
	goneWait = 3 * time.Second
	// stopTrip is the longest round trip to the database with which a stop still waits for its workers. A stop makes 40 to 100 round trips.
	stopTrip = time.Second
	// goneLook is the time between two reads of the state of the lock during a stop.
	goneLook = 100 * time.Millisecond
	// outlivingWait is the longest that a stop waits, after the end of the runs, for the calls that outlived their run. The stop has killed their agents then.
	outlivingWait = 5 * time.Second
	// leftWait is the limit of the wait for the runs that a stop left. It is longer than any process lives.
	leftWait = 100 * 365 * 24 * time.Hour
)

// errLostAtLaunch ends a launch whose engine lost the database before it resumed the runs. The error of the launch holds the reason too.
var errLostAtLaunch = errors.New("the engine did not resume the open runs")

// errStoppedAtLaunch ends a launch that its caller stopped.
var errStoppedAtLaunch = errors.New("the engine was stopped before it ran anything")

// Lost returns the channel that closes when this engine lost its Postgres database, to another engine or for too long. The caller stops the engine then, and Shutdown returns the reason.
func (e *Engine) Lost() <-chan struct{} { return e.holder.Lost() }

// awaitTakeover waits before the first resume when the Postgres database holds open runs, because the engine that ran them can still live: it lost the lock a moment ago and ends its agents now.
// SQLite needs no wait: the lock of the state folder goes only when its engine ends. A stop of the start ends the wait.
func (e *Engine) awaitTakeover() error {
	if e.holder == nil || len(e.openAtLaunch) == 0 {
		return nil
	}

	select {
	case <-time.After(cmp.Or(e.deps.Clock.Takeover, takeoverWait)):
	case <-e.Lost():
	case <-e.startStop:
	}

	if reason := e.holder.reason(); reason != nil {
		e.reasonSaid.Store(true)

		return errors.Join(errLostAtLaunch, reason)
	}

	return nil
}

// mayResume waits for the takeover and returns an error when this engine must not resume the runs: it lost the database, or its caller stopped the start.
func (e *Engine) mayResume() error {
	if err := e.awaitTakeover(); err != nil {
		return err
	}

	if isClosed(e.startStop) {
		return &stoppedStep{failure: errStoppedAtLaunch}
	}

	return nil
}

// Shutdown stops the workers and closes the log. Runs that are not finished resume at the next Launch.
// The stops of the agent scopes run even when ctx is canceled. A second call returns the result of the first.
// An engine that lost its database returns the reason, unless its failed launch returned it. When the database does not answer, the stop leaves the workers that wait for it after a short limit.
// A stop that left work returns an error, and the state folder and the database stay locked until that work has ended or the process ends.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.down.Do(func() { e.downErr = e.shutdown(ctx) })

	return e.downErr
}

func (e *Engine) shutdown(ctx context.Context) error {
	looking, enough := context.WithCancel(context.WithoutCancel(ctx))
	defer enough()

	gone := e.databaseGone(looking)
	quiet, ended := e.endWork(ctx, gone)

	e.sayLeftOpen(gone)
	e.holds.clear()

	closed := errors.Join(e.ledger.Close(), e.places.Close(), e.inbox.Close())
	logged := errors.Join(e.log.Close(), removeEngineFiles(e.dir))
	freed := e.freeLocks(quiet)

	// An engine that lost the lock of its database has its reason for sure only after the release in freeLocks.
	reason := e.holder.reason()
	if e.reasonSaid.Load() {
		reason = nil
	}

	return errors.Join(reason, closed, ended, logged, freed)
}

// freeLocks gives up the lock of the database and then the one of the state folder once quiet is closed, because work that goes on can still write to both. It does not wait for that.
// The database goes first, so an engine that gets the state folder finds the database free.
func (e *Engine) freeLocks(quiet <-chan struct{}) error {
	free := func() error {
		e.holder.release()

		return e.lock.Unlock()
	}

	if isClosed(quiet) {
		return free()
	}

	go func() {
		<-quiet

		_ = free() //nolint:errcheck // the stop has returned, and the end of the process frees the locks too
	}()

	return nil
}

// runsEnd is the end of the runs, of the side work and of the callers of an engine that stops.
type runsEnd struct {
	done <-chan struct{}
	// err is the error of the workflow library when its runs did not end in time. Read it after done is closed.
	err error
}

// endWork ends the side work, cancels the runs, ends the agents and waits for all work of the engine, each part up to its limit. Once gone is closed it leaves the workers after a short limit.
// The channel closes when the last work has ended, and the error says what the stop left.
func (e *Engine) endWork(ctx context.Context, gone <-chan struct{}) (<-chan struct{}, error) {
	runs := e.endRuns(e.settleSideWork(gone))

	// dbos.Shutdown cancels the runs first and then waits for them. The agents die only after the cancel:
	// an agent that dies before it would end its phase as failed, and the run would not stay open.
	<-e.ctx.Done()

	killed := e.killAgents(ctx)
	quiet := e.quietAfter(runs)

	return quiet, errors.Join(killed, e.waitForWork(runs, quiet, gone))
}

// endRuns cancels the runs and waits in the background for them, for the side work and for the callers.
// A caller waits as long as its run, so the wait for the callers has an end only when the runs ended in time.
func (e *Engine) endRuns(settled <-chan struct{}) *runsEnd {
	runs := &runsEnd{}
	runs.done = inBackground(func() {
		runs.err = dbos.Shutdown(e.ctx, shutdownTimeout)
		<-settled

		if runs.err == nil {
			e.callers.Wait()
		}
	})

	return runs
}

// quietAfter returns the channel that closes when no work of the engine goes on.
func (e *Engine) quietAfter(runs *runsEnd) <-chan struct{} {
	return inBackground(func() {
		<-runs.done

		if runs.err != nil {
			// The first wait reached its limit. This one returns when the runs have ended, and its error names nothing new.
			_ = dbos.Shutdown(e.ctx, leftWait) //nolint:errcheck // see above

			e.callers.Wait()
		}

		// Only a run starts such a call, so none starts after the end of the runs.
		e.outliving.ended.Wait()
	})
}

// waitForWork waits for the runs and then for the calls that outlived them. It returns an error that names what goes on at the limit.
func (e *Engine) waitForWork(runs *runsEnd, quiet, gone <-chan struct{}) error {
	if !finishes(runs.done, gone, goneWait) {
		return e.outliving.left()
	}

	if runs.err == nil && finishes(quiet, runs.done, outlivingWait) {
		return nil
	}

	return errors.Join(runs.err, e.outliving.left())
}

// settleSideWork ends the side work and returns the channel that closes when it ended. Once gone is closed it waits no longer and ends the notices, which the next engine sends.
func (e *Engine) settleSideWork(gone <-chan struct{}) <-chan struct{} {
	settled := inBackground(e.endSideWork)
	if !finishes(settled, gone, 0) {
		e.endNotices()
	}

	return settled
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
	const line = "the database does not answer in time, so the engine stops without it. The open runs stay open. Start an engine on this state folder to continue them"

	if !isClosed(gone) || e.holder.reason() != nil {
		return
	}

	e.progress.say("%s", line)
	e.logger.Warn(line, "lines_held_back", e.outage.over())
}

// databaseGone returns a channel that closes when this engine lost its database, or the database answers too late or not at all. It waits until ctx ends. On SQLite the channel never closes.
func (e *Engine) databaseGone(ctx context.Context) <-chan struct{} {
	if e.holder == nil {
		return nil
	}

	gone := make(chan struct{})

	go func() {
		for !e.holder.tooFar() {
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

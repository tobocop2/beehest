package flow

import (
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// ownLimits are the options of a queue whose limits count only the runs that this engine executes. One engine serves a store, so such a limit is the limit of the store too.
// The other limits of the library count the started runs of every build in the database, and an engine starts only the runs of its own build: a run that an old build left open would keep its place for good.
// The registration always writes the row of the queue, because the row of the build before can hold those other limits.
func (e *Engine) ownLimits(limits ...dbos.QueueOption) []dbos.QueueOption {
	return e.polled(append(limits, dbos.WithQueueOnConflict(dbos.QueueConflictAlwaysUpdate))...)
}

// polled adds the poll interval of the clock to the options of a queue. A zero poll leaves the default of the library.
func (e *Engine) polled(options ...dbos.QueueOption) []dbos.QueueOption {
	if poll := e.deps.Clock.Poll; poll > 0 {
		return append(options, dbos.WithQueueBasePollingInterval(poll))
	}

	return options
}

// ownRows leaves out the rows of other builds, which this engine never starts.
func (e *Engine) ownRows(rows []dbos.WorkflowStatus) []dbos.WorkflowStatus {
	return slices.DeleteFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ApplicationVersion != e.version })
}

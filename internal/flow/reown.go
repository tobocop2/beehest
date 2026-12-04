package flow

import (
	"errors"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// oldAppName is the application name that the rows of the store carry when the old name beehave made them.
const oldAppName = "beehave"

// errOldRuns is returned when the store holds open runs that the old name beehave started.
var errOldRuns = errors.New("the state folder holds open runs of the old name beehave")

// reownApplication gives the application beehest the rows that the application beehave owns: queues, versions, schedules, finished runs and their steps.
// It refuses a store with an open item run of beehave: such a run waits on messages under the old names, which the rename does not move. dir is the state folder.
func reownApplication(ctx dbos.Client, dir string) error {
	open, err := viewOf(ctx, dir).List(dbos.WithFilterApplicationName(oldAppName), dbos.WithFilterName(itemName),
		dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed, dbos.WorkflowStatusSuspended))
	if err != nil {
		return fmt.Errorf("list the open runs of the old name %s: %w", oldAppName, err)
	}

	if len(open) > 0 {
		return fmt.Errorf("%w (%d). Finish or cancel them with the old build, then start beehest again", errOldRuns, len(open))
	}

	if _, err := dbos.RenameApplication(ctx, dbos.RenameApplicationInput{OldName: oldAppName, NewName: appName}); err != nil {
		return fmt.Errorf("move the rows of the old name %s to %s: %w", oldAppName, appName, err)
	}

	return nil
}

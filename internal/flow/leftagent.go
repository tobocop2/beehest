package flow

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// awaitedAttribute names the attribute of a run that holds the id of the agent process that the end of the run waits for.
const awaitedAttribute = "awaited_process"

// HeldAgent is the agent process that keeps the worktree and the claim of a run whose work ended or that was canceled.
type HeldAgent struct {
	Process int `json:"process"`
	// Unproved is true when the start time of the process cannot be read, so the process can be another program.
	Unproved bool `json:"unproved,omitempty"`
}

// keeperOf returns an agent that can use the worktree of the attempt after its work, or nil.
func (e *Engine) keeperOf(ctx context.Context, a *attempt) *agentSlot {
	return cmp.Or(e.procs.leftAgent(ctx, a.in.Project, a.in.Item), e.slots.ofRun(a.in.Project, a.in.Item, a.id))
}

// awaitLeftAgent keeps a run whose work ended open while an agent can use its worktree, and reports whether it waited. The tick renews the claim meanwhile.
// It records no step, so a replay waits again. A cancel, a stop of the engine and a loss of the claim end the context of the run, and with it the wait.
func (e *Engine) awaitLeftAgent(ctx context.Context, a *attempt) bool {
	agent := e.keeperOf(ctx, a)
	if agent == nil {
		return false
	}

	for notice, noted := time.After(e.stopLimit()/stopNoticePart), 0; agent != nil; agent = e.keeperOf(ctx, a) {
		noted = e.noteAwaited(ctx, a.id, agent.pid, noted)

		select {
		case <-ctx.Done():
			return true
		case <-notice:
			e.sayStays(ctx, stayText("the work of run "+a.id+" has ended", agent))
		case <-time.After(cmp.Or(e.deps.Clock.Poll, tickInterval)):
		}
	}

	return true
}

// noteAwaited records on the run the process that its end waits for, when it is not noted yet, and returns the noted process. An agent with no known process notes nothing.
// The library tries a lost connection again with no limit, so the end of the run ends the write, and so does the time of the notice.
func (e *Engine) noteAwaited(ctx context.Context, id string, process, noted int) int {
	if process == 0 || process == noted {
		return noted
	}

	bound, cancel := dbos.WithTimeout(e.ctx, e.stopLimit()/stopNoticePart)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()

	err := dbos.SetWorkflowAttributes(bound, id, map[string]any{awaitedAttribute: process}, dbos.WithMergeAttributes())
	if err == nil || ctx.Err() != nil {
		return process
	}

	e.logger.WarnContext(ctx, "cannot record the process that a run waits for; beehest status does not show it", "run", id, "process", process, "error", err)

	return noted
}

// awaitedProcess returns the process that the row waits for, or 0 for any agent of its item. held is false for a row that waits for none.
func awaitedProcess(row dbos.WorkflowStatus) (process int, held bool, err error) {
	if row.Status == dbos.WorkflowStatusCancelled {
		mark, set, err := cancelMarkOf(row)

		return 0, set && mark.Held, err
	}

	if (run{Status: row}).terminal() {
		return 0, false, nil
	}

	held, err = decodeAttribute(row, awaitedAttribute, &process)
	if err != nil {
		return 0, false, fmt.Errorf("read the process that run %s waits for: %w", row.ID, err)
	}

	return process, held, nil
}

// addHeld fills the agent that keeps the item of the run. A process that ended, or whose id another program has, is not shown.
func (c *Client) addHeld(row dbos.WorkflowStatus, in ItemInput, info *RunInfo) error {
	process, held, err := awaitedProcess(row)
	if err != nil || !held {
		return err
	}

	recorded, err := recordedGroups(c.dir)
	if err != nil {
		return err
	}

	recorded.rows = slices.DeleteFunc(recorded.rows, func(row groupRow) bool { return process != 0 && row.pgid != process })

	if agent := recorded.leftAgent(context.Background(), in.Project, in.Item); agent != nil {
		info.Held = &HeldAgent{Process: agent.pid, Unproved: agent.unproved}
	}

	return nil
}

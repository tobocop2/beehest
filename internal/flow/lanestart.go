package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

const (
	// laneStartName is the child workflow that takes one start of the project. It does nothing: the rate limit of its queue is the whole of it.
	laneStartName = "lane_start"
	// laneStartWait is the step in which a lane waits for its start.
	laneStartWait = laneStartName + ":wait"
	// laneStartQueuePrefix starts the name of the queue of the starts of a project.
	laneStartQueuePrefix = "starts:"
	// laneStartSuffix follows the id of a lane in the id of its start.
	laneStartSuffix = "/start"
	// laneStartPoll is how often a waiting lane reads the store when the clock sets no poll.
	laneStartPoll = time.Second
)

// LaneStartInput is the input of one start: the project whose limit it takes.
type LaneStartInput struct {
	Project string `json:"project"`
}

// LaneStartOutput is what a start returns.
type LaneStartOutput struct{}

// StartWait is the start limit that holds a lane back.
type StartWait struct {
	// Gap is the least time between the starts of two lanes of the project, as the queue holds it now.
	Gap time.Duration `json:"gap"`
	// CanStartAt is the earliest time at which the lane can start, computed at the read.
	CanStartAt time.Time `json:"can_start_at"`
}

// text is the note of the wait for the human view of the status.
func (w StartWait) text() string {
	return "waits for the start limit of " + w.Gap.String() + ", can start at " + w.CanStartAt.Format(time.RFC3339)
}

// laneStartQueueName is the name of the queue of the starts of a project. A rate limit belongs to a queue and projects differ, so each project has its own queue.
func laneStartQueueName(project string) string { return laneStartQueuePrefix + project }

// laneStart is the start of one lane. The queue runs it when the limit allows.
func (e *Engine) laneStart(dbos.Context, LaneStartInput) (LaneStartOutput, error) {
	return LaneStartOutput{}, nil
}

// laneStartQueue registers the queue of the starts of a project, with one start in each gap that the project has now, and returns it.
// A project that no longer sets a gap gets a queue with no limit, which frees the lanes that wait in it.
func (e *Engine) laneStartQueue(project string) (dbos.Queue, error) { //nolint:ireturn // the queue type of the workflow library
	var options []dbos.QueueOption
	if gap := e.facts(project).LaneStartGap; gap > 0 {
		options = append(options, dbos.WithRateLimiter(&dbos.RateLimiter{Limit: 1, Period: gap}))
	}

	if poll := e.deps.Clock.Poll; poll > 0 {
		options = append(options, dbos.WithQueueBasePollingInterval(poll))
	}

	queue, err := dbos.RegisterQueue(e.ctx, laneStartQueueName(project), options...)
	if err != nil {
		return nil, fmt.Errorf("register the start queue of project %s: %w", project, err)
	}

	return queue, nil
}

// awaitStart holds the lane of in until the start limit of its project lets it go. A lane with no limit goes on at once.
func (e *Engine) awaitStart(ctx dbos.Context, in ItemInput) error {
	if !in.StartLimited {
		return nil
	}

	start, queue, err := e.queueStart(ctx, in)
	if err != nil {
		return err
	}

	_, err = runStep(e, ctx, laneStartWait, func(c context.Context) (bool, error) { return true, e.pollStart(c, start, queue) })
	if err != nil {
		return fmt.Errorf("wait for the start of item %s: %w", in.Item, err)
	}

	return nil
}

// queueStart puts the start of the lane on the queue of its project and returns its id and the queue. The start is a child of the lane with a fixed id,
// so a resume and a replay find it, and a lane that already started never takes a second one.
func (e *Engine) queueStart(ctx dbos.Context, in ItemInput) (start, queue string, err error) {
	registered, err := e.laneStartQueue(in.Project)
	if err != nil {
		return "", "", err
	}

	start = workflowID(ctx) + laneStartSuffix
	if _, err := dbos.RunWorkflow(ctx, e.laneStart, LaneStartInput{Project: in.Project}, dbos.WithQueue(registered), dbos.WithWorkflowID(start)); err != nil {
		return "", "", fmt.Errorf("queue the start of item %s: %w", in.Item, err)
	}

	return start, registered.GetName(), nil
}

// pollStart waits until the queue started the start. A cancel of a waiting lane cancels its start with it, so a start that reads canceled when the wait
// begins belongs to a resumed lane and goes back on the queue. A cancel that comes during the wait ends the context of this step.
func (e *Engine) pollStart(ctx context.Context, start, queue string) error {
	poll := time.NewTicker(cmp.Or(e.deps.Clock.Poll, laneStartPoll))
	defer poll.Stop()

	view := e.store()

	for first := true; ; first = false {
		done, err := e.startGate(view, start, queue, first)
		if done {
			return err
		}

		select {
		case <-ctx.Done():
			return stopError(ctx)
		case <-poll.C:
		}
	}
}

// startGate reads the start once. done is true when the wait ends: the queue started it, it failed, or a read failed.
func (e *Engine) startGate(view storeView, start, queue string, first bool) (done bool, err error) {
	row, err := startRow(view, start)
	if err != nil {
		return true, err
	}

	switch row.Status {
	case dbos.WorkflowStatusPending, dbos.WorkflowStatusSuccess:
		return true, nil
	case dbos.WorkflowStatusError:
		return true, fmt.Errorf("the start %s failed: %w", start, row.Error)
	case dbos.WorkflowStatusMaxRecoveryAttemptsExceeded:
		// The library writes no error on a run that it gives up.
		return true, fmt.Errorf("the start %s failed: %w", start, errors.New(givenUpCause))
	case dbos.WorkflowStatusCancelled:
		if first {
			return e.requeueStart(start, queue)
		}
	case dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed, dbos.WorkflowStatusSuspended:
	}

	return false, nil
}

// startRow reads the row of one start.
func startRow(view storeView, start string) (dbos.WorkflowStatus, error) {
	rows, err := view.Exact(dbos.WithFilterWorkflowIDs(start))
	if err != nil {
		return dbos.WorkflowStatus{}, fmt.Errorf("read the start %s: %w", start, err)
	}

	if len(rows) == 0 {
		return dbos.WorkflowStatus{}, fmt.Errorf("%w: %s", errNoRow, start)
	}

	return rows[0], nil
}

// requeueStart puts a canceled start back on its queue. done is true when that fails.
func (e *Engine) requeueStart(start, queue string) (done bool, err error) {
	if _, err := dbos.ResumeWorkflow[LaneStartOutput](e.ctx, start, dbos.WithResumeQueue(queue)); err != nil {
		return true, fmt.Errorf("queue the start %s again: %w", start, err)
	}

	return false, nil
}

// startWait returns the start limit that holds the open run id back, or nil when its start is not queued.
func (c *Client) startWait(id string, in ItemInput, now time.Time) (*StartWait, error) {
	rows, err := c.store().List(dbos.WithFilterName(laneStartName), dbos.WithFilterQueueName(laneStartQueueName(in.Project)))
	if err != nil {
		return nil, fmt.Errorf("list the starts of project %s: %w", in.Project, err)
	}

	own := slices.IndexFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ID == id+laneStartSuffix })
	if own < 0 || rows[own].Status != dbos.WorkflowStatusEnqueued {
		return nil, nil //nolint:nilnil // no wait is not an error
	}

	gap, err := c.startGap(in.Project)
	if err != nil {
		return nil, err
	}

	return &StartWait{Gap: gap, CanStartAt: canStartAt(rows, rows[own], gap, now)}, nil
}

// startGap is the gap that the start queue of a project holds, 0 for a queue with no limit.
func (c *Client) startGap(project string) (time.Duration, error) {
	queue, err := dbos.RetrieveQueue(c.flow, laneStartQueueName(project))
	if err != nil {
		return 0, fmt.Errorf("read the start queue of project %s: %w", project, err)
	}

	if limit := queue.GetRateLimit(); limit != nil {
		return limit.Period, nil
	}

	return 0, nil
}

// canStartAt is the earliest start of the queued start own: the last start of its queue plus one gap, and one gap more for each start that waits ahead.
func canStartAt(rows []dbos.WorkflowStatus, own dbos.WorkflowStatus, gap time.Duration, now time.Time) time.Time {
	var (
		last  time.Time
		ahead time.Duration
	)

	for _, row := range rows {
		switch {
		case row.Status != dbos.WorkflowStatusEnqueued && row.StartedAt.After(last):
			last = row.StartedAt
		case row.Status == dbos.WorkflowStatusEnqueued && row.CreatedAt.Before(own.CreatedAt):
			ahead++
		}
	}

	next := now
	if at := last.Add(gap); at.After(next) {
		next = at
	}

	return next.Add(ahead * gap)
}

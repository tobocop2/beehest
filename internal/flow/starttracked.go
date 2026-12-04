package flow

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// TrackedStart is the start of the tracked files of a call with edits = False: each tracked file of the item folder that differed from HEAD when the first agent of the call
// started, mapped to its content and mode. The record exists, with no file, when no tracked file differed. A call that read none has no record (nil).
type TrackedStart struct {
	Files map[string]string `json:"files,omitempty"`
}

// files returns the files of the start. A call with no record has none, so the end check compares it with HEAD.
func (t *TrackedStart) files() map[string]string {
	if t == nil {
		return nil
	}

	return t.Files
}

// startEvent is the key of the event in which a phase saves the start of the tracked files, as it saves the session id under sessionEvent.
// A resume of a lost start in the same phase reads it, so the resume does not take the files that the lost agent changed as the start.
const startEvent = "start_tracked"

// trackStart makes the request of a call with edits = False read the start of the tracked files when its agent is about to start, which is after the module fill.
// It returns the function that gives the start of the phase: the one that the input carries, or the one that the phase read.
// A read that fails is logged, and the call is then compared with HEAD. ctx is the context of the step.
func (e *Engine) trackStart(ctx context.Context, in PhaseInput, request *AgentRequest) func() *TrackedStart {
	read := &atomic.Pointer[TrackedStart]{}

	if in.NoEdits {
		read.Store(in.StartTracked)
		request.Prepared = e.readStart(ctx, in, read)
	}

	return read.Load
}

// readStart returns the function that reads the start into read, unless read holds it already: a later try of the call carries the start of the first try.
func (e *Engine) readStart(step context.Context, in PhaseInput, read *atomic.Pointer[TrackedStart]) func(run context.Context) {
	return func(run context.Context) {
		if read.Load() != nil {
			return
		}

		start, err := e.startRecord(step, run, in)
		if err != nil {
			e.logger.WarnContext(run, "cannot read the tracked files at the start of the agent; the call is compared with HEAD", "item", in.Item, "error", err)

			return
		}

		read.Store(&start)
	}
}

// startRecord returns the start that an earlier start of this phase saved, or reads it and saves it at once, as the session id is saved.
func (e *Engine) startRecord(step, run context.Context, in PhaseInput) (TrackedStart, error) {
	phase, inStep := step.(dbos.Context)
	if inStep {
		saved, found, err := e.savedStart(workflowID(phase))
		if err != nil || found {
			return saved, err
		}
	}

	files, err := e.trackedAtStart(run, in)
	if err != nil {
		return TrackedStart{}, err
	}

	start := TrackedStart{Files: files}
	if inStep {
		e.saveStart(run, phase, in, start)
	}

	return start, nil
}

// saveStart saves the start as the event of the phase. A save that fails is logged: the read goes on, and a resume of the step reads the folder again.
func (e *Engine) saveStart(run context.Context, phase dbos.Context, in PhaseInput, start TrackedStart) {
	if err := dbos.SetEvent(phase, startEvent, start); err != nil {
		e.logger.WarnContext(run, "cannot save the start of the tracked files; a resume of this step reads it again", "item", in.Item, "error", err)
	}
}

// savedStart returns the start that the phase saved. found is false when it saved none. The library answers a read of an event that does not exist with a timeout,
// so the read waits for no time, and it runs with the context of the engine, because the library refuses a read of an event inside a step.
func (e *Engine) savedStart(phaseID string) (saved TrackedStart, found bool, err error) {
	saved, err = dbos.GetEvent[TrackedStart](e.ctx, phaseID, startEvent, 0)

	var engineErr *dbos.Error
	if errors.As(err, &engineErr) && engineErr.Code == dbos.ErrorCodeTimeout {
		return TrackedStart{}, false, nil
	}

	if err != nil {
		return TrackedStart{}, false, fmt.Errorf("read the saved start of the tracked files: %w", err)
	}

	return saved, true, nil
}

// trackedAtStart reads each tracked file of the item folder that differs from HEAD, with its content and mode. A plain folder, and a folder that is not found, give none.
func (e *Engine) trackedAtStart(ctx context.Context, in PhaseInput) (map[string]string, error) {
	if !e.hasRepository(in.Project) {
		return map[string]string{}, nil
	}

	dir, err := e.deps.Trees.Ensure(ctx, in.Project, in.Item, in.TreeStart, in.Base)
	if err != nil || dir == "" {
		return map[string]string{}, err
	}

	return dirtyTracked(ctx, e.deps.Trees.Git(dir))
}

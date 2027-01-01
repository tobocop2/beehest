package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// stoppedAttribute names the attribute of a canceled host job run whose job is known to have ended. Its value is the mark of that one cancel (closedMark), so a run
// that is resumed and canceled again is stopped again. A row without it says that the end of the job is not known.
const stoppedAttribute = "job_stopped"

// leftJobPoll is the time between two stops of a canceled job whose end is not known.
const leftJobPoll = 10 * time.Second

// stopAnswered reports whether the job of the row is known to have ended after the last cancel of the row.
func stopAnswered(row dbos.WorkflowStatus) bool {
	var mark closedMark

	found, err := decodeAttribute(row, stoppedAttribute, &mark)

	return found && err == nil && mark == stopMark(row)
}

// stopMark is the mark of the last cancel of the row.
func stopMark(row dbos.WorkflowStatus) closedMark {
	return closedMark{Run: row.ID, Completed: row.CompletedAt.UnixMilli()}
}

// workflowOf is the id of the run that ctx belongs to, or empty outside a run.
func workflowOf(ctx dbos.Context) (run string) {
	if id, err := dbos.GetWorkflowID(ctx); err == nil {
		run = id
	}

	return run
}

// stopLeftJobs stops again each canceled gate job of the host of in whose end is not known, before run submits the job of in. The stop of a cancel misses a host
// that does not answer and an engine that ends first. The job of in does not start beside a job that may still run.
func (e *Engine) stopLeftJobs(ctx context.Context, run string, in ExclusiveInput) error {
	if e.deps.Hosts == nil || in.HostKey == "" || in.HostKey == localKey {
		return nil
	}

	asked := map[closedMark]bool{}

	for {
		row, found, err := e.nextLeftRun(in.HostKey, asked)
		if err != nil || !found {
			return err
		}

		if err := e.stopLeftRun(ctx, run, in, row); err != nil {
			return err
		}
	}
}

// nextLeftRun lists the canceled runs of the host and returns the first one that asked does not hold, then adds it. Each turn lists again, because the wait for one
// job can take minutes. The mark holds the time of the cancel, so a run that is canceled again is a new one.
func (e *Engine) nextLeftRun(hostKey string, asked map[closedMark]bool) (row dbos.WorkflowStatus, found bool, err error) {
	rows, err := e.leftJobs(hostKey)
	if err != nil {
		return row, false, err
	}

	for _, row := range rows {
		if mark := stopMark(row); !asked[mark] {
			asked[mark] = true

			return row, true, nil
		}
	}

	return row, false, nil
}

// errLeftRunGoesOn ends the stops of a canceled run that was resumed, released or canceled again since it was listed.
var errLeftRunGoesOn = errors.New("the canceled run goes on")

// errLeftRunRead is the failure of the store to say whether a canceled run goes on. It refuses the next job, because a stop could reach a live one.
var errLeftRunRead = errors.New("read the canceled run")

// stillLeft returns errLeftRunGoesOn when the run is no longer canceled by the cancel that row holds. The caller reads the jobs of the run before it asks, so a nil
// error means that no job of a live run is among them. A release that comes after the answer is safe too: the gate that goes on finds its recorded job canceled
// and submits a new one (finishProjectGate).
func (e *Engine) stillLeft(row dbos.WorkflowStatus) error {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(row.ID))

	switch {
	case err != nil:
		return fmt.Errorf("%w %s: %w", errLeftRunRead, row.ID, err)
	case len(rows) == 0 || rows[0].Status != dbos.WorkflowStatusCancelled || stopMark(rows[0]) != stopMark(row):
		return errLeftRunGoesOn
	}

	return nil
}

// leftJobs lists the canceled runs of gate jobs on the host whose job is not known to have ended. The job of a command is not one: a cancel leaves it running.
// It lists the runs of this build only: a build that wrote no stoppedAttribute left rows that say nothing about their jobs.
func (e *Engine) leftJobs(hostKey string) ([]dbos.WorkflowStatus, error) {
	rows, err := e.store().List(dbos.WithFilterName(hostJobName), dbos.WithFilterStatus(dbos.WorkflowStatusCancelled),
		dbos.WithFilterAppVersion(e.version), dbos.WithFilterLoadInput(true))
	if err != nil {
		return nil, fmt.Errorf("read the canceled jobs of %s: %w", hostKey, err)
	}

	return slices.DeleteFunc(rows, func(row dbos.WorkflowStatus) bool {
		_, judges := gateInputOf(row.Input)

		return !judges || row.QueuePartitionKey != hostKey || stopAnswered(row)
	}), nil
}

// stopLeftRun stops the gate jobs that the canceled run row submitted and marks the row when each has ended. A run that submitted none has nothing to stop.
// A run that goes on keeps its jobs and gets no mark.
func (e *Engine) stopLeftRun(ctx context.Context, run string, in ExclusiveInput, row dbos.WorkflowStatus) error {
	ended, err := e.endLeftJobs(ctx, run, in, row)
	if errors.Is(err, errLeftRunGoesOn) {
		return nil
	}

	if err != nil || !ended {
		return err
	}

	if err := dbos.SetWorkflowAttributes(e.ctx, row.ID, map[string]any{stoppedAttribute: stopMark(row)}, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("mark the end of the canceled job of run %s: %w", row.ID, err)
	}

	return nil
}

// endLeftJobs stops each gate job of the canceled run row and reports whether all of them ended. A run that was held or resumed submitted more than one,
// so a job whose id the host refuses does not end the stops of the others.
func (e *Engine) endLeftJobs(ctx context.Context, run string, in ExclusiveInput, row dbos.WorkflowStatus) (bool, error) {
	jobs, err := e.gateJobsOf(row.ID)
	if err != nil {
		return false, err
	}

	all := true

	for _, job := range jobs {
		ended, err := e.endLeftJob(ctx, run, in, row, job)
		if err != nil {
			return false, err
		}

		all = all && ended
	}

	return all, nil
}

// endLeftJob stops the job of the canceled run row and reports whether it ended. A job that may still run refuses the job of run.
// A host that refuses the id of a job cannot run that job, for example after a change of its provider, so the log names the job and the job of run starts.
func (e *Engine) endLeftJob(ctx context.Context, run string, in ExclusiveInput, row dbos.WorkflowStatus, job string) (bool, error) {
	lost := LostJob{Host: strings.TrimPrefix(in.HostKey, hostKeyPrefix), Job: job}

	proof, err := e.awaitLeftJob(ctx, in.Project, row, lost)

	switch {
	case ctx.Err() != nil:
		return false, stopError(ctx)
	case errors.Is(err, errLeftRunGoesOn), errors.Is(err, errLeftRunRead):
		return false, err
	case err != nil:
		e.logger.WarnContext(ctx, "cannot stop a canceled job; the next job of the host starts", "job", job, "run", row.ID, "error", err)

		return false, nil
	case proof.Kind != "":
		return true, nil
	}

	return false, e.refuseBeside(run, row, lost, proof.Note)
}

// refuseBeside is the refusal of the job of run while the job of the canceled run row may still run.
func (e *Engine) refuseBeside(run string, row dbos.WorkflowStatus, lost LostJob, note string) error {
	old, _ := gateInputOf(row.Input)

	return e.programRuns(run, "the canceled job of item %s of project %s on %s is not known to have ended, so this job does not start beside it: %s", old.Item, old.Project, lost.Host, note)
}

// awaitLeftJob stops the job of the canceled run row until the host proves its end, for at most the stop limit after the cancel. It reads the run again before each stop.
// It reaches the host through the project of the next job, because the project of the old one may have left the config.
func (e *Engine) awaitLeftJob(ctx context.Context, project string, row dbos.WorkflowStatus, lost LostJob) (model.LostProof, error) {
	limit := row.CompletedAt.Add(e.stopLimit())

	for told := false; ; told = true {
		proof, err := e.leftProof(ctx, project, row, lost)
		if err != nil || proof.Kind != "" || e.past(limit) {
			return proof, err
		}

		if !told {
			e.progress.say("job %s on %s was canceled and is not known to have ended. The next job of the host waits for its end, for at most %s", lost.Job, lost.Host, e.stopLimit())
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.LostPoll, leftJobPoll)); err != nil {
			return proof, fmt.Errorf("wait for the end of the canceled job %s: %w", lost.Job, err)
		}
	}
}

// leftProof stops the job of the canceled run row and reads its proof, unless the run goes on. After the limit, a job that the host holds no record of has ended: a record that comes late comes sooner than that.
func (e *Engine) leftProof(ctx context.Context, project string, row dbos.WorkflowStatus, lost LostJob) (model.LostProof, error) {
	if err := e.stillLeft(row); err != nil {
		return model.LostProof{}, err
	}

	late := e.past(row.CompletedAt.Add(e.stopLimit()))

	proof, err := e.lostProof(ctx, project, lost)
	if late && proof.NoRecord {
		proof.Kind = model.LostEnded
	}

	return proof, err
}

// past reports whether the clock of the engine reached the time.
func (e *Engine) past(limit time.Time) bool { return !e.deps.Clock.reading().Before(limit) }

// gateJobsOf lists the host jobs that the gate steps of the run submitted.
func (e *Engine) gateJobsOf(run string) ([]string, error) {
	steps, err := dbos.GetWorkflowSteps(e.ctx, run, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return nil, fmt.Errorf("read the steps of %s: %w", run, err)
	}

	var jobs []string

	for _, step := range steps {
		if step.StepName != gateJobName {
			continue
		}

		decodeThen(step.Output, func(start gateStart) {
			if start.Job.ID != "" {
				jobs = append(jobs, start.Job.ID)
			}
		})
	}

	return jobs, nil
}

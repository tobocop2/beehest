package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/host"
)

// stoppedAttribute names the attribute of a canceled host job run whose host answered a stop. Its value is the mark of that one cancel (closedMark), so a run that is resumed and canceled again is stopped again.
// A row without it says that the end of the job is not known.
const stoppedAttribute = "job_stopped"

// stopAnswered reports whether the host answered a stop after the last cancel of the row.
func stopAnswered(row dbos.WorkflowStatus) bool {
	var mark closedMark

	found, err := decodeAttribute(row, stoppedAttribute, &mark)

	return found && err == nil && mark == stopMark(row)
}

// stopMark is the mark of the last cancel of the row.
func stopMark(row dbos.WorkflowStatus) closedMark {
	return closedMark{Run: row.ID, Completed: row.CompletedAt.UnixMilli()}
}

// stopStranded stops again each canceled gate job of the host of in that has no answered stop on record, before in submits a job of its own.
// The stop of a cancel misses a host that does not answer and an engine that ends first. A host that does not answer refuses the new job: the old one keeps its place.
// The host itself keeps the place of a job that got the stop and did not end, so no answer of it is kept here.
func (e *Engine) stopStranded(ctx context.Context, in ExclusiveInput) error {
	if e.deps.Hosts == nil || in.HostKey == "" || in.HostKey == localKey {
		return nil
	}

	rows, err := e.strandedRows(in.HostKey)
	if err != nil {
		return err
	}

	for _, row := range rows {
		if err := e.stopAgain(ctx, in, row); err != nil {
			return err
		}
	}

	return nil
}

// strandedRows lists the canceled host job runs of the host that have no answered stop on record.
func (e *Engine) strandedRows(hostKey string) ([]dbos.WorkflowStatus, error) {
	rows, err := e.store().List(dbos.WithFilterName(hostJobName), dbos.WithFilterStatus(dbos.WorkflowStatusCancelled),
		dbos.WithFilterAppVersion(e.version), dbos.WithFilterLoadInput(true))
	if err != nil {
		return nil, fmt.Errorf("read the canceled jobs of %s: %w", hostKey, err)
	}

	return slices.DeleteFunc(rows, func(row dbos.WorkflowStatus) bool {
		return row.QueuePartitionKey != hostKey || stopAnswered(row)
	}), nil
}

// stopAgain stops the gate job that the canceled run row submitted, and marks the row when the host answered. A run that submitted none has nothing to stop.
func (e *Engine) stopAgain(ctx context.Context, in ExclusiveInput, row dbos.WorkflowStatus) error {
	old, _ := gateInputOf(row.Input)

	jobs, err := e.gateJobsOf(row.ID)
	if err != nil {
		return err
	}

	for _, job := range jobs {
		if err := e.stopStrandedJob(ctx, in, old, job); err != nil {
			return err
		}
	}

	if err := dbos.SetWorkflowAttributes(e.ctx, row.ID, map[string]any{stoppedAttribute: stopMark(row)}, dbos.WithMergeAttributes()); err != nil {
		return fmt.Errorf("mark the stop of the canceled job of run %s: %w", row.ID, err)
	}

	return nil
}

// stopStrandedJob stops the job of the canceled gate old on the host of in. A host that gives no proof that the stop arrived is ErrPlaceHeld, with the note that names the job and the command.
// It reaches the host through the project of in: the project of old may have left the config, and then no stop of its own can ever be answered.
func (e *Engine) stopStrandedJob(ctx context.Context, in, old ExclusiveInput, job string) error {
	cluster := strings.TrimPrefix(in.HostKey, hostKeyPrefix)

	proof, err := e.deps.Hosts.LostProof(ctx, in.Project, cluster, job)
	if err != nil {
		return fmt.Errorf("stop the canceled job %s on %s: %w", job, cluster, err)
	}

	if proof.Kind == "" {
		return fmt.Errorf("%w on %s: the job of item %s of project %s: %s", host.ErrPlaceHeld, cluster, old.Item, old.Project, proof.Note)
	}

	return nil
}

// gateJobsOf lists the host jobs that the gate steps of the run submitted. The job of a command is not one: a cancel leaves it running.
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
